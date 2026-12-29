package bridge

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	sharedmqtt "codeberg.org/kgbvax/stationa/shared/mqtt"
	"codeberg.org/kgbvax/stationa/shared/mqtt/memopub"
	"flexbridge/internal/flexradio"
)

// set_nb and set_nr share one code path, so most tests run for both.
var dspKeys = []string{"nb", "nr"}

const dspSliceLine = "S0|slice 0 0 RF_frequency=14.200000 mode=USB active=1 tx=1 index_letter=A nr=0 nr_level=20 nb=0 nb_level=50"

// rawState returns the last published /state as a generic map, so a test can
// tell a missing field from a zero one.
func rawState(t *testing.T, pub *memopub.Recorder) map[string]any {
	t.Helper()
	var out map[string]any
	for _, m := range pub.Messages() {
		if m.Topic == testStateTopic {
			out = nil
			if err := json.Unmarshal(m.Payload, &out); err != nil {
				t.Fatal(err)
			}
		}
	}
	if out == nil {
		t.Fatal("no state published")
	}
	return out
}

func newDSPBridge(t *testing.T) (*Bridge, *memopub.Recorder, *fakeCommander, *recLogger) {
	t.Helper()
	b, pub := newTestBridge(t)
	log := &recLogger{}
	b.log = log
	fc := &fakeCommander{}
	b.SetCommander(fc)
	return b, pub, fc, log
}

func TestSetDSP_GoodValues(t *testing.T) {
	for _, key := range dspKeys {
		for _, tc := range []struct {
			value string
			on    bool
			level int
		}{
			{"on", true, 0}, {"off", false, 0}, {" ON ", true, 0},
			{"0", false, 0}, {"1", true, 1}, {"5", true, 5}, {"100", true, 100},
		} {
			t.Run(key+"/"+tc.value, func(t *testing.T) {
				b, _, fc, _ := newDSPBridge(t)
				handleLine(t, b, dspSliceLine)
				b.HandleCommand(cmdJSON("set_"+key, tc.value))
				want := []dspCall{{key, 0, tc.on, tc.level}}
				if got := fc.dsps(); !reflect.DeepEqual(got, want) {
					t.Errorf("calls = %v, want %v", got, want)
				}
			})
		}
	}
}

func TestSetDSP_BadValuesRejected(t *testing.T) {
	for _, key := range dspKeys {
		for _, v := range []string{"", "-1", "101", "5.5", "true", "toggle", "5 nr=1"} {
			t.Run(key+"/"+v, func(t *testing.T) {
				b, _, fc, log := newDSPBridge(t)
				handleLine(t, b, dspSliceLine)
				b.HandleCommand(cmdJSON("set_"+key, v))
				if got := fc.dsps(); len(got) != 0 {
					t.Errorf("bad value %q sent %v", v, got)
				}
				if len(log.warns) != 1 || !strings.Contains(log.warns[0], "set_"+key) {
					t.Errorf("warns = %q, want one that names set_%s", log.warns, key)
				}
			})
		}
	}
}

// In split the command goes to slice A, which the operator hears, not to the
// TX slice, and /state reports slice A's values.
func TestSetDSP_SplitTargetsSliceA(t *testing.T) {
	for _, key := range dspKeys {
		t.Run(key, func(t *testing.T) {
			b, pub, fc, _ := newDSPBridge(t)
			splitOn20m(t, b)
			handleLine(t, b, "S0|slice 0 0 "+key+"=0 "+key+"_level=11")
			handleLine(t, b, "S0|slice 1 0 "+key+"=1 "+key+"_level=77")
			b.HandleCommand(cmdJSON("set_"+key, "30"))
			if got, want := fc.dsps(), []dspCall{{key, 0, true, 30}}; !reflect.DeepEqual(got, want) {
				t.Errorf("calls = %v, want %v", got, want)
			}
			st := rawState(t, pub)
			if st[key] != false || st[key+"_level"] != 11.0 {
				t.Errorf("state %s=%v level=%v, want slice A's false/11", key, st[key], st[key+"_level"])
			}
		})
	}
}

func TestSetDSP_NoSliceNoOp(t *testing.T) {
	for _, key := range dspKeys {
		b, _, fc, log := newDSPBridge(t)
		b.HandleCommand(cmdJSON("set_"+key, "on"))
		if got := fc.dsps(); len(got) != 0 {
			t.Errorf("%s: calls = %v, want none", key, got)
		}
		if len(log.warns) != 1 {
			t.Errorf("%s: warns = %q, want one", key, log.warns)
		}
	}
}

func TestSetDSP_RadioOfflineNoOp(t *testing.T) {
	for _, key := range dspKeys {
		b, pub, _, log := newDSPBridge(t)
		handleLine(t, b, dspSliceLine)
		b.SetCommander(nil)
		pub.Reset()
		b.HandleCommand(cmdJSON("set_"+key, "on")) // must not panic
		if n := len(pub.Messages()); n != 0 {
			t.Errorf("%s: offline command published %d messages", key, n)
		}
		if len(log.warns) != 1 {
			t.Errorf("%s: warns = %q, want one", key, log.warns)
		}
		// Not held: a reconnect sends nothing for it.
		fc := &fakeCommander{}
		b.SetCommander(fc)
		if got := fc.dsps(); len(got) != 0 {
			t.Errorf("%s: offline command was sent on reconnect: %v", key, got)
		}
	}
}

type cmdMessage struct {
	payload  []byte
	retained bool
}

func (m cmdMessage) Duplicate() bool   { return false }
func (m cmdMessage) Qos() byte         { return 1 }
func (m cmdMessage) Retained() bool    { return m.retained }
func (m cmdMessage) Topic() string     { return "test/hf/radio/cmd" }
func (m cmdMessage) MessageID() uint16 { return 0 }
func (m cmdMessage) Payload() []byte   { return m.payload }
func (m cmdMessage) Ack()              {}

// The /cmd subscription (cmd/flexbridge/main.go) wraps the bridge in the shared
// CmdHandler, which drops a retained copy with a warning.
func TestSetDSP_RetainedIgnored(t *testing.T) {
	for _, key := range dspKeys {
		b, _, fc, _ := newDSPBridge(t)
		handleLine(t, b, dspSliceLine)
		var logged strings.Builder
		h := sharedmqtt.CmdHandler(slog.New(slog.NewTextHandler(&logged, nil)), b.HandleCommand)
		h(nil, cmdMessage{payload: cmdJSON("set_"+key, "on"), retained: true})
		if got := fc.dsps(); len(got) != 0 {
			t.Errorf("%s: retained command sent %v", key, got)
		}
		if !strings.Contains(logged.String(), "level=WARN") {
			t.Errorf("%s: no warning for a retained command: %q", key, logged.String())
		}
		h(nil, cmdMessage{payload: cmdJSON("set_"+key, "on")})
		if got := fc.dsps(); len(got) != 1 {
			t.Errorf("%s: live command calls = %v, want one", key, got)
		}
	}
}

// A field stays out of /state until the radio reports it; an off function is
// published as false and level 0 as 0, not left out.
func TestDSPState_OmittedUntilKnown(t *testing.T) {
	b, pub := newTestBridge(t)
	seedSlice(t, b, "14.200000")
	st := rawState(t, pub)
	for _, k := range []string{"nb", "nb_level", "nr", "nr_level"} {
		if v, ok := st[k]; ok {
			t.Errorf("%s = %v before the radio reported it, want absent", k, v)
		}
	}

	handleLine(t, b, "S0|slice 0 0 nb=0 nr_level=0")
	st = rawState(t, pub)
	if v, ok := st["nb"]; !ok || v != false {
		t.Errorf("nb = %v (present %v), want false", v, ok)
	}
	if v, ok := st["nr_level"]; !ok || v != 0.0 {
		t.Errorf("nr_level = %v (present %v), want 0", v, ok)
	}
	if _, ok := st["nr"]; ok {
		t.Error("nr published although only nr_level was reported")
	}

	// A change made in SmartSDR republishes /state.
	pub.Reset()
	handleLine(t, b, "S0|slice 0 0 nb=1 nb_level=35")
	st = rawState(t, pub)
	if st["nb"] != true || st["nb_level"] != 35.0 {
		t.Errorf("nb=%v nb_level=%v, want true/35", st["nb"], st["nb_level"])
	}

	// A disconnect makes the values unknown again.
	b.Reset()
	if _, ok := rawState(t, pub)["nb"]; ok {
		t.Error("nb still published after the radio link went down")
	}
}

// The radio does not echo a change to the client that made it, so the accepted
// reply moves /state; a refused one must not.
func TestDSPState_FollowsReply(t *testing.T) {
	for _, key := range dspKeys {
		t.Run(key, func(t *testing.T) {
			b, pub, _, log := newDSPBridge(t)
			handleLine(t, b, dspSliceLine)
			before := rawState(t, pub)

			cmd := fmt.Sprintf("slice set 0 %s=1 %s_level=5", key, key)
			b.HandleReply(flexradio.Reply{Seq: 5, Code: 0x5000002D, Command: cmd})
			after := rawState(t, pub)
			if after[key] != before[key] || after[key+"_level"] != before[key+"_level"] {
				t.Errorf("refused command changed state: %v -> %v", before, after)
			}
			if len(log.warns) != 1 {
				t.Errorf("refused command: warns = %q, want one", log.warns)
			}

			b.HandleReply(flexradio.Reply{Seq: 6, Command: cmd})
			if st := rawState(t, pub); st[key] != true || st[key+"_level"] != 5.0 {
				t.Errorf("after accept: %s=%v level=%v, want true/5", key, st[key], st[key+"_level"])
			}

			// Switching off keeps the level.
			b.HandleReply(flexradio.Reply{Seq: 7, Command: "slice set 0 " + key + "=0"})
			if st := rawState(t, pub); st[key] != false || st[key+"_level"] != 5.0 {
				t.Errorf("after off: %s=%v level=%v, want false/5", key, st[key], st[key+"_level"])
			}
		})
	}
}
