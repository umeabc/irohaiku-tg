package commands

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/umeabc/irohaiku-tg/internal/core"
	"github.com/umeabc/irohaiku-tg/internal/sources"
)

func TestStagedBackupsFirstSuccessCancelsOthers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		cancelled := make(chan struct{})
		var extra atomic.Bool
		f := map[string]imageFetcher{
			"primary": func(ctx context.Context) (string, []byte, error) {
				time.Sleep(12 * time.Second)
				select {
				case <-cancelled:
				default:
					t.Error("losing backup not cancelled while primary pending")
				}
				return "", nil, errors.New("failed")
			},
			"first": func(ctx context.Context) (string, []byte, error) {
				if d := time.Since(start); d != 1500*time.Millisecond {
					t.Errorf("first started at %v", d)
				}
				time.Sleep(4 * time.Second)
				return "first.jpg", []byte{1}, nil
			},
			"second": func(ctx context.Context) (string, []byte, error) {
				if d := time.Since(start); d != 4*time.Second {
					t.Errorf("second started at %v", d)
				}
				select {
				case <-ctx.Done():
					close(cancelled)
				case <-time.After(3 * time.Second):
				}
				return "second.jpg", []byte{2}, nil
			},
			"extra": func(context.Context) (string, []byte, error) { extra.Store(true); return "extra", nil, nil },
		}
		name, _, err := fetchOneImageDefault(context.Background(), []string{"primary", "first", "second", "extra"}, f)
		if name != "first.jpg" || err != nil || extra.Load() {
			t.Fatalf("got %s %v extra=%v", name, err, extra.Load())
		}
	})
}

func TestBatchBoundAndPartialResult(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var active, calls atomic.Int32
		start := time.Now()
		res := fetchBatch(context.Background(), "test", 7, 3, true, func(context.Context) ([]core.Item, error) {
			if n := active.Add(1); n > 3 {
				t.Errorf("too many workers: %d", n)
			}
			defer active.Add(-1)
			n := calls.Add(1)
			time.Sleep(time.Second)
			if n == 2 {
				return nil, errors.New("partial")
			}
			return []core.Item{{Image: &core.Image{Name: "ok.jpg"}, Spoiler: true}}, nil
		})
		if d := time.Since(start); d != 3*time.Second {
			t.Errorf("elapsed %s", d)
		}
		if !res.Album || len(res.Items) != 7 || !res.Items[0].Spoiler || !strings.Contains(res.Items[6].Text, "1 张失败") {
			t.Fatalf("got %+v", res)
		}
	})
}

func TestBatchCancelledBeforePicking(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	res := fetchBatch(ctx, "test", 9, 3, true, func(context.Context) ([]core.Item, error) { t.Error("unexpected pick"); return nil, nil })
	if len(res.Items) != 1 || res.Album || res.Items[0].Image != nil {
		t.Fatalf("got %+v", res)
	}
}

func TestRedrawThroughRealDownloads(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/gone":
			http.NotFound(w, r)
		case "/fake":
			w.Header().Set("Content-Type", "image/jpeg")
			w.Write([]byte(strings.Repeat("<html>unavailable</html>", 30)))
		case "/ok":
			w.Write([]byte("GIF89a\x01\x00\x01\x00\x80\x00\x00\x00\x00\x00\xff\xff\xff,\x00\x00\x00\x00\x01\x00\x01\x00\x00\x02\x02\x44\x01\x00;"))
		}
	}))
	defer s.Close()
	for _, download := range []func(context.Context, string) (string, []byte, error){sources.CosDownload, sources.JkDownload, sources.SaojiDownload} {
		paths := []string{"/gone", "/fake", "/ok"}
		pick := func(context.Context) (string, error) { p := paths[0]; paths = paths[1:]; return s.URL + p, nil }
		name, _, err := retryOnNotFound(pick, download)(t.Context())
		if err != nil || !strings.HasSuffix(name, ".gif") || len(paths) != 0 {
			t.Fatalf("name=%s err=%v remaining=%v", name, err, paths)
		}
	}
}

func TestPostDownloadRedrawBudget(t *testing.T) {
	for _, test := range []struct {
		err  error
		want int
	}{{&sources.HTTPStatusError{Status: 404}, 2}, {sources.ErrInvalidImage, 2}, {errors.New("timeout"), 1}} {
		calls := 0
		_, _, _, err := pickAndDownload(t.Context(), 2, func(context.Context) (int, error) { calls++; return calls, nil }, func(context.Context, int) (string, []byte, error) { return "", nil, test.err })
		if calls != test.want || err != test.err {
			t.Errorf("got %d %v", calls, err)
		}
	}
}
