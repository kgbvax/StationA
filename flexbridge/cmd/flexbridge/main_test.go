package main

import (
	"io"
	"log/slog"
	"testing"
)

type fakeMsg struct {
	retained bool
	payload  []byte
}

func (m fakeMsg) Retained() bool  { return m.retained }
func (m fakeMsg) Topic() string   { return "muehle/hf/radio/cmd" }
func (m fakeMsg) Payload() []byte { return m.payload }

func TestDispatchCmd_RetainedSetRFPowerIgnored(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	payload := []byte(`{"action":"set_rf_power","value":"50"}`)
	var got [][]byte
	handler := func(p []byte) { got = append(got, p) }

	dispatchCmd(fakeMsg{retained: true, payload: payload}, handler, log)
	if len(got) != 0 {
		t.Fatalf("retained set_rf_power reached the handler: %s", got)
	}
	dispatchCmd(fakeMsg{retained: false, payload: payload}, handler, log)
	if len(got) != 1 || string(got[0]) != string(payload) {
		t.Fatalf("live set_rf_power: handler got %q, want one call with %s", got, payload)
	}
}
