package mqtt

import (
	"io"
	"log/slog"
	"testing"
	"time"
)

type fakeMessage struct {
	payload  []byte
	retained bool
}

func (m fakeMessage) Duplicate() bool   { return false }
func (m fakeMessage) Qos() byte         { return 1 }
func (m fakeMessage) Retained() bool    { return m.retained }
func (m fakeMessage) Topic() string     { return "muehle/hf/pa/cmd" }
func (m fakeMessage) MessageID() uint16 { return 0 }
func (m fakeMessage) Payload() []byte   { return m.payload }
func (m fakeMessage) Ack()              {}

func TestCmdHandler(t *testing.T) {
	live := []byte(`{"action":"set_mode","value":"standby"}`)
	tests := []struct {
		name string
		msg  fakeMessage
		want int
	}{
		{"live command dispatched", fakeMessage{payload: live}, 1},
		{"retained command dropped", fakeMessage{payload: live, retained: true}, 0},
		{"empty clear-echo ignored", fakeMessage{}, 0},
		{"retained clear-echo ignored", fakeMessage{retained: true}, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var got [][]byte
			h := CmdHandler(slog.New(slog.NewTextHandler(io.Discard, nil)), func(p []byte) { got = append(got, p) })
			h(nil, tc.msg)
			if len(got) != tc.want {
				t.Fatalf("dispatched %d times, want %d", len(got), tc.want)
			}
			if tc.want == 1 && string(got[0]) != string(live) {
				t.Fatalf("dispatched %q, want %q", got[0], live)
			}
		})
	}
}

func TestOptionsDefaults(t *testing.T) {
	o := Options("tcp://b:1883", "muehle-hf-pa", "muehle/hf/pa/status", 5*time.Second,
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	if o.ClientID != "muehle-hf-pa" || o.Username != "" || o.Password != "" {
		t.Fatalf("identity: id=%q user=%q (Options must set no credentials)", o.ClientID, o.Username)
	}
	if o.ConnectRetryInterval != 5*time.Second {
		t.Fatalf("retry interval %v, want 5s", o.ConnectRetryInterval)
	}
	if !o.WillEnabled || o.WillTopic != "muehle/hf/pa/status" || string(o.WillPayload) != "offline" || !o.WillRetained || o.WillQos != 1 {
		t.Fatalf("will: %+v", o)
	}
	if !o.AutoReconnect || !o.ConnectRetry || o.OnConnectionLost == nil {
		t.Fatal("reconnect defaults not set")
	}
	if len(o.Servers) != 1 || o.Servers[0].Host != "b:1883" {
		t.Fatalf("servers: %v", o.Servers)
	}
}
