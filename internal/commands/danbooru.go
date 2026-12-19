package commands

import (
	"context"
	"strings"
	"unicode/utf8"

	"github.com/umeabc/irohaiku-tg/internal/config"
	"github.com/umeabc/irohaiku-tg/internal/core"
	"github.com/umeabc/irohaiku-tg/internal/sources"
)

func booruItems(name string, data []byte, caption, rating string) []core.Item {
	item := core.Item{Image: &core.Image{Name: name, Data: data}}
	switch strings.ToLower(strings.TrimSpace(rating)) {
	case "q", "e", "questionable", "explicit":
		item.Spoiler = true
	}
	if utf8.RuneCountInString(caption) <= 1024 {
		item.Text = caption
		return []core.Item{item}
	}
	r := []rune(caption)
	return []core.Item{item, {Text: string(r[:min(len(r), 4096)])}}
}

func danbooruHandler(cfg *config.Config) core.Handler {
	return func(ctx context.Context, in core.Input) (core.Result, error) {
		count, tags, err := sources.ParseDanbooruArgs(in.Args)
		if err != nil {
			return core.TextResult(err.Error()), nil
		}
		pick := func(ctx context.Context) (sources.DanbooruPost, error) {
			return sources.PickDanbooruPost(ctx, tags, cfg.DanbooruLogin, cfg.DanbooruKey)
		}
		return fetchBatch(ctx, "danbooru", count, 3, false, func(ctx context.Context) ([]core.Item, error) {
			post, name, data, err := pickAndDownload(ctx, 2, pick, sources.DownloadDanbooruImage)
			if err != nil {
				return nil, err
			}
			return booruItems(name, data, sources.BuildDanbooruCaption(post), post.Rating), nil
		}), nil
	}
}
