package commands

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/umeabc/irohaiku-tg/internal/sources"
)

func TestFetchOneImagePrefersPrimary(t *testing.T) {
	var backupLaunched atomic.Int32
	fetchers := map[string]imageFetcher{
		"a": func(ctx context.Context) (string, []byte, error) {
			time.Sleep(5 * time.Millisecond)
			return "a.jpg", []byte("a"), nil
		},
		"b": func(ctx context.Context) (string, []byte, error) {
			backupLaunched.Add(1)
			return "b.jpg", []byte("b"), nil
		},
	}
	name, data, err := fetchOneImage(context.Background(), []string{"a", "b"}, fetchers, 200*time.Millisecond, 20*time.Millisecond, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if name != "a.jpg" || string(data) != "a" {
		t.Errorf("got %s %q; want a.jpg a", name, data)
	}
	if backupLaunched.Load() != 0 {
		t.Errorf("backup launched %d times; want 0", backupLaunched.Load())
	}
}

func TestFetchOneImageBackupWinsAfterPrimaryBudget(t *testing.T) {
	fetchers := map[string]imageFetcher{
		"slow": func(ctx context.Context) (string, []byte, error) {
			select {
			case <-time.After(2 * time.Second):
				return "slow.jpg", []byte("slow"), nil
			case <-ctx.Done():
				return "", nil, ctx.Err()
			}
		},
		"fast": func(ctx context.Context) (string, []byte, error) {
			time.Sleep(5 * time.Millisecond)
			return "fast.jpg", []byte("fast"), nil
		},
	}
	start := time.Now()
	name, data, err := fetchOneImage(context.Background(), []string{"slow", "fast"}, fetchers, 60*time.Millisecond, 5*time.Millisecond, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if name != "fast.jpg" || string(data) != "fast" {
		t.Errorf("got %s %q; want fast.jpg fast", name, data)
	}
	if elapsed := time.Since(start); elapsed < 50*time.Millisecond || elapsed > 400*time.Millisecond {
		t.Errorf("elapsed = %s; want around the primary budget", elapsed)
	}
}

func TestFetchOneImagePrimaryErrorUsesBackup(t *testing.T) {
	fetchers := map[string]imageFetcher{
		"bad": func(ctx context.Context) (string, []byte, error) {
			return "", nil, errors.New("boom")
		},
		"good": func(ctx context.Context) (string, []byte, error) {
			return "good.jpg", []byte("good"), nil
		},
	}
	name, _, err := fetchOneImage(context.Background(), []string{"bad", "good"}, fetchers, 100*time.Millisecond, 5*time.Millisecond, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if name != "good.jpg" {
		t.Errorf("name = %s; want good.jpg", name)
	}
}

func TestFetchOneImageAllFail(t *testing.T) {
	fetchers := map[string]imageFetcher{
		"a": func(ctx context.Context) (string, []byte, error) { return "", nil, errors.New("a failed") },
		"b": func(ctx context.Context) (string, []byte, error) { return "", nil, errors.New("b failed") },
	}
	_, _, err := fetchOneImage(context.Background(), []string{"a", "b"}, fetchers, 50*time.Millisecond, 5*time.Millisecond, 200*time.Millisecond)
	if err == nil {
		t.Fatal("expected error")
	}
	if got := err.Error(); !strings.Contains(got, "a failed") || !strings.Contains(got, "b failed") {
		t.Errorf("error = %q; want both source errors", got)
	}
}

func TestRetryOnNotFound(t *testing.T) {
	var picks atomic.Int32
	pick := func(ctx context.Context) (string, error) {
		n := picks.Add(1)
		if n == 1 {
			return "https://example.com/404.jpg", nil
		}
		return "https://example.com/ok.jpg", nil
	}
	download := func(ctx context.Context, url string) (string, []byte, error) {
		if url == "https://example.com/404.jpg" {
			return "", nil, &sources.HTTPStatusError{Status: 404}
		}
		return "ok.jpg", []byte("ok"), nil
	}
	name, data, err := retryOnNotFound(pick, download)(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if name != "ok.jpg" || string(data) != "ok" {
		t.Errorf("got %s %q; want ok.jpg ok", name, data)
	}
	if picks.Load() != 2 {
		t.Errorf("picks = %d; want 2", picks.Load())
	}
}
