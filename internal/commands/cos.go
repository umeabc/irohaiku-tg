package commands

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/umeabc/irohaiku-tg/internal/config"
	"github.com/umeabc/irohaiku-tg/internal/core"
	"github.com/umeabc/irohaiku-tg/internal/sources"
)

func cosHandler(cfg *config.Config) core.Handler {
	return func(ctx context.Context, in core.Input) (core.Result, error) {
		// AstrBot 桥接调用不带数量参数：始终只返回一张。
		count, err := parseMediaCount(in)
		if err != nil {
			return core.TextResult(err.Error()), nil
		}
		var (
			items    []core.Item
			failures []string
			sent     int
		)
		for i := 0; i < count; i++ {
			if i > 0 {
				sources.Sleep(ctx, time.Second)
			}
			url, err := sources.CosPickImageURL(ctx, cfg.JkapiKey)
			if err != nil {
				slog.Error("Cos: 获取失败", "err", err)
				failures = append(failures, err.Error())
				continue
			}
			name, data, err := sources.CosDownload(ctx, url)
			if err != nil {
				slog.Error("Cos: 下载失败", "err", err)
				failures = append(failures, err.Error())
				continue
			}
			items = append(items, core.Item{Image: &core.Image{Name: name, Data: data}})
			sent++
		}
		if sent == 0 {
			return core.TextResult("获取失败：" + firstOr(failures, "未知错误")), nil
		}
		if len(failures) > 0 {
			items = append(items, core.Item{Text: fmt.Sprintf("已发送 %d 张，%d 张失败：%s", sent, len(failures), failures[0])})
		}
		return core.Result{Items: items, Album: sent > 1}, nil
	}
}
