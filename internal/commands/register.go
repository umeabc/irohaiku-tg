// Package commands implements the bot commands using the shared core model.
package commands

import (
	"github.com/umeabc/irohaiku-tg/internal/config"
	"github.com/umeabc/irohaiku-tg/internal/core"
)

// Register wires every command into the dispatcher.
func Register(d *core.Dispatcher, cfg *config.Config) {
	d.Register("start", basicStart)
	d.Register("help", basicHelp)
	d.Register("ping", basicPing)
	d.Register("echo", basicEcho)
	d.Register("danbooru", danbooruHandler(cfg))
	d.Register("cosbooru", cosbooruHandler())
	d.Register("setu", setuHandler(cfg))
	d.Register("cos", cosHandler(cfg))
	d.Register("jk", jkHandler(cfg))
	d.Register("saoji", saojiHandler(cfg))
	d.Register("ip", ipHandler(cfg))
	d.Register("imgsearch", imgsearchHandler(cfg))
	d.Register("搜图", imgsearchHandler(cfg))
}
