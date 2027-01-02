package bridge

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"codeberg.org/kgbvax/stationa/shared/mqtt/memopub"

	"aziloop-rxloopctrl-bridge/internal/aziloop"
)

type nopLog struct{}

func (nopLog) Infof(string, ...any)  {}
func (nopLog) Warnf(string, ...any)  {}
func (nopLog) Errorf(string, ...any) {}

type fakeCmd struct{ calls []string }

func (f *fakeCmd) add(s string, v any) error {
	f.calls = append(f.calls, fmt.Sprintf("%s=%v", s, v))
	return nil
}
func (f *fakeCmd) SetAzimuth(az int) error    { return f.add("az", az) }
func (f *fakeCmd) SetMode(m string) error     { return f.add("mode", m) }
func (f *fakeCmd) SetPreamp(on bool) error    { return f.add("preamp", on) }
func (f *fakeCmd) SetAttenuator(db int) error { return f.add("atten", db) }
func (f *fakeCmd) SetPower(on bool) error     { return f.add("power", on) }

func newBridge() (*Bridge, *fakeCmd, *memopub.Recorder) {
	f, p := &fakeCmd{}, memopub.New()
	return New(Config{Site: "muehle", Station: "hf", Slot: "rx-loop-ctrl", Location: "bauwagen", Host: "scmino",
		DeviceModel: "AziLoop DF-72", DeviceLink: "ethernet", RxInput: "rx_a", RxInputMain: "ant1"}, f, p, nopLog{}), f, p
}

func TestHandleCommand(t *testing.T) {
	b, f, _ := newBridge()
	for _, p := range []string{
		`{"action":"set_az","value":233}`,
		`{"action":"set_az","value":358}`,
		`{"action":"set_az","value":0}`,
		`{"action":"set_pattern","value":"cardioid"}`,
		`{"action":"set_pattern","value":"bidirectional"}`,
		`{"action":"set_preamp","value":true}`,
		`{"action":"set_attenuator","value":12}`,
		`{"action":"set_power","value":false}`,
		// refused:
		`{"action":"set_az","value":361}`,
		`{"action":"set_az","value":-5}`,
		`{"action":"set_az","value":"north"}`,
		`{"action":"set_az","value":null}`,
		`{"action":"set_az"}`,
		`{"action":"set_pattern","value":"omni"}`,
		`{"action":"set_preamp","value":"on"}`,
		`{"action":"set_attenuator","value":7}`,
		`{"action":"set_attenuator","value":6.5}`,
		`{"action":"transmit","value":1}`,
		`not json`,
	} {
		b.HandleCommand([]byte(p))
	}
	want := "az=235 az=0 az=0 mode=K9AY mode=LOOP preamp=true atten=12 power=false"
	if got := strings.Join(f.calls, " "); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func lastState(t *testing.T, p *memopub.Recorder) map[string]any {
	t.Helper()
	msgs := p.Messages()
	m := msgs[len(msgs)-1]
	if m.Topic != "muehle/hf/rx-loop-ctrl/state" || !m.Retained {
		t.Fatalf("%s retained %v", m.Topic, m.Retained)
	}
	var v map[string]any
	if err := json.Unmarshal(m.Payload, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestState(t *testing.T) {
	b, _, p := newBridge()
	b.RepublishState()
	if n := len(p.Messages()); n != 0 {
		t.Fatalf("%d messages before the first status", n)
	}
	st := aziloop.Status{Power: true, Mode: aziloop.ModeLoop, Az: 185, Preamp: true, AttenDB: 6}
	b.HandleStatus(st)
	b.HandleStatus(st) // the same: not sent again
	if n := len(p.Messages()); n != 1 {
		t.Fatalf("%d messages, want 1", n)
	}
	v := lastState(t, p)
	for k, want := range map[string]any{"az": 185.0, "pattern": "bidirectional", "power": true, "preamp": true,
		"atten_db": 6.0, "isolated": false, "rx_input": "rx_a", "rx_input_main": "ant1", "device_online": true} {
		if v[k] != want {
			t.Errorf("%s = %v, want %v", k, v[k], want)
		}
	}
	if v["ts"] == nil {
		t.Error("no ts")
	}
	b.SetOffline("no answer")
	v = lastState(t, p)
	if v["device_online"] != false || v["error"] != "no answer" || v["az"] != 185.0 {
		t.Fatalf("offline state %v", v)
	}
	b.HandleStatus(st)
	if v = lastState(t, p); v["device_online"] != true || v["error"] != nil {
		t.Fatalf("state after the return %v", v)
	}
}

// A PC that sleeps when the bridge starts still gives a state.
func TestTheFirstStateCanBeOffline(t *testing.T) {
	b, _, p := newBridge()
	b.SetOffline("")
	if v := lastState(t, p); v["device_online"] != false {
		t.Fatalf("%v", v)
	}
}

func TestMeta(t *testing.T) {
	b, _, p := newBridge()
	b.PublishMeta()
	m := p.Messages()[0]
	var v struct {
		Schema, Role, Link, Location, Host string
		Device                             struct{ Model string }
		Capabilities                       map[string]any
	}
	if err := json.Unmarshal(m.Payload, &v); err != nil {
		t.Fatal(err)
	}
	if m.Topic != "muehle/hf/rx-loop-ctrl/meta" || !m.Retained || v.Schema != "1.0" || v.Role != "rx-loop-ctrl" ||
		v.Link != "ethernet" || v.Location != "bauwagen" || v.Host != "scmino" || v.Device.Model != "AziLoop DF-72" || len(v.Capabilities) != 4 {
		t.Fatalf("%s %s", m.Topic, m.Payload)
	}
}
