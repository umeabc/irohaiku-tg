package commands

import (
	"context"
	"log/slog"
	"strings"

	"github.com/umeabc/irohaiku-tg/internal/config"
	"github.com/umeabc/irohaiku-tg/internal/core"
	"github.com/umeabc/irohaiku-tg/internal/sources"
)

func ipHandler(cfg *config.Config) core.Handler {
	return func(ctx context.Context, in core.Input) (core.Result, error) {
		raw := strings.TrimSpace(in.Args)
		tokens := strings.Fields(raw)
		if len(tokens) > 0 && strings.HasPrefix(tokens[0], "@") {
			tokens = tokens[1:]
		}
		if len(tokens) == 0 {
			return core.TextResult("用法：/ip <IP地址>\n例如：/ip 1.1.1.1 或 /ip 2400:3200::1"), nil
		}
		ip, err := sources.ValidateIP(tokens[0])
		if err != nil {
			return core.TextResult(err.Error()), nil
		}
		text, err := sources.QueryIP(ctx, ip)
		if err != nil {
			slog.Error("IP: 查询失败", "ip", ip, "err", err)
			return core.TextResult("查询失败：" + err.Error()), nil
		}
		if in.Bridge {
			if png, err := sources.RenderIPCard(text, "IP 信息查询"); err == nil {
				return core.Result{Items: []core.Item{{Image: &core.Image{Name: "ipinfo.png", Data: png}}}}, nil
			} else {
				slog.Warn("IP: 渲染图片失败，回退为文字", "err", err)
			}
		}
		return core.TextResult(text), nil
	}
}
