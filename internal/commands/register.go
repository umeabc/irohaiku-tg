// Package commands implements the bot commands using the shared core model.
package commands

import (
	"context"

	"github.com/umeabc/irohaiku-tg/internal/config"
	"github.com/umeabc/irohaiku-tg/internal/core"
	"github.com/umeabc/irohaiku-tg/internal/sources"
)

// Register wires every command into the dispatcher.
func Register(d *core.Dispatcher, cfg *config.Config) {
	d.Register("start", basicStart)
	d.Register("help", basicHelp)
	d.Register("ping", basicPing)
	d.Register("echo", basicEcho)
	d.Register("danbooru", danbooruHandler(cfg))
	d.Register("cosbooru", cosbooruHandler())
	d.Register("setu", setuHandler())
	d.Register("cos", albumHandler("cos", 3, false, sources.CosSourceOrder, func(ctx context.Context, src string) (string, error) {
		return sources.CosPickFromSource(ctx, src, cfg.JkapiKey)
	}, sources.CosDownload))
	d.Register("jk", albumHandler("jk", 3, false, sources.JkSourceOrder, sources.JkPickFromSource, sources.JkDownload))
	d.Register("saoji", albumHandler("saoji", 2, true, sources.SaojiSourceOrder, sources.SaojiPickFromSource, sources.SaojiDownload))
	d.Register("ip", ipHandler(cfg))
	d.Register("imgsearch", imgsearchHandler(cfg))
	d.Register("搜图", imgsearchHandler(cfg))
}
