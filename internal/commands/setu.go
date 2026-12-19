package commands

import (
	"context"

	"github.com/umeabc/irohaiku-tg/internal/core"
	"github.com/umeabc/irohaiku-tg/internal/sources"
)

func setuHandler() core.Handler {
	return func(ctx context.Context, in core.Input) (core.Result, error) {
		count, rest, err := parseCountPrefix(in.Args)
		if err != nil {
			return core.TextResult(err.Error()), nil
		}
		r18, aiType, tags, err := sources.ParseSetuArgs(rest)
		if err != nil {
			return core.TextResult(err.Error()), nil
		}
		pick := func(ctx context.Context) (*sources.SetuItem, error) {
			return sources.FetchSetuPost(ctx, r18, aiType, tags)
		}
		return fetchBatch(ctx, "setu", count, 3, false, func(ctx context.Context) ([]core.Item, error) {
			post, name, data, err := pickAndDownload(ctx, 2, pick, sources.DownloadSetuImage)
			if err != nil {
				return nil, err
			}
			return []core.Item{{Text: sources.BuildSetuCaption(post), Image: &core.Image{Name: name, Data: data}, Spoiler: post.R18, HTML: true}}, nil
		}), nil
	}
}
