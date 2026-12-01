package autoop

// A cross-check of the signing against the verifier of 75auto. The code below the
// marker is a verbatim copy of the receiving side of 75auto
// (internal/remote/command.go: command, signedText, signed, window and the value
// decoding of start_session and my_call from do, on the claude/antcompare-my-call
// work). If 75auto changes its verification, update the copy.

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// ---- copied from 75auto internal/remote/command.go --------------------------

type command75 struct {
	Action string          `json:"action"`
	Value  json.RawMessage `json:"value"`
	TS     string          `json:"ts"`
	CmdID  string          `json:"cmd_id"`
	Sig    string          `json:"sig"`
}

type startValue75 struct {
	RuleSet string `json:"rule_set"`
	Mode    string `json:"mode"`
	MaxS    *int64 `json:"max_s"`
}

type myCallValue75 struct {
	Call string `json:"call"`
	Port string `json:"port"`
}

func signedText75(c command75) []byte {
	var buf bytes.Buffer
	str := func(s string) {
		e := json.NewEncoder(&buf)
		e.SetEscapeHTML(false)
		_ = e.Encode(s)
		buf.Truncate(buf.Len() - 1)
	}
	buf.WriteString(`{"action":`)
	str(c.Action)
	buf.WriteString(`,"value":`)
	var v bytes.Buffer
	if len(c.Value) == 0 || json.Compact(&v, c.Value) != nil {
		v.Reset()
		v.WriteString("null")
	}
	buf.Write(v.Bytes())
	buf.WriteString(`,"ts":`)
	str(c.TS)
	buf.WriteString(`,"cmd_id":`)
	str(c.CmdID)
	buf.WriteString(`}`)
	return buf.Bytes()
}

func signed75(key []byte, m command75) bool {
	got, err := hex.DecodeString(strings.ToLower(m.Sig))
	if err != nil || len(key) == 0 {
		return false
	}
	h := hmac.New(sha256.New, key)
	h.Write(signedText75(m))
	return hmac.Equal(got, h.Sum(nil))
}

func window75(m command75, now time.Time) string {
	ts, err := time.Parse(time.RFC3339Nano, m.TS)
	if err != nil {
		return "too old"
	}
	limit := 15 * time.Second
	if m.Action == "stop" {
		limit = 60 * time.Second
	}
	switch {
	case now.Sub(ts) > limit:
		return "too old"
	case ts.Sub(now) > 5*time.Second:
		return "too new"
	}
	return ""
}

// ---- end of the copy ---------------------------------------------------------

// receive75 is what 75auto does with a /cmd payload up to the action: unmarshal,
// verify, window.
func receive75(t *testing.T, key, payload []byte, now time.Time) command75 {
	t.Helper()
	var m command75
	if err := json.Unmarshal(payload, &m); err != nil {
		t.Fatalf("75auto: bad JSON: %v (%s)", err, payload)
	}
	if !signed75(key, m) {
		t.Fatalf("75auto: bad signature for %s", payload)
	}
	if why := window75(m, now); why != "" {
		t.Fatalf("75auto: %s for %s", why, payload)
	}
	return m
}

func TestSignaturesVerifyWith75auto(t *testing.T) {
	key := vectorKey()
	now := time.Date(2026, 12, 2, 21, 4, 2, 400e6, time.UTC)

	// my_call with a port: key order call, port; 75auto decodes it strictly.
	b, err := Marshal(key, ActMyCal, MyCallValue{Call: "DL9ET/P", Port: "port6"}, now, "0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	m := receive75(t, key, b, now)
	if string(m.Value) != `{"call":"DL9ET/P","port":"port6"}` {
		t.Errorf("my_call value %s", m.Value)
	}
	var mc myCallValue75
	d := json.NewDecoder(bytes.NewReader(m.Value))
	d.DisallowUnknownFields()
	if err := d.Decode(&mc); err != nil || mc.Call != "DL9ET/P" || mc.Port != "port6" {
		t.Errorf("75auto my_call decode: %+v %v", mc, err)
	}

	// my_call without a port (the cleanup): only the call key.
	b, _ = Marshal(key, ActMyCal, MyCallValue{Call: "DL9ET"}, now, "1111111111111111")
	m = receive75(t, key, b, now)
	if string(m.Value) != `{"call":"DL9ET"}` {
		t.Errorf("my_call value %s", m.Value)
	}

	// start_session with max_s: key order rule_set, mode, max_s.
	b, _ = Marshal(key, ActStart, StartValue{RuleSet: "antcompare.gess", Mode: "auto", MaxS: 6420}, now, "2222222222222222")
	m = receive75(t, key, b, now)
	if string(m.Value) != `{"rule_set":"antcompare.gess","mode":"auto","max_s":6420}` {
		t.Errorf("start value %s", m.Value)
	}
	var sv startValue75
	if err := json.Unmarshal(m.Value, &sv); err != nil || sv.RuleSet != "antcompare.gess" || sv.Mode != "auto" ||
		sv.MaxS == nil || *sv.MaxS != 6420 {
		t.Errorf("75auto start decode: %+v %v", sv, err)
	}

	// stop and end_session: value null.
	for _, act := range []string{ActStop, ActEnd} {
		b, _ = Marshal(key, act, nil, now, "3333333333333333")
		m = receive75(t, key, b, now)
		if m.Action != act || string(m.Value) != "null" {
			t.Errorf("%s: %s", act, b)
		}
	}

	// The signature of a tampered value or ts does not verify.
	b, _ = Marshal(key, ActMyCal, MyCallValue{Call: "DL9ET/P", Port: "port6"}, now, "4444444444444444")
	for _, tamper := range [][2]string{{"port6", "port3"}, {"DL9ET/P", "DL9ET"}, {"21:04:02", "21:04:03"}} {
		var mm command75
		_ = json.Unmarshal(bytes.Replace(b, []byte(tamper[0]), []byte(tamper[1]), 1), &mm)
		if signed75(key, mm) {
			t.Errorf("tampered %v still verifies", tamper)
		}
	}
	// ts is whole seconds, so a command is never "too new" by a fraction.
	if m.TS != "2026-12-02T21:04:02Z" {
		t.Errorf("ts %s", m.TS)
	}
}

// Pinned vectors for the new actions, computed over hand-written signed texts (not
// through the encoder of this package), with the shared key 0x00..0x1f.
func TestSignVectorsOfTheNewActions(t *testing.T) {
	key := vectorKey()
	cases := []struct {
		action, value, text string
	}{
		{ActMyCal, `{"call":"DL9ET/P","port":"port6"}`,
			`{"action":"my_call","value":{"call":"DL9ET/P","port":"port6"},"ts":"2026-11-26T14:32:41Z","cmd_id":"0123456789abcdef"}`},
		{ActStart, `{"rule_set":"antcompare.gess","mode":"auto","max_s":6420}`,
			`{"action":"start_session","value":{"rule_set":"antcompare.gess","mode":"auto","max_s":6420},"ts":"2026-11-26T14:32:41Z","cmd_id":"0123456789abcdef"}`},
		{ActStop, "",
			`{"action":"stop","value":null,"ts":"2026-11-26T14:32:41Z","cmd_id":"0123456789abcdef"}`},
	}
	for _, c := range cases {
		h := hmac.New(sha256.New, key)
		h.Write([]byte(c.text))
		want := hex.EncodeToString(h.Sum(nil))
		var v json.RawMessage
		if c.value != "" {
			v = json.RawMessage(c.value)
		}
		if got := Sign(key, c.action, v, "2026-11-26T14:32:41Z", "0123456789abcdef"); got != want {
			t.Errorf("%s: sig %s, want %s", c.action, got, want)
		}
		m := command75{Action: c.action, Value: v, TS: "2026-11-26T14:32:41Z", CmdID: "0123456789abcdef", Sig: want}
		if !signed75(key, m) {
			t.Errorf("%s: 75auto does not verify", c.action)
		}
	}
}
