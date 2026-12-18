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

func setuHandler(cfg *config.Config) core.Handler {
	return func(ctx context.Context, in core.Input) (core.Result, error) {
		count, rest, err := parseCountPrefix(in.Args)
		if err != nil {
			return core.TextResult(err.Error()), nil
		}
		r18, aiType, tags, err := sources.ParseSetuArgs(rest)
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
			post, err := sources.FetchSetuPost(ctx, r18, aiType, tags)
			if err != nil {
				slog.Error("Setu: 获取失败", "r18", r18, "aiType", aiType, "tags", tags, "err", err)
				failures = append(failures, err.Error())
				continue
			}
			name, data, err := sources.DownloadSetuImage(ctx, post)
			if err != nil {
				slog.Error("Setu: 图片下载失败", "pid", post.PID, "r18", post.R18, "aiType", post.AIType, "urls", post.URLs, "err", err)
				failures = append(failures, err.Error())
				continue
			}
			caption := sources.BuildSetuCaption(post)
			items = append(items, core.Item{
				Text:    caption,
				Image:   &core.Image{Name: name, Data: data},
				Spoiler: post.R18,
				HTML:    true,
			})
			sent++
		}
		if sent == 0 {
			return core.TextResult("获取失败：" + firstOr(failures, "未知错误")), nil
		}
		if len(failures) > 0 {
			items = append(items, core.Item{Text: fmt.Sprintf("已发送 %d 张，%d 张失败：%s", sent, len(failures), failures[0])})
		}
		return core.Result{Items: items}, nil
	}
}
