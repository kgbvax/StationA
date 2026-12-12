// SPDX-License-Identifier: AGPL-3.0-or-later

// Command autopush is the push relay logic slot (muehle/hf/autopush). It
// reads the 75auto slot (muehle/hf/auto-op) and drives the Live Activity of
// hf_console on the iPhone through APNs, because iOS closes the broker link
// of the app in the background. The phone gives its push tokens to the
// relay over HTTP. See docs/autopush-mqtt-api.md.
package main

import (
	"context"
	"errors"
	"flag"
	"io/fs"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"codeberg.org/kgbvax/stationa/shared/logging"

	"autopush/internal/config"
	"autopush/internal/engine"
	"autopush/internal/mqtt"
)

func main() {
	// Logging convention (docs/conventions/logging.md): slog text on stderr
	// with a constant component attr.
	logger := slog.New(logging.NewHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo})).
		With("component", "autopush")
	slog.SetDefault(logger)

	def := config.Default()
	configPath := flag.String("config", "/etc/autopush/config.toml", "path to config TOML")
	broker := flag.String("broker", def.MQTT.Broker, "MQTT broker URL (overrides config)")
	flag.Parse()

	cfg := loadConfig(*configPath)
	if isFlagSet("broker") {
		cfg.MQTT.Broker = *broker
	}
	if err := cfg.Validate(); err != nil {
		slog.Error("invalid configuration", "err", err)
		os.Exit(2)
	}
	if cfg.MQTT.Broker == "" {
		slog.Error("no MQTT broker configured (set [mqtt].broker or -broker)")
		os.Exit(2)
	}
	slotLog := logger.With("slot", cfg.MQTT.Site+"/"+cfg.MQTT.Station+"/"+cfg.MQTT.Slot)
	if cfg.APNs.KeyFile == "" {
		slotLog.Warn("apns.key_file is empty: no pushes (tokens and the card state are still kept)")
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	client := mqtt.New(ctx, cfg, func(pub mqtt.Publisher) mqtt.Handler {
		return engine.New(cfg, pub, slotLog)
	}, slotLog)

	if err := client.Connect(ctx); err != nil {
		if ctx.Err() != nil {
			return // shut down while connecting
		}
		slog.Error("mqtt connect", "err", err)
		os.Exit(1)
	}
	defer client.Close()

	slotLog.Info("running", "source", cfg.Source.AutoOp, "environment", cfg.APNs.Environment, "listen", cfg.HTTP.Listen)
	<-ctx.Done()
	slog.Info("shutting down")
}

// loadConfig: a missing DEFAULT-path file runs on defaults + flags; an
// explicitly requested file that is missing or malformed is fatal.
func loadConfig(path string) config.Config {
	cfg, err := config.Load(path)
	if err == nil {
		return cfg
	}
	if errors.Is(err, fs.ErrNotExist) && !isFlagSet("config") {
		slog.Info("no config at default path; using defaults + flags", "path", path)
		return config.Default()
	}
	slog.Error("load config", "path", path, "err", err)
	os.Exit(2)
	return config.Config{}
}

func isFlagSet(name string) bool {
	set := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == name {
			set = true
		}
	})
	return set
}
