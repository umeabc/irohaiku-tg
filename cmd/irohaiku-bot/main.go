package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/umeabc/irohaiku-tg/internal/bridge"
	"github.com/umeabc/irohaiku-tg/internal/commands"
	"github.com/umeabc/irohaiku-tg/internal/config"
	"github.com/umeabc/irohaiku-tg/internal/core"
	"github.com/umeabc/irohaiku-tg/internal/telegram"
)

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))

	envFile := ".env"
	if len(os.Args) > 1 {
		envFile = os.Args[1]
	}
	cfg, err := config.Load(envFile)
	if err != nil {
		slog.Error("配置错误", "err", err)
		os.Exit(1)
	}

	disp := core.NewDispatcher()
	commands.Register(disp, cfg)

	br := bridge.New(cfg, disp)
	httpServer := &http.Server{
		Addr:              cfg.Host + ":" + cfg.Port,
		Handler:           br.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		slog.Info("AstrBot bridge listening", "addr", httpServer.Addr, "invoke", cfg.BridgePath, "health", cfg.BridgeHealthPath)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("bridge server failed", "err", err)
			os.Exit(1)
		}
	}()

	bot, err := telegram.New(cfg, disp)
	if err != nil {
		slog.Error("telegram init failed", "err", err)
		os.Exit(1)
	}

	go func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
		<-sig
		slog.Info("shutting down")
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(ctx)
		bot.Stop()
	}()

	bot.Start()
}
