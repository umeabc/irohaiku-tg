package commands

import (
	"context"
	"fmt"
	"log/slog"
	"sync"

	"github.com/umeabc/irohaiku-tg/internal/core"
)

// One job is one picture, possibly with its own follow-up caption. Workers
// never append to a shared slice: assembly in request order happens after Wait.
func fetchBatch(ctx context.Context, command string, count, parallel int, album bool, fetch func(context.Context) ([]core.Item, error)) core.Result {
	type slot struct {
		items []core.Item
		err   error
	}
	slots := make([]slot, count)
	jobs := make(chan int, count)
	for i := range slots {
		jobs <- i
	}
	close(jobs)
	var wg sync.WaitGroup
	for range min(count, parallel) {
		wg.Go(func() {
			for i := range jobs {
				if err := ctx.Err(); err != nil {
					slots[i].err = err
					continue
				}
				slots[i].items, slots[i].err = fetch(ctx)
			}
		})
	}
	wg.Wait()
	var items []core.Item
	var firstErr error
	succeeded := 0
	for i, s := range slots {
		if s.err != nil {
			if firstErr == nil {
				firstErr = s.err
			}
			slog.Warn("图片获取失败", "command", command, "index", i+1, "err", s.err)
			continue
		}
		succeeded++
		items = append(items, s.items...)
	}
	if firstErr != nil {
		if succeeded == 0 {
			return core.TextResult("获取失败：" + firstErr.Error())
		}
		items = append(items, core.Item{Text: fmt.Sprintf("已获取 %d 张，%d 张失败：%s", succeeded, count-succeeded, firstErr)})
	}
	return core.Result{Items: items, Album: album && succeeded > 1}
}

// Build one immutable source table per handler. Each picture makes a new
// independent weighted draw, including pictures in the same album.
func albumHandler(command string, parallel int, spoiler bool, order func() []string, pick func(context.Context, string) (string, error), download func(context.Context, string) (string, []byte, error)) core.Handler {
	fetchers := map[string]imageFetcher{}
	for _, src := range order() {
		fetchers[src] = retryOnNotFound(func(ctx context.Context) (string, error) { return pick(ctx, src) }, download)
	}
	return func(ctx context.Context, in core.Input) (core.Result, error) {
		count, err := parseMediaCount(in)
		if err != nil {
			return core.TextResult(err.Error()), nil
		}
		return fetchBatch(ctx, command, count, parallel, true, func(ctx context.Context) ([]core.Item, error) {
			name, data, err := fetchOneImageDefault(ctx, order(), fetchers)
			if err != nil {
				return nil, err
			}
			return []core.Item{{Image: &core.Image{Name: name, Data: data}, Spoiler: spoiler}}, nil
		}), nil
	}
}
