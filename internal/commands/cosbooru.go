package commands

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/umeabc/irohaiku-tg/internal/core"
	"github.com/umeabc/irohaiku-tg/internal/sources"
)

func cosbooruHandler() core.Handler {
	return func(ctx context.Context, in core.Input) (core.Result, error) {
		count, tags, err := sources.ParseCosbooruArgs(in.Args)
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
			var (
				post sources.CosbooruPost
				name string
				data []byte
			)
			for attempt := 0; attempt < 2; attempt++ {
				post, err = sources.PickCosbooruPost(ctx, tags)
				if err != nil {
					break
				}
				name, data, err = sources.DownloadCosbooruImage(ctx, post)
				if err == nil || !sources.IsHTTPNotFound(err) {
					break
				}
			}
			if err != nil {
				slog.Error("Cosbooru: 获取或下载失败", "tags", tags, "id", post.ID, "err", err)
				failures = append(failures, err.Error())
				continue
			}
			caption := sources.BuildCosbooruCaption(post)
			rating := strings.ToLower(strings.TrimSpace(post.Rating))
			spoiler := rating == "q" || rating == "e" || rating == "questionable" || rating == "explicit"
			img := &core.Image{Name: name, Data: data}
			if utf8.RuneCountInString(caption) <= 1024 {
				items = append(items, core.Item{Text: caption, Image: img, Spoiler: spoiler})
			} else {
				items = append(items, core.Item{Image: img, Spoiler: spoiler})
				items = append(items, core.Item{Text: truncateRunes(caption, 4096)})
			}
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
