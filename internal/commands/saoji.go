package commands

import (
	"context"
	"log/slog"

	"github.com/umeabc/irohaiku-tg/internal/config"
	"github.com/umeabc/irohaiku-tg/internal/core"
	"github.com/umeabc/irohaiku-tg/internal/sources"
)

func saojiHandler(cfg *config.Config) core.Handler {
	return func(ctx context.Context, in core.Input) (core.Result, error) {
		url, err := sources.SaojiPickImageURL(ctx)
		if err != nil {
			slog.Error("Saoji: 获取失败", "err", err)
			return core.TextResult("获取失败：" + err.Error()), nil
		}
		name, data, err := sources.SaojiDownload(ctx, url)
		if err != nil {
			slog.Error("Saoji: 下载失败", "err", err)
			return core.TextResult("获取失败：" + err.Error()), nil
		}
		return core.PhotoResult(name, data, "", true), nil
	}
}
