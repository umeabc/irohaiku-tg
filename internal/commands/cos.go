package commands

import (
	"context"
	"log/slog"

	"github.com/umeabc/irohaiku-tg/internal/config"
	"github.com/umeabc/irohaiku-tg/internal/core"
	"github.com/umeabc/irohaiku-tg/internal/sources"
)

func cosHandler(cfg *config.Config) core.Handler {
	return func(ctx context.Context, in core.Input) (core.Result, error) {
		url, err := sources.CosPickImageURL(ctx, cfg.JkapiKey)
		if err != nil {
			slog.Error("Cos: 获取失败", "err", err)
			return core.TextResult("获取失败：" + err.Error()), nil
		}
		name, data, err := sources.CosDownload(ctx, url)
		if err != nil {
			slog.Error("Cos: 下载失败", "err", err)
			return core.TextResult("获取失败：" + err.Error()), nil
		}
		return core.PhotoResult(name, data, "", false), nil
	}
}
