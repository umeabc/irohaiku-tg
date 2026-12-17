package commands

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/umeabc/irohaiku-tg/internal/config"
	"github.com/umeabc/irohaiku-tg/internal/core"
	"github.com/umeabc/irohaiku-tg/internal/sources"
)

const (
	imgsearchMaxFileBytes = 10 * 1024 * 1024
	imgsearchPendingTTL   = 120 * time.Second
	imgsearchPendingText  = "请发送要搜索的图片：\n" +
		"· 直接把 /imgsearch 作为图片的说明文字发送\n" +
		"· 或回复一张图片发送 /imgsearch\n" +
		"· 现在已经发送 /imgsearch 的话，120 秒内直接发图片即可"
)

type pendingKey struct {
	chatID int64
	userID int64
}

var (
	pendingMu  sync.Mutex
	pendingMap = map[pendingKey]time.Time{}
)

func pendingKeyFor(in core.Input) pendingKey {
	return pendingKey{chatID: in.ChatID, userID: in.UserID}
}

func imgsearchHandler(cfg *config.Config) core.Handler {
	return func(ctx context.Context, in core.Input) (core.Result, error) {
		key := pendingKeyFor(in)
		if in.FileID == "" {
			now := time.Now()
			pendingMu.Lock()
			for k, exp := range pendingMap {
				if exp.Before(now) {
					delete(pendingMap, k)
				}
			}
			pendingMap[key] = now.Add(imgsearchPendingTTL)
			pendingMu.Unlock()
			return core.TextResult(imgsearchPendingText), nil
		}
		pendingMu.Lock()
		delete(pendingMap, key)
		pendingMu.Unlock()
		return runImgsearch(ctx, cfg, in), nil
	}
}

func runImgsearch(ctx context.Context, cfg *config.Config, in core.Input) core.Result {
	if in.DownloadFile == nil {
		return core.TextResult("搜图失败：当前环境无法下载图片")
	}
	filename, data, err := in.DownloadFile(ctx, in.FileID)
	if err != nil {
		slog.Error("ImgSearch: 下载图片失败", "err", err)
		return core.TextResult("搜图失败：" + err.Error())
	}
	if len(data) > imgsearchMaxFileBytes {
		return core.TextResult(fmt.Sprintf("搜图失败：图片过大（%.1f MB > 10 MB），无法上传搜索", float64(len(data))/1024/1024))
	}
	text := sources.ImgsearchAll(ctx, filename, data, cfg.SaucenaoKey)
	return core.TextResult(text)
}

// ImgsearchPending handles a non-command image message when the chat/user has a
// pending /imgsearch window. The Telegram frontend has already verified that the
// message has an image and that its caption does not start with a command.
func ImgsearchPending(ctx context.Context, cfg *config.Config, in core.Input) (core.Result, bool) {
	key := pendingKeyFor(in)
	now := time.Now()
	pendingMu.Lock()
	exp, ok := pendingMap[key]
	if !ok {
		pendingMu.Unlock()
		return core.Result{}, false
	}
	if exp.Before(now) {
		delete(pendingMap, key)
		pendingMu.Unlock()
		return core.Result{}, false
	}
	if in.FileID == "" {
		pendingMu.Unlock()
		return core.Result{}, false
	}
	delete(pendingMap, key)
	pendingMu.Unlock()
	return runImgsearch(ctx, cfg, in), true
}
