package commands

import (
	"context"

	"github.com/umeabc/irohaiku-tg/internal/core"
	"github.com/umeabc/irohaiku-tg/internal/sources"
)

func cosbooruHandler() core.Handler {
	return func(ctx context.Context, in core.Input) (core.Result, error) {
		count, tags, err := sources.ParseCosbooruArgs(in.Args)
		if err != nil {
			return core.TextResult(err.Error()), nil
		}
		pick := func(ctx context.Context) (sources.CosbooruPost, error) {
			return sources.PickCosbooruPost(ctx, tags)
		}
		return fetchBatch(ctx, "cosbooru", count, 3, false, func(ctx context.Context) ([]core.Item, error) {
			post, name, data, err := pickAndDownload(ctx, 2, pick, sources.DownloadCosbooruImage)
			if err != nil {
				return nil, err
			}
			return booruItems(name, data, sources.BuildCosbooruCaption(post), post.Rating), nil
		}), nil
	}
}
