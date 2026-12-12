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
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"codeberg.org/kgbvax/stationa/shared/logging"

	"autopush/internal/apns"
	"autopush/internal/config"
	"autopush/internal/engine"
	"autopush/internal/mqtt"
	"autopush/internal/store"
	"autopush/internal/tokens"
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
	sender := newSender(cfg, slotLog)

	st := store.File{Path: cfg.State.Path}
	loaded := loadState(st, slotLog)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	var eng *engine.Engine
	client := mqtt.New(ctx, cfg, func(pub mqtt.Publisher) mqtt.Handler {
		eng = engine.New(cfg, pub, st, loaded, slotLog, nil)
		return eng
	}, slotLog)
	eng.RunSender(ctx, sender, client.Do)
	srv := serveTokens(cfg, client, eng, slotLog)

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
	sctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = srv.Shutdown(sctx)
}

// newSender builds the APNs client. Without a key file the relay runs
// without pushes; a key file that does not load is fatal.
func newSender(cfg config.Config, log *slog.Logger) engine.Sender {
	if cfg.APNs.KeyFile == "" {
		log.Warn("apns.key_file is empty: no pushes (tokens and the card state are still kept)")
		return nil
	}
	key, err := os.ReadFile(cfg.APNs.KeyFile)
	if err != nil {
		slog.Error("read APNs key", "path", cfg.APNs.KeyFile, "err", err)
		os.Exit(2)
	}
	c, err := apns.New(apns.Config{
		KeyPEM: key, KeyID: cfg.APNs.KeyID, TeamID: cfg.APNs.TeamID, Topic: cfg.APNs.Topic,
		Production: cfg.APNs.Environment == "production",
	})
	if err != nil {
		slog.Error("APNs client", "err", err)
		os.Exit(2)
	}
	return c
}

// serveTokens runs the token endpoint for the phone. An upload is handed to
// the jobs worker; the handler never touches the engine.
func serveTokens(cfg config.Config, client *mqtt.Client, eng *engine.Engine, log *slog.Logger) *http.Server {
	h := tokens.NewHandler(cfg.Prefixes(), cfg.APNs.Environment, func(u tokens.Upload) {
		client.Do(func() { eng.Upload(u) })
	}, log)
	srv := &http.Server{Addr: cfg.HTTP.Listen, Handler: h, ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout: 30 * time.Second, WriteTimeout: 30 * time.Second}
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("token endpoint", "listen", cfg.HTTP.Listen, "err", err)
			os.Exit(1)
		}
	}()
	return srv
}

// loadState reads the state file. Missing, unreadable or corrupt → nil: the
// relay starts without a card and without tokens (the phone uploads again).
func loadState(st store.File, log *slog.Logger) *engine.Persisted {
	var p engine.Persisted
	err := st.Load(&p)
	switch {
	case err == nil:
		return &p
	case errors.Is(err, fs.ErrNotExist):
		log.Info("no state file; starting without a card and without tokens", "path", st.Path)
	default:
		log.Error("state file unreadable; starting without a card and without tokens", "path", st.Path, "err", err)
	}
	return nil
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
