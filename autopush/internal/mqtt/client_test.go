// SPDX-License-Identifier: AGPL-3.0-or-later

package mqtt

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"autopush/internal/config"
)

type nopHandler struct{}

func (nopHandler) SetConnected(bool)    {}
func (nopHandler) AutoOpStatus([]byte) {}
func (nopHandler) AutoOpState([]byte)  {}
func (nopHandler) AutoOpBeat([]byte)   {}
func (nopHandler) Tick()               {}
func (nopHandler) Republish()          {}

func testClient(t *testing.T) *Client {
	t.Helper()
	cfg := config.Default()
	cfg.MQTT.Site, cfg.MQTT.Station, cfg.MQTT.Broker = "muehle", "hf", "tcp://127.0.0.1:1"
	cfg.Location, cfg.Host = "bauwagen", "scmino"
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return New(ctx, cfg, func(Publisher) Handler { return nopHandler{} }, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func TestOptions(t *testing.T) {
	o := testClient(t).buildOptions()
	if !o.CleanSession {
		t.Fatal("CleanSession must be true")
	}
	if !o.AutoReconnect || !o.ConnectRetry || !o.WillEnabled || !o.WillRetained ||
		o.WillTopic != "muehle/hf/autopush/status" || string(o.WillPayload) != "offline" {
		t.Fatalf("options: auto %v retry %v will %v %q %q", o.AutoReconnect, o.ConnectRetry, o.WillEnabled, o.WillTopic, o.WillPayload)
	}
	if o.ClientID != "muehle-hf-autopush" {
		t.Fatalf("client id %q", o.ClientID)
	}
}

func TestTopics(t *testing.T) {
	want := []string{"muehle/hf/auto-op/status", "muehle/hf/auto-op/state", "muehle/hf/auto-op/beat"}
	got := testClient(t).Topics()
	if len(got) != len(want) {
		t.Fatalf("got %d subscriptions", len(got))
	}
	for i, w := range want {
		if got[i].Topic != w || got[i].QoS != 1 {
			t.Errorf("sub %d = %s qos %d, want %s qos 1", i, got[i].Topic, got[i].QoS, w)
		}
	}
}
