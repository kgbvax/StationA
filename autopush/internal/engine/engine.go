// SPDX-License-Identifier: AGPL-3.0-or-later

// Package engine is the runtime of the relay. It runs single-threaded on
// the jobs worker of internal/mqtt.
package engine

import (
	"encoding/json"
	"log/slog"

	schema "codeberg.org/kgbvax/stationa/shared/schema"

	"autopush/internal/config"
	"autopush/internal/mqtt"
)

// Engine holds the relay state.
type Engine struct {
	cfg  config.Config
	pub  mqtt.Publisher
	log  *slog.Logger
	self string
	up   bool
}

// New builds an engine.
func New(cfg config.Config, pub mqtt.Publisher, log *slog.Logger) *Engine {
	m := cfg.MQTT
	return &Engine{cfg: cfg, pub: pub, log: log, self: schema.SlotBase(m.Site, m.Station, m.Slot)}
}

// SetConnected records the broker link.
func (e *Engine) SetConnected(up bool) { e.up = up }

// AutoOpStatus takes the 75auto /status payload.
func (e *Engine) AutoOpStatus(p []byte) { e.log.Debug("auto-op status", "payload", string(p)) }

// AutoOpState takes the 75auto /state payload.
func (e *Engine) AutoOpState(p []byte) { e.log.Debug("auto-op state", "bytes", len(p)) }

// AutoOpBeat takes the 75auto /beat payload.
func (e *Engine) AutoOpBeat(p []byte) { e.log.Debug("auto-op beat", "bytes", len(p)) }

// Tick runs once a second.
func (e *Engine) Tick() {}

// Republish publishes /meta after a (re)connect.
func (e *Engine) Republish() { e.publishMeta() }

func (e *Engine) publishMeta() {
	meta := map[string]any{
		"schema":   "1.0",
		"role":     "push-relay",
		"link":     "none",
		"location": e.cfg.Location,
		"host":     e.cfg.Host,
		"capabilities": map[string]any{
			"reads":       []string{e.cfg.Source.AutoOp},
			"push":        "apns-liveactivity",
			"environment": e.cfg.APNs.Environment,
			"push_ready":  e.cfg.APNs.KeyFile != "",
		},
	}
	b, err := json.Marshal(meta)
	if err != nil {
		e.log.Error("marshal meta", "err", err)
		return
	}
	if err := e.pub.Publish(e.self+"/meta", 1, true, b); err != nil {
		e.log.Debug("meta not published", "err", err)
	}
}
