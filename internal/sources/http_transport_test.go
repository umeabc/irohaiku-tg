package sources

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestReadLimitedBodyUnknownLength(t *testing.T) {
	for _, size := range []int{7, 8, 9} {
		body := strings.Repeat("x", size)
		resp := &http.Response{ContentLength: -1, Body: io.NopCloser(strings.NewReader(body))}
		got, err := readLimitedBody(resp, 8)
		if size <= 8 {
			if err != nil || string(got) != body {
				t.Fatalf("size %d: body=%q error=%v", size, got, err)
			}
		} else if !errors.Is(err, errResponseTooLarge) || got != nil {
			t.Fatalf("oversize: body=%q error=%v", got, err)
		}
	}
}

// Two entries target the same loopback fixture, so it can emulate different
// CDN responses without public DNS or additional local interface addresses.
func localSequentialDownloader() *sequentialDownloader {
	return &sequentialDownloader{
		gate: make(chan struct{}, 1),
		lookup: func(context.Context, string, string) ([]net.IP, error) {
			return []net.IP{net.IPv4(127, 0, 0, 1), net.IPv4(127, 0, 0, 1)}, nil
		},
		perIP:     time.Second,
		preferred: make(map[string]preferredIP),
	}
}

func TestHTTPDefinitiveErrorsDoNotRetry(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Length", strconv.Itoa(maxBodyBytes+1))
		if r.URL.Path == "/missing" {
			// Recognize status even if the error page itself is oversized.
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	ctx := t.Context()
	resp, err := Do(ctx, http.MethodGet, srv.URL+"/missing", nil, nil, time.Second)
	if err != nil || resp.Status != http.StatusNotFound {
		t.Fatalf("Do should expose 404: response=%v error=%v", resp, err)
	}
	for name, get := range map[string]func(string) (*HTTPResp, error){
		"Get": func(u string) (*HTTPResp, error) { return Get(ctx, u, nil, time.Second) },
		"GetViaIPs": func(u string) (*HTTPResp, error) {
			return GetViaIPs(ctx, u, nil, time.Second, []string{"127.0.0.1", "127.0.0.1"})
		},
		"sequential": func(u string) (*HTTPResp, error) {
			return localSequentialDownloader().get(ctx, u, nil, time.Second, 2)
		},
	} {
		t.Run(name, func(t *testing.T) {
			hits.Store(0)
			if _, err := get(srv.URL + "/missing"); !IsHTTPNotFound(err) || hits.Load() != 1 {
				t.Fatalf("404: requests=%d error=%v", hits.Load(), err)
			}
			hits.Store(0)
			if _, err := get(srv.URL + "/large"); !errors.Is(err, errResponseTooLarge) || hits.Load() != 1 {
				t.Fatalf("oversize: requests=%d error=%v", hits.Load(), err)
			}
		})
	}
}

func TestSequentialTimeoutCoversHeadersAndBody(t *testing.T) {
	for _, stage := range []string{"headers", "body"} {
		t.Run(stage, func(t *testing.T) {
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !strings.HasPrefix(r.Host, "cdn.test:") || r.Referer() != "https://example.test/" {
					t.Errorf("host or referer lost: %q %q", r.Host, r.Referer())
				}
				if hits.Add(1) == 1 {
					if stage == "body" {
						io.WriteString(w, "partial")
						w.(http.Flusher).Flush()
					}
					<-r.Context().Done()
					return
				}
				io.WriteString(w, "complete")
			}))
			defer srv.Close()
			d := localSequentialDownloader()
			d.perIP = 200 * time.Millisecond
			u := strings.Replace(srv.URL, "127.0.0.1", "cdn.test", 1)
			resp, err := d.get(t.Context(), u, map[string]string{"Referer": "https://example.test/"}, 3*time.Second, 2)
			if err != nil || string(resp.Body) != "complete" || hits.Load() != 2 {
				t.Fatalf("requests=%d response=%v error=%v", hits.Load(), resp, err)
			}
			if entry := d.preferred["cdn.test"]; entry.ip != "127.0.0.1" || !entry.expires.After(time.Now()) {
				t.Fatalf("preferred address missing: %+v", entry)
			}
		})
	}
}

func TestSequentialPreferredIPRespectsTTLAndDNS(t *testing.T) {
	d := localSequentialDownloader()
	const host = "cdn.test"
	best := net.ParseIP("127.0.0.2")
	other := net.ParseIP("127.0.0.1")
	d.preferred[host] = preferredIP{best.String(), time.Now().Add(time.Minute)}
	ips := []net.IP{other, best}
	d.orderIPs(host, ips)
	if !ips[0].Equal(best) {
		t.Fatal("preferred IP not tried first")
	}
	ips = []net.IP{other}
	d.orderIPs(host, ips)
	if !ips[0].Equal(other) {
		t.Fatal("cached IP replaced fresh DNS answer")
	}
	d.preferred[host] = preferredIP{best.String(), time.Now().Add(-time.Second)}
	d.orderIPs(host, []net.IP{other, best})
	if _, ok := d.preferred[host]; ok {
		t.Fatal("expired preferred IP retained")
	}
}

func TestSequentialPreservesSNIAndTimesOutTLS(t *testing.T) {
	var hits atomic.Int32
	secondStarted := make(chan struct{})
	srv := httptest.NewUnstartedServer(http.NotFoundHandler())
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.TLS = &tls.Config{GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
		if hello.ServerName != "cdn.test" {
			t.Errorf("unexpected SNI %q", hello.ServerName)
		}
		switch hits.Add(1) {
		case 1:
			// Leave the first handshake pending until the second starts.
			select {
			case <-secondStarted:
			case <-time.After(time.Second):
			}
		case 2:
			close(secondStarted)
		}
		return nil, errors.New("end test handshake before certificate exchange")
	}}
	srv.StartTLS()
	defer srv.Close()
	d := localSequentialDownloader()
	d.perIP = 200 * time.Millisecond
	u := strings.Replace(srv.URL, "127.0.0.1", "cdn.test", 1)
	_, err := d.get(t.Context(), u, nil, 800*time.Millisecond, 2)
	if err == nil || hits.Load() != 2 {
		t.Fatalf("expected fallback after TLS stall, handshakes=%d error=%v", hits.Load(), err)
	}
}

func TestSequentialBudgetIncludesDNSAndQueue(t *testing.T) {
	d := localSequentialDownloader()
	d.lookup = func(ctx context.Context, _, _ string) ([]net.IP, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("DNS lookup needs a deadline")
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if _, err := d.get(t.Context(), "https://cdn.test/pic", nil, 20*time.Millisecond, 2); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("DNS error=%v", err)
	}
	// Both URL schemes must use the same single global slot, even before DNS.
	if cap(yituyuDownloads.gate) != 1 {
		t.Fatal("expected a single slot")
	}
	release, err := acquireSlot(t.Context(), yituyuDownloads.gate)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	for _, scheme := range []string{"http", "https"} {
		_, err := GetSequentialViaIPs(t.Context(), scheme+"://127.0.0.1:1/pic", nil, 20*time.Millisecond, 1)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("%s queue error=%v", scheme, err)
		}
	}
}

func TestHTTPSharedSlotsAndCancellation(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer srv.Close()
	if cap(downloadSlots) != 8 {
		t.Fatal("expected eight shared slots")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Get(ctx, srv.URL, nil, time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled error=%v", err)
	}
	for range cap(downloadSlots) {
		release, err := acquireDownload(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer release()
	}
	if _, err := Do(t.Context(), http.MethodGet, srv.URL, nil, nil, 20*time.Millisecond); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Do admission error=%v", err)
	}
	if _, err := doViaIP(t.Context(), srv.URL, nil, "127.0.0.1", 20*time.Millisecond); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("doViaIP admission error=%v", err)
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("unexpected requests=%d", n)
	}
}
