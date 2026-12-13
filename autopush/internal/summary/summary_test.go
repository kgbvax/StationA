// SPDX-License-Identifier: AGPL-3.0-or-later

package summary

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

// doc builds a /state document of a running live session and applies mods.
func doc(seq int64, mods ...func(map[string]any)) []byte {
	d := map[string]any{
		"ts":      "2026-12-12T18:00:00Z",
		"seq":     seq,
		"now_ms":  1795703561000,
		"session": map[string]any{"state": "running", "rule_set": "everyday.gess", "mode": "auto", "source": "live", "ends_at_ms": 0},
		"station": map[string]any{
			"band": "20m", "dx_call": "", "de_call": "DL9ET", "qso_stage": "",
			"congestion": []any{
				map[string]any{"periods": "even", "next": false, "occupied_pct": 12},
				map[string]any{"periods": "odd", "next": true, "occupied_pct": 41},
			},
		},
		"presence_end_ms": 0,
		"pending":         nil,
		"latched":         false,
		"stop_reason":     "",
	}
	for _, m := range mods {
		m(d)
	}
	b, err := json.Marshal(d)
	if err != nil {
		panic(err)
	}
	return b
}

func session(d map[string]any) map[string]any { return d["session"].(map[string]any) }
func station(d map[string]any) map[string]any { return d["station"].(map[string]any) }

func withState(s string) func(map[string]any) {
	return func(d map[string]any) { session(d)["state"] = s }
}
func withSource(s string) func(map[string]any) {
	return func(d map[string]any) { session(d)["source"] = s }
}
func withDX(c string) func(map[string]any) {
	return func(d map[string]any) { station(d)["dx_call"] = c }
}
func withStage(s string) func(map[string]any) {
	return func(d map[string]any) { station(d)["qso_stage"] = s }
}
func withPending(c string) func(map[string]any) {
	return func(d map[string]any) {
		d["pending"] = map[string]any{"id": 7, "rule": "r", "action": "call-station", "call": c}
	}
}
func withLatched(reason string) func(map[string]any) {
	return func(d map[string]any) { d["latched"] = true; d["stop_reason"] = reason }
}
func withBusy(pct int) func(map[string]any) {
	return func(d map[string]any) {
		station(d)["congestion"] = []any{map[string]any{"periods": "odd", "next": true, "occupied_pct": pct}}
	}
}

func mustParse(t *testing.T, b []byte) View {
	t.Helper()
	v, err := ParseState(b)
	if err != nil {
		t.Fatalf("ParseState: %v", err)
	}
	return v
}

func TestParseStateReadsTheCardFields(t *testing.T) {
	v := mustParse(t, doc(1234, withDX("VK9XQ"), withStage("R+RPT"), withPending("K1ABC"),
		func(d map[string]any) { d["presence_end_ms"] = 1795707161999; session(d)["mode"] = "confirm" }))
	want := View{
		Seq: 1234, Source: "live", SessionState: "running", Mode: "confirm",
		Band: "20m", DXCall: "VK9XQ", DECall: "DL9ET", Stage: "R+RPT", BusyPct: 41,
		PresenceEndMs: 1795707161999, PendingCall: "K1ABC",
	}
	if v != want {
		t.Fatalf("view = %+v\nwant   %+v", v, want)
	}
	c := v.Content()
	wantC := Content{
		State: "running", Mode: "confirm", Band: "20m", DXCall: "VK9XQ", Stage: "R+RPT",
		BusyPct: 41, PresenceEnd: 1795707161, PendingCall: "K1ABC",
	}
	if c != wantC {
		t.Fatalf("content = %+v\nwant      %+v", c, wantC)
	}
}

func TestParseStateMissingOptionalFields(t *testing.T) {
	v := mustParse(t, []byte(`{"seq":3,"session":{"state":"not-started","source":"live"}}`))
	if v.Seq != 3 || v.SessionState != "not-started" || v.BusyPct != -1 || v.Band != "" || v.PendingCall != "" {
		t.Fatalf("view = %+v", v)
	}
	// Congestion without a next entry: busy unknown.
	v = mustParse(t, []byte(`{"seq":3,"session":{},"station":{"congestion":[{"next":false,"occupied_pct":5}]}}`))
	if v.BusyPct != -1 {
		t.Fatalf("busy = %d, want -1", v.BusyPct)
	}
}

func TestParseStateRefusesMalformedDocuments(t *testing.T) {
	for _, in := range []string{
		``, `{`, `null`, `[]`, `"x"`,
		`{"session":{"state":"running"}}`,
		`{"seq":"1","session":{}}`,
		`{"seq":1}`,
		`{"seq":1,"session":null}`,
		`{"seq":1,"session":"running"}`,
		`{"seq":1,"session":{"state":3}}`,
		`{"seq":1,"session":{},"station":{"congestion":{}}}`,
		`{"seq":1,"session":{},"station":{"congestion":[{"next":true,"occupied_pct":"41"}]}}`,
		`{"seq":1,"session":{},"pending":{"call":5}}`,
		`{"seq":1,"session":{},"latched":"yes"}`,
		`{"seq":1,"session":{},"presence_end_ms":"soon"}`,
	} {
		if _, err := ParseState([]byte(in)); err == nil {
			t.Errorf("ParseState(%q) gave no error", in)
		}
	}
}

func TestContentState(t *testing.T) {
	cases := []struct {
		state   string
		latched bool
		want    string
		reason  string
	}{
		{"connecting", false, "connecting", ""},
		{"running", false, "running", ""},
		{"running", true, "stopped", "Operator stop."},
		{"connecting", true, "stopped", "Operator stop."},
		{"ended", false, "ended", ""},
		{"ended", true, "ended", ""},
		{"not-started", false, "ended", ""},
	}
	for _, c := range cases {
		mods := []func(map[string]any){withState(c.state)}
		if c.latched {
			mods = append(mods, withLatched("Operator stop."))
		}
		got := mustParse(t, doc(1, mods...)).Content()
		if got.State != c.want || got.StopReason != c.reason {
			t.Errorf("%s latched=%v: state %q reason %q, want %q %q", c.state, c.latched, got.State, got.StopReason, c.want, c.reason)
		}
	}
}

func TestStopReasonIsCutOnAUTF8Boundary(t *testing.T) {
	// 1000 bytes of two-byte runes: 160 bytes fit exactly.
	c := mustParse(t, doc(1, withLatched(strings.Repeat("ä", 500)))).Content()
	if len(c.StopReason) != 160 || !utf8.ValidString(c.StopReason) {
		t.Fatalf("stop reason: %d bytes, valid %v", len(c.StopReason), utf8.ValidString(c.StopReason))
	}
	// Shifted by one byte: byte 160 starts a rune, so the cut is at 159.
	c = mustParse(t, doc(1, withLatched("a"+strings.Repeat("ä", 500)))).Content()
	if len(c.StopReason) != 159 || !utf8.ValidString(c.StopReason) {
		t.Fatalf("shifted stop reason: %d bytes, valid %v", len(c.StopReason), utf8.ValidString(c.StopReason))
	}
}

func TestCallsAreCutTo20Bytes(t *testing.T) {
	long := strings.Repeat("Ö", 15) // 30 bytes
	v := mustParse(t, doc(1, withDX(long), withPending(long), func(d map[string]any) { station(d)["de_call"] = long }))
	for name, s := range map[string]string{"dx": v.DXCall, "pending": v.PendingCall, "de": v.DECall} {
		if len(s) != 20 || !utf8.ValidString(s) {
			t.Errorf("%s call: %q (%d bytes)", name, s, len(s))
		}
	}
}

func TestContentJSONHasOnlyNumbersAndStrings(t *testing.T) {
	c := mustParse(t, doc(1, withDX("VK9XQ"), withLatched("x"))).Content()
	c.OfflineSince, c.Updated = 1795703561, 1795703562
	b, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"state": "s", "mode": "s", "band": "s", "dx_call": "s", "stage": "s", "busy_pct": "n",
		"presence_end": "n", "pending_call": "s", "stop_reason": "s", "offline_since": "n", "updated": "n",
	}
	if len(m) != len(want) {
		t.Fatalf("keys = %v", m)
	}
	for k, kind := range want {
		v, ok := m[k]
		if !ok {
			t.Errorf("key %q missing", k)
			continue
		}
		switch v.(type) {
		case string:
			if kind != "s" {
				t.Errorf("%q is a string, want a number", k)
			}
		case float64:
			if kind != "n" {
				t.Errorf("%q is a number, want a string", k)
			}
		default:
			t.Errorf("%q has type %T", k, v)
		}
	}
}
