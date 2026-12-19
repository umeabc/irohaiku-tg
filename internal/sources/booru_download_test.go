package sources

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func booruTestImages(t *testing.T) (string, []byte) {
	t.Helper()
	var buf bytes.Buffer
	img := image.NewPaletted(image.Rect(0, 0, 1, 1), color.Palette{color.White, color.Black})
	if err := gif.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	// Intentionally smaller than 128 bytes: validate content, not length.
	data := buf.Bytes()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok.gif":
			_, _ = w.Write(data)
		case "/busy":
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		case "/fake.jpg":
			_, _ = w.Write([]byte(strings.Repeat("<p>not an image</p>", 30)))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.Close)
	return s.URL, data
}

func TestBooruDownloadReservationAndStatus(t *testing.T) {
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("requires curl")
	}
	t.Setenv("NO_PROXY", "127.0.0.1")
	t.Setenv("no_proxy", "127.0.0.1")
	base, want := booruTestImages(t)
	for _, site := range []string{"danbooru", "cosbooru"} {
		t.Run(site, func(t *testing.T) {
			s := &seenStore{path: filepath.Join(t.TempDir(), "seen.json")}
			oldD, oldC := danbooruSeen, cosbooruSeen
			t.Cleanup(func() { danbooruSeen, cosbooruSeen = oldD, oldC })
			download := func(ctx context.Context, large, original string) (string, []byte, error) {
				if !s.reserve(42) {
					t.Fatal("failed download retained a reservation or entered history")
				}
				if site == "danbooru" {
					danbooruSeen = s
					return DownloadDanbooruImage(ctx, DanbooruPost{ID: 42, FileExt: "gif", LargeFileURL: large, FileURL: original})
				}
				cosbooruSeen = s
				return DownloadCosbooruImage(ctx, CosbooruPost{ID: 42, FileExt: "gif", LargeFileURL: large, FileURL: original})
			}
			ctx := t.Context()
			if _, _, err := download(ctx, base+"/gone", base+"/busy"); !IsHTTPNotFound(err) {
				t.Fatalf("lost HTTP 404 after fallback: %v", err)
			}
			if _, _, err := download(ctx, "", base+"/fake.jpg"); !errors.Is(err, ErrInvalidImage) {
				t.Fatalf("expected invalid image, got %v", err)
			}
			cancelled, cancel := context.WithCancel(ctx)
			cancel()
			if _, _, err := download(cancelled, "", base+"/ok.gif"); !errors.Is(err, context.Canceled) {
				t.Fatalf("expected cancellation, got %v", err)
			}
			if _, err := os.Stat(s.path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("failed downloads should not write history, stat: %v", err)
			}
			name, got, err := download(ctx, base+"/gone", base+"/ok.gif")
			if err != nil || name != site+"_42.gif" || !bytes.Equal(got, want) {
				t.Fatalf("original fallback: %q, %d bytes, err=%v", name, len(got), err)
			}
			reloaded := &seenStore{path: s.path}
			if s.reserve(42) || reloaded.reserve(42) {
				t.Fatal("successful download must be remembered in memory and on disk")
			}
		})
	}
}

func TestSetuDownloadFailuresAndMirrors(t *testing.T) {
	base, want := booruTestImages(t)
	ctx := t.Context()
	if _, _, err := fetchFirstSetu(ctx, []string{base + "/gone", base + "/busy"}, nil, time.Second); !IsHTTPNotFound(err) {
		t.Fatalf("lost mirror HTTP 404: %v", err)
	}
	got, u, err := fetchFirstSetu(ctx, []string{base + "/fake.jpg", base + "/ok.gif"}, nil, time.Second)
	if err != nil || u != base+"/ok.gif" || !bytes.Equal(got, want) {
		t.Fatalf("bad mirror won: url=%q err=%v", u, err)
	}
	item := &SetuItem{PID: 99, URLs: map[string]string{"regular": base + "/gone", "small": base + "/busy"}}
	if _, _, err := DownloadSetuImage(ctx, item); !IsHTTPNotFound(err) {
		t.Fatalf("lost size HTTP 404: %v", err)
	}
	item.URLs["regular"] = base + "/fake.jpg"
	if _, _, err := DownloadSetuImage(ctx, item); !errors.Is(err, ErrInvalidImage) {
		t.Fatalf("invalid image should trigger redraw: %v", err)
	}
	item.URLs["original"] = base + "/ok.gif"
	name, got, err := DownloadSetuImage(ctx, item)
	if err != nil || name != "setu_99.gif" || !bytes.Equal(got, want) {
		t.Fatalf("unexpected Setu fallback: %q, %d bytes, err=%v", name, len(got), err)
	}
}

func TestSeenStoreConcurrentReservations(t *testing.T) {
	s := &seenStore{path: filepath.Join(t.TempDir(), "seen.json")}
	var winners atomic.Int32
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			if s.reserve(1) {
				winners.Add(1)
			}
		})
	}
	wg.Wait()
	if winners.Load() != 1 || !s.reserve(2) {
		t.Fatalf("expected a single winner per ID, got %d", winners.Load())
	}
	s.finish(2, true)
	reloaded := &seenStore{path: s.path}
	if !reloaded.reserve(1) || reloaded.reserve(2) {
		t.Fatal("snapshot must include only completed downloads")
	}
	s.finish(1, false)
	if !s.reserve(1) {
		t.Fatal("failed download not released")
	}
}

func TestSeenStoreRetainsDamagedHistory(t *testing.T) {
	s := &seenStore{path: filepath.Join(t.TempDir(), "seen.json")}
	const damaged = `{"seen":[1,`
	if err := os.WriteFile(s.path, []byte(damaged), 0o600); err != nil {
		t.Fatal(err)
	}
	if !s.reserve(2) {
		t.Fatal("should still allow downloads")
	}
	s.finish(2, true)
	if got, err := os.ReadFile(s.path); err != nil || string(got) != damaged || s.reserve(2) {
		t.Fatalf("expected memory-only deduplication, disk=%q err=%v", got, err)
	}
}

func TestBooruGateCancelWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		gate := booruGate{busy: make(chan struct{}, 1), last: start}
		checkWait := func() {
			ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
			defer cancel()
			_, err := gate.get(ctx, time.Second, "test", "")
			if !errors.Is(err, context.DeadlineExceeded) || gate.last != start {
				t.Fatalf("cancelled waiter consumed interval: err=%v, last=%v", err, gate.last)
			}
		}
		gate.busy <- struct{}{}
		checkWait() // queued behind a request
		<-gate.busy
		checkWait() // waiting for the rate limit
		if len(gate.busy) != 0 || time.Since(start) != 200*time.Millisecond {
			t.Fatal("cancelled waiter did not exit promptly or leaked a slot")
		}
	})
}
