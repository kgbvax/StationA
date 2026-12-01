package autoop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"antcompare/internal/clock"
)

// The shared test vectors (75auto internal/remote/command_test.go and hf_console
// test/store/auto_op_test.dart). The key is the bytes 0x00 to 0x1f.
func vectorKey() []byte {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}
	return key
}

func TestSignMatchesTheSharedTestVectors(t *testing.T) {
	cases := []struct {
		action, value, ts, id, want string
	}{
		{"stop", "", "2026-11-26T14:32:41Z", "0123456789abcdef", "82dc9832b2e636f3f3dbf08d09aa98bd20b7972c1bf2d6cd00cfa75fb3021f6f"},
		{"target", `{"call":"VK9XQ","choice":"follow"}`, "2026-11-26T14:32:41Z", "c1f0e7a2c1f0e7a2", "e0753b12b701eecfff948a772992e4f0b51e887bc0ffef0355f4e5e9010acfe8"},
	}
	for _, c := range cases {
		var v json.RawMessage
		if c.value != "" {
			v = json.RawMessage(c.value)
		}
		if got := Sign(vectorKey(), c.action, v, c.ts, c.id); got != c.want {
			t.Errorf("%s: sig %s, want %s", c.action, got, c.want)
		}
	}
}

func TestSignedTextBytes(t *testing.T) {
	got := string(SignedText("target", json.RawMessage(`{ "call": "VK9XQ", "choice": "follow" }`), "2026-11-26T14:32:41Z", "c1f0e7a2"))
	want := `{"action":"target","value":{"call":"VK9XQ","choice":"follow"},"ts":"2026-11-26T14:32:41Z","cmd_id":"c1f0e7a2"}`
	if got != want {
		t.Errorf("signed text\n got %s\nwant %s", got, want)
	}
	if got := string(SignedText("stop", nil, "t", "i")); got != `{"action":"stop","value":null,"ts":"t","cmd_id":"i"}` {
		t.Errorf("null value: %s", got)
	}
	// Strings are not HTML-escaped (the page does not escape them either).
	if got := string(SignedText("a<b>&", nil, "t", "i")); !strings.Contains(got, `"a<b>&"`) {
		t.Errorf("escaped: %s", got)
	}
}

func TestMarshalOrderAndSignature(t *testing.T) {
	now := time.Date(2026, 11, 26, 14, 32, 41, 678e6, time.UTC)
	b, err := Marshal(vectorKey(), ActMyCal, MyCallValue{Call: "DL9ET/P", Port: "port6"}, now, "0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if !strings.HasPrefix(s, `{"action":"my_call","value":{"call":"DL9ET/P","port":"port6"},"ts":"2026-11-26T14:32:41Z","cmd_id":"0123456789abcdef","sig":"`) {
		t.Fatalf("message %s", s)
	}
	var m struct {
		Value json.RawMessage `json:"value"`
		Sig   string          `json:"sig"`
	}
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if want := Sign(vectorKey(), ActMyCal, m.Value, "2026-11-26T14:32:41Z", "0123456789abcdef"); m.Sig != want {
		t.Errorf("sig %s, want %s", m.Sig, want)
	}
	// stop has value null and matches its vector.
	b, _ = Marshal(vectorKey(), ActStop, nil, now, "0123456789abcdef")
	if !strings.Contains(string(b), `"value":null`) || !strings.HasSuffix(string(b), `"sig":"82dc9832b2e636f3f3dbf08d09aa98bd20b7972c1bf2d6cd00cfa75fb3021f6f"}`) {
		t.Errorf("stop %s", b)
	}
	// Start value order: rule_set, mode, max_s; no max_s when zero.
	b, _ = Marshal(vectorKey(), ActStart, StartValue{RuleSet: "antcompare.gess", Mode: "auto", MaxS: 6000}, now, "x")
	if !strings.Contains(string(b), `"value":{"rule_set":"antcompare.gess","mode":"auto","max_s":6000}`) {
		t.Errorf("start %s", b)
	}
	b, _ = Marshal(vectorKey(), ActStart, StartValue{RuleSet: "a", Mode: "observe"}, now, "x")
	if strings.Contains(string(b), "max_s") {
		t.Errorf("zero max_s sent: %s", b)
	}
}

func TestNewCmdID(t *testing.T) {
	a, b := NewCmdID(), NewCmdID()
	if len(a) != 16 || a == b || strings.Trim(a, "0123456789abcdef") != "" {
		t.Errorf("ids %q %q", a, b)
	}
	if got := FormatTS(time.Date(2026, 1, 2, 3, 4, 5, 999e6, time.FixedZone("x", 3600))); got != "2026-01-02T02:04:05Z" {
		t.Errorf("ts %s", got)
	}
}

func TestLoadKey(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "k")
	hex64 := strings.Repeat("ab", 32)
	os.WriteFile(good, []byte(hex64+"\n"), 0o600)
	k, err := LoadKey(good)
	if err != nil || len(k) != 32 || k[0] != 0xab {
		t.Fatalf("%v %x", err, k)
	}
	for name, content := range map[string]string{"short": "abcd\n", "nothex": strings.Repeat("zz", 32), "empty": ""} {
		p := filepath.Join(dir, name)
		os.WriteFile(p, []byte(content), 0o600)
		_, err := LoadKey(p)
		if err == nil {
			t.Errorf("%s accepted", name)
		} else if strings.Contains(err.Error(), "abcd") || strings.Contains(err.Error(), "zz") {
			t.Errorf("%s: the error shows the content: %v", name, err)
		}
	}
	if _, err := LoadKey(filepath.Join(dir, "missing")); err == nil {
		t.Error("missing key accepted")
	}
}

func newClient(t *testing.T, fo FakeOptions) (*Client, *Fake, *clock.Fake) {
	t.Helper()
	clk := clock.NewFake(time.Unix(1_796_000_403, 0))
	fo.Key = bytes.Repeat([]byte{7}, 32)
	f := NewFake(fo, clk.Now())
	clk.OnAdvance(f.Tick)
	c := New(f, fo.Key, f.Prefix()+"/auto-op", clk, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := c.Subscribe(); err != nil {
		t.Fatal(err)
	}
	return c, f, clk
}

// touch, arm_cq, mode and everything else is refused in code, before anything is published.
func TestAllowlistRefusesBeforePublishing(t *testing.T) {
	c, f, _ := newClient(t, FakeOptions{})
	for _, a := range []string{"touch", "arm_cq", "mode", "approve", "reject", "target", "band", "", "STOP", "my_call "} {
		_, err := c.Send(context.Background(), a, nil)
		var na *NotAllowedError
		if !errors.As(err, &na) {
			t.Errorf("%q: error %v", a, err)
		}
	}
	if len(c.Sent()) != 0 || len(f.Commands()) != 0 || f.View().BadSig != 0 {
		t.Errorf("published %v", c.Sent())
	}
	for _, a := range []string{ActStart, ActEnd, ActMyCal, ActStop} {
		if !allowed[a] {
			t.Errorf("%s not allowed", a)
		}
	}
	if len(allowed) != 4 {
		t.Errorf("allowlist has %d actions", len(allowed))
	}
}

func TestSendNeedsAKey(t *testing.T) {
	clk := clock.NewFake(time.Unix(1_796_000_403, 0))
	f := NewFake(FakeOptions{}, clk.Now())
	c := New(f, nil, f.Prefix()+"/auto-op", clk, nil)
	if _, err := c.Send(context.Background(), ActStop, nil); !errors.Is(err, ErrNoKey) {
		t.Errorf("error %v", err)
	}
}

func TestSendWaitsForItsAnswer(t *testing.T) {
	c, f, _ := newClient(t, FakeOptions{})
	ctx := context.Background()
	if _, err := c.Send(ctx, ActMyCal, MyCallValue{Call: "DL9ET"}); !IsRefused(err, ReasonNoSession) {
		t.Fatalf("my_call without a session: %v", err)
	}
	if _, err := c.Send(ctx, ActStart, StartValue{RuleSet: "antcompare.gess", Mode: "auto", MaxS: 600}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Send(ctx, ActStart, StartValue{RuleSet: "antcompare.gess", Mode: "auto"}); !IsRefused(err, ReasonBusy) {
		t.Errorf("second start: %v", err)
	}
	if _, err := c.Send(ctx, ActMyCal, MyCallValue{Call: "OTHER"}); !IsRefused(err, ReasonNotAllowed) {
		t.Errorf("foreign call: %v", err)
	}
	if _, err := c.Send(ctx, ActMyCal, MyCallValue{Call: "DL9ET/P", Port: "port6"}); err != nil {
		t.Errorf("my_call: %v", err)
	}
	if got := c.Snapshot().State.Station.CallChange; got == nil || got.Call != "DL9ET/P" || got.State != CallPending {
		t.Errorf("call change %+v", got)
	}
	if len(f.Commands()) != 5 || f.View().BadSig != 0 {
		t.Errorf("fake got %d commands, %d bad signatures", len(f.Commands()), f.View().BadSig)
	}
}

func TestNoAnswerTimesOut(t *testing.T) {
	c, _, clk := newClient(t, FakeOptions{NoAnswer: map[string]bool{ActStop: true}})
	t0 := clk.Now()
	_, err := c.Send(context.Background(), ActStop, nil)
	if !errors.Is(err, ErrNoAnswer) {
		t.Fatalf("error %v", err)
	}
	if d := clk.Now().Sub(t0); d < AnswerTimeout || d > AnswerTimeout+time.Second {
		t.Errorf("waited %s", d)
	}
}

// The fake checks the signature, the window and the repeat like 75auto.
func TestFakeChecksSignatureWindowAndRepeat(t *testing.T) {
	_, f, clk := newClient(t, FakeOptions{})
	key := bytes.Repeat([]byte{7}, 32)
	ctx := context.Background()
	pub := func(b []byte) { _ = f.Publish(ctx, f.Prefix()+"/auto-op/cmd", b) }

	bad, _ := Marshal(bytes.Repeat([]byte{8}, 32), ActStop, nil, clk.Now(), "badbadbadbadbad1")
	pub(bad)
	if f.View().BadSig != 1 || len(f.Commands()) != 0 {
		t.Errorf("bad signature: %+v", f.View())
	}
	old, _ := Marshal(key, ActEnd, nil, clk.Now().Add(-30*time.Second), "oldoldoldoldold1")
	pub(old)
	if len(f.Commands()) != 0 {
		t.Error("a command 30 s old ran")
	}
	ok, _ := Marshal(key, ActStop, nil, clk.Now(), "okokokokokokokok")
	pub(ok)
	pub(ok)
	if len(f.Commands()) != 1 {
		t.Errorf("repeat ran twice: %d", len(f.Commands()))
	}
}

func TestDownFor(t *testing.T) {
	now := time.Unix(1000, 0)
	s := Snap{LiveAt: now.Add(-5 * time.Second)}
	if d := s.DownFor(now); d != 0 {
		t.Errorf("alive: %s", d)
	}
	s.LiveAt = now.Add(-40 * time.Second)
	if d := s.DownFor(now); d != 40*time.Second {
		t.Errorf("silent: %s", d)
	}
	s = Snap{LiveAt: now, Status: "offline", StatusAt: now.Add(-50 * time.Second)}
	if d := s.DownFor(now); d != 50*time.Second {
		t.Errorf("offline: %s", d)
	}
}
