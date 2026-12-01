package abtest

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"antcompare/internal/autoop"
	"antcompare/internal/clock"
	"antcompare/internal/export"
	"antcompare/internal/session"
)

// base is a slot start (divisible by 15) whose slot index is divisible by 6 and 8.
const base = int64(1_796_000_400)

var testKey = bytes.Repeat([]byte{0x42}, autoop.KeyBytes)

type fakeFetch struct {
	pingErr error
	n       []int // counts to return per call
	calls   int
}

func (f *fakeFetch) Ping(context.Context) error { return f.pingErr }
func (f *fakeFetch) Fetch(context.Context, []string, bool, time.Time, time.Time) ([]export.HorstSpot, error) {
	i := min(f.calls, len(f.n)-1)
	f.calls++
	return make([]export.HorstSpot, f.n[i]), nil
}

type harness struct {
	t      *testing.T
	clk    *clock.Fake
	fake   *autoop.Fake
	cl     *autoop.Client
	path   string
	w      *session.Writer
	cfg    Config
	deps   Deps
	cancel context.CancelFunc
	ctx    context.Context
	out    bytes.Buffer
}

func newHarness(t *testing.T, fo autoop.FakeOptions, mut func(*Config)) *harness {
	t.Helper()
	clk := clock.NewFake(time.Unix(base+3, 0))
	fo.Key = testKey
	fake := autoop.NewFake(fo, clk.Now())
	clk.OnAdvance(fake.Tick)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cl := autoop.New(fake, testKey, fake.Prefix()+"/auto-op", clk, log)
	if err := cl.Subscribe(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "s.jsonl")
	w, err := session.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.Close() })
	cfg := Config{
		Prefix: fake.Prefix(), Band: "40m",
		A: session.Antenna{Port: "port3", Label: "Vertical"}, B: session.Antenna{Port: "port6", Label: "Fan dipole"},
		CallA: "DL9ET/A", CallB: "DL9ET/B", Primary: "DL9ET", Block: 6, Duration: 20 * time.Minute, Warmup: time.Minute, Mode: "auto",
	}
	if mut != nil {
		mut(&cfg)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	h := &harness{t: t, clk: clk, fake: fake, cl: cl, path: path, w: w, cfg: cfg, ctx: ctx, cancel: cancel}
	h.deps = Deps{Clock: clk, Auto: cl, Bus: fake, Fetch: &fakeFetch{n: []int{0}}, Writer: w, Log: log, Out: &h.out}
	return h
}

func (h *harness) run() (*Outcome, error) {
	h.t.Helper()
	return Test(h.ctx, h.deps, h.cfg)
}

func (h *harness) events() []session.Event {
	h.t.Helper()
	b, err := readFile(h.path)
	if err != nil {
		h.t.Fatal(err)
	}
	evs, err := session.ReadBytes(b)
	if err != nil {
		h.t.Fatal(err)
	}
	return evs
}

func (h *harness) sent() []autoop.Sent { return h.cl.Sent() }

func actions(sent []autoop.Sent) []string {
	var out []string
	for _, s := range sent {
		a := s.Action
		if s.Action == autoop.ActMyCal {
			a += " " + string(s.Value)
		}
		out = append(out, a)
	}
	return out
}

// assertSafe checks the invariants of every path after an accepted start: the
// published commands end with my_call(primary) then end_session (stop only as the
// last resort), and touch, arm_cq and mode are never published or received.
func (h *harness) assertSafe(started bool, primary string) {
	h.t.Helper()
	for _, c := range h.fake.Commands() {
		switch c.Action {
		case "start_session", "end_session", "my_call", "stop":
		default:
			h.t.Errorf("the fake received %q", c.Action)
		}
	}
	for _, s := range h.sent() {
		switch s.Action {
		case "touch", "arm_cq", "mode", "approve", "reject", "target", "band":
			h.t.Errorf("published %q", s.Action)
		}
	}
	if !started {
		return
	}
	acts := actions(h.sent())
	wantCall := `my_call {"call":"` + primary + `"}`
	last := -1
	for i, a := range acts {
		if a == wantCall {
			last = i
		}
	}
	if last < 0 {
		h.t.Fatalf("no my_call(primary) in %v", acts)
	}
	tail := acts[last+1:]
	if len(tail) == 0 || tail[0] != "end_session" {
		h.t.Fatalf("after my_call(primary) want end_session first, got %v (all %v)", tail, acts)
	}
	for _, a := range tail {
		if a != "end_session" && a != "stop" {
			h.t.Errorf("unexpected command after the call reset: %v", tail)
		}
	}
}

func readFile(p string) ([]byte, error) { return osReadFile(p) }

func kinds(evs []session.Event, kind string) []session.Event {
	var out []session.Event
	for _, e := range evs {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

func containsNote(evs []session.Event, sub string) bool {
	for _, e := range evs {
		if e.Kind == session.KindNote && strings.Contains(e.Note, sub) {
			return true
		}
	}
	return false
}

// settleFake lets the simulated antenna switch finish after the run ended.
func (h *harness) settleFake() { _ = h.clk.Sleep(context.Background(), 3*time.Second) }

// block0Start is the time of the note that marks the start of block 0.
func (h *harness) block0Start() time.Time {
	for _, e := range h.events() {
		if e.Kind == session.KindNote && strings.Contains(e.Note, "block 0 starts") {
			return e.T
		}
	}
	return time.Time{}
}

// assertSwitchTimes checks that every antenna choice of the block loop (after the
// start of block 0, without the restore at the end) went out at second 13.5 of an
// even slot, after the requested call was active.
func (h *harness) assertSwitchTimes() {
	h.t.Helper()
	evs := h.events()
	block0 := h.block0Start()
	if block0.IsZero() {
		h.t.Fatal("no block 0")
	}
	var cmds []session.Event
	active := ""
	activeAt := map[int]string{}
	for _, e := range evs {
		switch e.Kind {
		case session.KindCall:
			if e.Call.State == session.CallActive {
				active = e.Call.Call
			}
		case session.KindCmd:
			if e.T.After(block0) {
				cmds = append(cmds, e)
				activeAt[len(cmds)-1] = active
			}
		}
	}
	if len(cmds) < 2 {
		h.t.Fatalf("only %d choices in the loop", len(cmds))
	}
	cmds = cmds[:len(cmds)-1] // the restore
	for i, e := range cmds {
		off := e.T.Sub(time.Unix(e.T.Unix()-e.T.Unix()%15, 0))
		idx := e.T.Unix() / 15
		if idx%2 != 0 || off != 13500*time.Millisecond {
			h.t.Errorf("choice %s at slot %d +%v, want an even slot +13.5s", e.Port, idx, off)
		}
		if activeAt[i] == "" {
			h.t.Errorf("choice %s before any active call", e.Port)
		}
	}
}
