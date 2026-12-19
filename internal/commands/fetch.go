package commands

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/umeabc/irohaiku-tg/internal/sources"
)

type imageFetcher func(ctx context.Context) (name string, data []byte, err error)

const (
	fetchBackupDelay = 1500 * time.Millisecond
	fetchTotalBudget = 50 * time.Second
)

func sourcePrimaryBudget(source string) time.Duration {
	if source == "jkapi" {
		return 42 * time.Second
	}
	return 25 * time.Second
}

// Only media failures trigger a redraw. A post API's 404 may instead mean
// that no matching posts exist. Always finish a successful pick with download
// so that reserved booru IDs are released even when the context was cancelled.
func pickAndDownload[T any](ctx context.Context, attempts int, pick func(context.Context) (T, error), download func(context.Context, T) (string, []byte, error)) (T, string, []byte, error) {
	var post T
	for {
		if err := ctx.Err(); err != nil {
			return post, "", nil, err
		}
		var err error
		post, err = pick(ctx)
		if err != nil {
			return post, "", nil, err
		}
		name, data, err := download(ctx, post)
		attempts--
		if err == nil || attempts <= 0 || !sources.ShouldRedraw(err) {
			return post, name, data, err
		}
	}
}

func retryOnNotFound(pick func(context.Context) (string, error), download func(context.Context, string) (string, []byte, error)) imageFetcher {
	return func(ctx context.Context) (string, []byte, error) {
		_, name, data, err := pickAndDownload(ctx, 3, pick, download)
		return name, data, err
	}
}

// Start one backup at a time (~1.5s, 4s, 8s, then every 4s in production).
// Failures advance the schedule. Keep only the first successful backup and
// stop all other backups, without disturbing the weighted primary.
func fetchOneImage(ctx context.Context, order []string, fetchers map[string]imageFetcher, primaryBudget, backupDelay, totalBudget time.Duration) (string, []byte, error) {
	if len(order) == 0 {
		return "", nil, fmt.Errorf("没有可用来源")
	}
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	op, stop := context.WithTimeout(ctx, totalBudget)
	defer stop()
	primary, stopPrimary := context.WithCancel(op)
	defer stopPrimary()
	backups, stopBackups := context.WithCancel(op)
	defer stopBackups()
	type result struct {
		index int
		name  string
		data  []byte
		err   error
	}
	// Each source can send once, even after the coordinator returns.
	results := make(chan result, len(order))
	launch := func(c context.Context, i int) {
		fetch := fetchers[order[i]]
		if fetch == nil {
			results <- result{index: i, err: fmt.Errorf("未知来源 %s", order[i])}
			return
		}
		go func() {
			if c.Err() != nil {
				return
			}
			name, data, err := fetch(c)
			if c.Err() == nil {
				results <- result{i, name, data, err}
			}
		}()
	}
	launch(primary, 0)
	primaryTimer := time.NewTimer(primaryBudget)
	defer primaryTimer.Stop()
	backupTimer := time.NewTimer(backupDelay)
	defer backupTimer.Stop()
	next, running := 1, 0
	primaryPending := true
	var fallback *result
	var errs []string
	startNext := func() {
		if next >= len(order) || fallback != nil || op.Err() != nil {
			return
		}
		launch(backups, next)
		next++
		running++
		if next == len(order) {
			backupTimer.Stop()
			return
		}
		delay := 4 * time.Second
		if next == 2 {
			delay = 2500 * time.Millisecond
		}
		backupTimer.Reset(delay)
	}
	for {
		if err := ctx.Err(); err != nil {
			return "", nil, err
		}
		if !primaryPending {
			if fallback != nil {
				return fallback.name, fallback.data, nil
			}
			if running == 0 && next == len(order) {
				return "", nil, fmt.Errorf("%s", strings.Join(errs, "；"))
			}
		}
		select {
		case <-op.Done():
			if err := ctx.Err(); err != nil {
				return "", nil, err
			}
			return "", nil, fmt.Errorf("%s", strings.Join(append(errs, "获取超时"), "；"))
		case <-backupTimer.C:
			startNext()
		case <-primaryTimer.C:
			primaryPending = false
			stopPrimary()
			errs = append(errs, order[0]+": 超时")
			startNext()
		case r := <-results:
			if r.index == 0 {
				if !primaryPending {
					continue
				}
				primaryPending = false
				primaryTimer.Stop()
				if r.err == nil {
					return r.name, r.data, nil
				}
			} else {
				running--
				if fallback != nil {
					continue
				}
				if r.err == nil {
					fallback = &r
					stopBackups()
					backupTimer.Stop()
					continue
				}
			}
			errs = append(errs, fmt.Sprintf("%s: %v", order[r.index], r.err))
			startNext()
		}
	}
}

func fetchOneImageDefault(ctx context.Context, order []string, fetchers map[string]imageFetcher) (string, []byte, error) {
	if len(order) == 0 {
		return "", nil, fmt.Errorf("没有可用来源")
	}
	return fetchOneImage(ctx, order, fetchers, sourcePrimaryBudget(order[0]), fetchBackupDelay, fetchTotalBudget)
}
