package commands

import (
	"context"
	"log/slog"

	"github.com/umeabc/irohaiku-tg/internal/config"
	"github.com/umeabc/irohaiku-tg/internal/core"
	"github.com/umeabc/irohaiku-tg/internal/sources"
)

func setuHandler(cfg *config.Config) core.Handler {
	return func(ctx context.Context, in core.Input) (core.Result, error) {
		r18, aiType, tags, err := sources.ParseSetuArgs(in.Args)
		if err != nil {
			return core.TextResult(err.Error()), nil
		}
		post, err := sources.FetchSetuPost(ctx, r18, aiType, tags)
		if err != nil {
			slog.Error("Setu: 获取失败", "r18", r18, "aiType", aiType, "tags", tags, "err", err)
			return core.TextResult("获取失败：" + err.Error()), nil
		}
		name, data, err := sources.DownloadSetuImage(ctx, post)
		if err != nil {
			slog.Error("Setu: 图片下载失败", "pid", post.PID, "r18", post.R18, "aiType", post.AIType, "urls", post.URLs, "err", err)
			return core.TextResult("获取失败：" + err.Error()), nil
		}
		caption := sources.BuildSetuCaption(post)
		return core.Result{Items: []core.Item{{
			Text:    caption,
			Image:   &core.Image{Name: name, Data: data},
			Spoiler: post.R18,
			HTML:    true,
		}}}, nil
	}
}
