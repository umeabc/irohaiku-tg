package commands

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/umeabc/irohaiku-tg/internal/sources"
)

// imageFetcher picks one image URL from a source and downloads it into memory.
type imageFetcher func(ctx context.Context) (name string, data []byte, err error)

const (
	fetchBackupDelay = 1500 * time.Millisecond
	fetchTotalBudget = 50 * time.Second
)

// sourcePrimaryBudget is how long the weighted primary source may take before
// the already-running backups are allowed to win.
func sourcePrimaryBudget(source string) time.Duration {
	if source == "jkapi" {
		// JKAPI's API is consistently slow (30-40s) but usually succeeds.
		return 42 * time.Second
	}
	return 25 * time.Second
}

// retryOnNotFound wraps a pick+download pair and re-picks when the download
// fails with HTTP 404, so a stale/deleted image URL does not fail the command.
func retryOnNotFound(pick func(ctx context.Context) (string, error), download func(ctx context.Context, url string) (string, []byte, error)) imageFetcher {
	return func(ctx context.Context) (string, []byte, error) {
		var lastErr error
		for attempt := 0; attempt < 3; attempt++ {
			url, err := pick(ctx)
			if err != nil {
				return "", nil, err
			}
			name, data, err := download(ctx, url)
			if err == nil {
				return name, data, nil
			}
			lastErr = err
			if !sources.IsHTTPNotFound(err) {
				return "", nil, err
			}
		}
		return "", nil, lastErr
	}
}

// fetchOneImage fetches one image using the weighted source order. The primary
// source gets priority (its success wins, which preserves the configured source
// weights); the remaining sources run as backups in parallel, started after a
// short delay or immediately when the primary fails. If the primary does not
// finish within primaryBudget, the first successful backup wins. The whole
// operation is capped by totalBudget.
func fetchOneImage(ctx context.Context, order []string, fetchers map[string]imageFetcher, primaryBudget, backupDelay, totalBudget time.Duration) (string, []byte, error) {
	if len(order) == 0 {
		return "", nil, fmt.Errorf("没有可用来源")
	}
	primary := order[0]
	opCtx, cancelAll := context.WithCancel(ctx)
	defer cancelAll()

	type result struct {
		source string
		name   string
		data   []byte
		err    error
	}
	results := make(chan result, len(order))

	srcCtx := make(map[string]context.Context, len(order))
	srcCancel := make(map[string]context.CancelFunc, len(order))
	for _, src := range order {
		c, cancel := context.WithCancel(opCtx)
		srcCtx[src] = c
		srcCancel[src] = cancel
	}

	launch := func(src string) {
		fetch := fetchers[src]
		if fetch == nil {
			results <- result{source: src, err: fmt.Errorf("未知来源 %s", src)}
			return
		}
		c := srcCtx[src]
		go func() {
			name, data, err := fetch(c)
			results <- result{source: src, name: name, data: data, err: err}
		}()
	}

	launch(primary)
	primaryPending := true
	backupsStarted := false
	backupsPending := 0
	fallbackReady := false
	var fallback result
	var errs []string

	startBackups := func() {
		if backupsStarted {
			return
		}
		backupsStarted = true
		for _, src := range order[1:] {
			launch(src)
		}
		backupsPending = len(order) - 1
	}

	backupTimer := time.NewTimer(backupDelay)
	primaryTimer := time.NewTimer(primaryBudget)
	totalTimer := time.NewTimer(totalBudget)
	defer backupTimer.Stop()
	defer primaryTimer.Stop()
	defer totalTimer.Stop()

	returnError := func() (string, []byte, error) {
		if len(errs) == 0 {
			return "", nil, fmt.Errorf("所有来源均失败")
		}
		return "", nil, fmt.Errorf("%s", strings.Join(errs, "；"))
	}

	for {
		select {
		case <-ctx.Done():
			return "", nil, ctx.Err()
		case <-totalTimer.C:
			errs = append(errs, "获取超时")
			return "", nil, fmt.Errorf("%s", strings.Join(errs, "；"))
		case <-backupTimer.C:
			if primaryPending {
				startBackups()
			}
		case <-primaryTimer.C:
			if primaryPending {
				primaryPending = false
				srcCancel[primary]()
				errs = append(errs, fmt.Sprintf("%s: 超时", primary))
				startBackups()
				if fallbackReady {
					return fallback.name, fallback.data, nil
				}
				if backupsStarted && backupsPending == 0 {
					return returnError()
				}
			}
		case r := <-results:
			if r.source == primary {
				if !primaryPending {
					continue // primary already abandoned (timed out)
				}
				primaryPending = false
				if r.err == nil {
					return r.name, r.data, nil
				}
				errs = append(errs, fmt.Sprintf("%s: %v", r.source, r.err))
				backupTimer.Stop()
				startBackups()
				if fallbackReady {
					return fallback.name, fallback.data, nil
				}
				if backupsStarted && backupsPending == 0 {
					return returnError()
				}
				continue
			}
			// Backup result.
			if backupsPending > 0 {
				backupsPending--
			}
			if r.err == nil {
				if primaryPending {
					fallbackReady = true
					fallback = r
					continue
				}
				return r.name, r.data, nil
			}
			errs = append(errs, fmt.Sprintf("%s: %v", r.source, r.err))
			if !primaryPending && !fallbackReady && backupsStarted && backupsPending == 0 {
				return returnError()
			}
		}
	}
}

// fetchOneImageDefault runs fetchOneImage with the production budgets.
func fetchOneImageDefault(ctx context.Context, order []string, fetchers map[string]imageFetcher) (string, []byte, error) {
	if len(order) == 0 {
		return "", nil, fmt.Errorf("没有可用来源")
	}
	return fetchOneImage(ctx, order, fetchers, sourcePrimaryBudget(order[0]), fetchBackupDelay, fetchTotalBudget)
}
