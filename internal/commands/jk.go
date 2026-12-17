package commands

import (
	"context"
	"log/slog"

	"github.com/umeabc/irohaiku-tg/internal/config"
	"github.com/umeabc/irohaiku-tg/internal/core"
	"github.com/umeabc/irohaiku-tg/internal/sources"
)

func jkHandler(cfg *config.Config) core.Handler {
	return func(ctx context.Context, in core.Input) (core.Result, error) {
		url, err := sources.JkPickImageURL(ctx)
		if err != nil {
			slog.Error("JK: 获取失败", "err", err)
			return core.TextResult("获取失败：" + err.Error()), nil
		}
		name, data, err := sources.JkDownload(ctx, url)
		if err != nil {
			slog.Error("JK: 下载失败", "err", err)
			return core.TextResult("获取失败：" + err.Error()), nil
		}
		return core.PhotoResult(name, data, "", false), nil
	}
}
