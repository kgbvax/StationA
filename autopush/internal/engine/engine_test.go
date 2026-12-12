// SPDX-License-Identifier: AGPL-3.0-or-later

package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"autopush/internal/apns"
	"autopush/internal/config"
	"autopush/internal/tokens"
)

var t0 = time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC)

// clock is a settable fake clock.
type clock struct{ t time.Time }

func (c *clock) now() time.Time      { return c.t }
func (c *clock) add(d time.Duration) { c.t = c.t.Add(d) }

type fakePub struct {
	mu   sync.Mutex
	msgs map[string][]byte
}

func (p *fakePub) Publish(topic string, _ byte, _ bool, payload []byte) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.msgs == nil {
		p.msgs = map[string][]byte{}
	}
	p.msgs[topic] = append([]byte(nil), payload...)
	return nil
}

func (p *fakePub) get(topic string) []byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.msgs[topic]
}

type memSaver struct {
	mu    sync.Mutex
	saved []byte
}

func (s *memSaver) Save(v any) error {
	b, err := json.Marshal(v)
	s.mu.Lock()
	s.saved = b
	s.mu.Unlock()
	return err
}

func (s *memSaver) load(t *testing.T) *Persisted {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	var p Persisted
	if err := json.Unmarshal(s.saved, &p); err != nil {
		t.Fatal(err)
	}
	return &p
}

type sent struct {
	token    string
	priority int
	event    string
}

// fakeAPNs records every push and answers with reply (200 when nil).
type fakeAPNs struct {
	mu     sync.Mutex
	pushes []sent
	reply  func(token string) apns.Result
	block  chan struct{} // when set, every send waits for it to close
}

func (f *fakeAPNs) Send(_ context.Context, token string, priority int, payload []byte) apns.Result {
	if f.block != nil {
		<-f.block
	}
	var body struct {
		APS struct {
			Event string `json:"event"`
		} `json:"aps"`
	}
	_ = json.Unmarshal(payload, &body)
	f.mu.Lock()
	f.pushes = append(f.pushes, sent{token, priority, body.APS.Event})
	f.mu.Unlock()
	if f.reply != nil {
		return f.reply(token)
	}
	return apns.Result{Status: 200, Outcome: apns.OK}
}

func (f *fakeAPNs) events() []sent {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sent(nil), f.pushes...)
}

// harness runs the engine with the sender results fed back on the test
// goroutine, as the jobs worker does in production.
type harness struct {
	e    *Engine
	clk  *clock
	pub  *fakePub
	save *memSaver
	apns *fakeAPNs
	done chan func()
}

func newHarness(t *testing.T, loaded *Persisted, f *fakeAPNs) *harness {
	t.Helper()
	cfg := config.Default()
	cfg.MQTT.Site, cfg.MQTT.Station = "muehle", "hf"
	cfg.Location, cfg.Host = "bauwagen", "scmino"
	cfg.APNs.KeyFile = "/etc/autopush/apns.p8"
	h := &harness{clk: &clock{t0}, pub: &fakePub{}, save: &memSaver{}, apns: f, done: make(chan func(), 64)}
	h.e = New(cfg, h.pub, h.save, loaded, slog.New(slog.NewTextHandler(io.Discard, nil)), h.clk.now)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	h.e.RunSender(ctx, f, func(fn func()) { h.done <- fn })
	return h
}

// settle runs the next sender result on the test goroutine.
func (h *harness) settle(t *testing.T) {
	t.Helper()
	select {
	case fn := <-h.done:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("no sender result")
	}
}

func (h *harness) upload(dev, start string, update ...string) {
	h.e.Upload(tokens.Upload{DeviceID: dev, Environment: "sandbox", PushToStartToken: start, UpdateTokens: update})
}

func tok(c byte) string { return strings.Repeat(string(c), 64) }

func state(seq int, sessionState, dx string) []byte {
	return []byte(fmt.Sprintf(`{"seq":%d,"session":{"state":%q,"mode":"auto","source":"live"},
		"station":{"band":"20m","dx_call":%q,"de_call":"DL9ET","qso_stage":"CALL",
		"congestion":[{"periods":"even","next":true,"occupied_pct":41}]},
		"presence_end_ms":0,"pending":null,"latched":false,"stop_reason":""}`, seq, sessionState, dx))
}

var beat = []byte(`{"ts":"2026-12-12T18:00:00Z","state_seq":1,"now_ms":1,"slot_offset_ms":100}`)

// startCard brings the engine to an active card whose start got a 200.
func startCard(t *testing.T, h *harness) {
	t.Helper()
	h.e.AutoOpStatus([]byte("online"))
	h.e.AutoOpState(state(1, "running", "VK9XQ"))
	h.clk.add(time.Second)
	h.e.AutoOpBeat(beat)
	h.settle(t)
}

func TestFreshLiveSessionStartsOnEveryPushToStartToken(t *testing.T) {
	f := &fakeAPNs{}
	h := newHarness(t, nil, f)
	h.upload("phone", tok('a'))
	h.upload("ipad", tok('b'))
	startCard(t, h)
	got := f.events()
	if len(got) != 2 {
		t.Fatalf("pushes = %+v, want two starts", got)
	}
	for _, p := range got {
		if p.event != "start" || p.priority != 10 {
			t.Fatalf("push = %+v", p)
		}
	}
	if !h.save.load(t).Card.StartOK {
		t.Fatal("start with 200 not saved as done")
	}
}

func TestUpdateTokenAfterTheStartGetsTheNextUpdate(t *testing.T) {
	f := &fakeAPNs{}
	h := newHarness(t, nil, f)
	h.upload("phone", tok('a'))
	startCard(t, h)
	h.upload("phone", tok('a'), tok('c'))
	h.clk.add(15 * time.Second)
	h.e.AutoOpState(state(2, "running", "ZL7X"))
	h.settle(t)
	got := f.events()
	last := got[len(got)-1]
	if last.event != "update" || last.token != tok('c') {
		t.Fatalf("pushes = %+v, want an update to the update token", got)
	}
}

func TestRestartWithACardOnRecordSendsNoStart(t *testing.T) {
	f := &fakeAPNs{}
	h := newHarness(t, nil, f)
	h.upload("phone", tok('a'), tok('c'))
	startCard(t, h)
	loaded := h.save.load(t)

	f2 := &fakeAPNs{}
	h2 := newHarness(t, loaded, f2)
	h2.clk.t = t0.Add(time.Minute)
	h2.e.AutoOpState(state(7, "running", "VK9XQ")) // retained after the restart
	h2.clk.add(time.Second)
	h2.e.AutoOpBeat(beat)
	h2.settle(t)
	for _, p := range f2.events() {
		if p.event == "start" {
			t.Fatalf("restart sent a start: %+v", f2.events())
		}
	}
	if len(f2.events()) == 0 {
		t.Fatal("restart sent nothing; want an update")
	}
}

func TestBlockedSenderDoesNotStallTheBus(t *testing.T) {
	f := &fakeAPNs{block: make(chan struct{})}
	defer close(f.block)
	h := newHarness(t, nil, f)
	h.upload("phone", tok('a'), tok('c'))
	h.e.AutoOpState(state(1, "running", "VK9XQ"))
	h.clk.add(time.Second)

	done := make(chan struct{})
	go func() {
		h.e.AutoOpBeat(beat)                         // queues the start
		h.e.AutoOpState(state(2, "running", "ZL7X")) // must not wait for the sender
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("message processing waited for the sender")
	}
}

func TestSlotStateShowsTheLastAPNsError(t *testing.T) {
	f := &fakeAPNs{reply: func(string) apns.Result {
		return apns.Result{Status: 400, Reason: "BadPriority", Outcome: apns.Drop}
	}}
	h := newHarness(t, nil, f)
	h.upload("phone", tok('a'))
	startCard(t, h)
	var st slotState
	if err := json.Unmarshal(h.pub.get("muehle/hf/autopush/state"), &st); err != nil {
		t.Fatal(err)
	}
	if st.LastError != "BadPriority" || st.LastErrorMs != h.clk.t.UnixMilli() || st.Devices != 1 || st.StartTokens != 1 {
		t.Fatalf("slot state = %+v", st)
	}
	if st.LastStartMs == 0 {
		t.Fatal("last start time missing")
	}
}

func TestGoneTokenIsDropped(t *testing.T) {
	f := &fakeAPNs{reply: func(string) apns.Result { return apns.Result{Status: 410, Outcome: apns.TokenGone} }}
	h := newHarness(t, nil, f)
	h.upload("phone", tok('a'))
	startCard(t, h)
	if _, s, _ := h.e.tokens.Counts(); s != 0 {
		t.Fatalf("start tokens = %d after 410", s)
	}
}

func TestStartWithoutTokenIsRetriedAfterUpload(t *testing.T) {
	f := &fakeAPNs{}
	h := newHarness(t, nil, f)
	h.e.AutoOpState(state(1, "running", "VK9XQ"))
	h.clk.add(time.Second)
	h.e.AutoOpBeat(beat) // no token yet
	if len(f.events()) != 0 {
		t.Fatal("pushed without a token")
	}
	h.upload("phone", tok('a'))
	for i := 0; i < 40; i++ {
		h.clk.add(time.Second)
		h.e.AutoOpBeat(beat)
		h.e.Tick()
	}
	h.settle(t)
	got := f.events()
	if len(got) != 1 || got[0].event != "start" {
		t.Fatalf("pushes = %+v, want one start after the upload", got)
	}
}

func TestUpdateBeforeTheUpdateTokenReachesTheCardAfterTheUpload(t *testing.T) {
	f := &fakeAPNs{}
	h := newHarness(t, nil, f)
	h.upload("phone", tok('a'))
	startCard(t, h)
	h.clk.add(15 * time.Second)
	h.e.AutoOpState(state(2, "running", "ZL7X")) // no update token yet: reaches no card
	h.upload("phone", tok('a'), tok('c'))
	h.clk.add(time.Second)
	h.e.AutoOpBeat(beat) // nothing changed since, but the card missed ZL7X
	h.settle(t)
	got := f.events()
	if last := got[len(got)-1]; last.event != "update" || last.token != tok('c') {
		t.Fatalf("pushes = %+v, want an update to the new token", got)
	}
}

func TestEndThatAPNsDidNotTakeIsSentAgain(t *testing.T) {
	var fail sync.Mutex
	failing := false
	f := &fakeAPNs{reply: func(string) apns.Result {
		fail.Lock()
		defer fail.Unlock()
		if failing {
			return apns.Result{Status: 503, Outcome: apns.Backoff}
		}
		return apns.Result{Status: 200, Outcome: apns.OK}
	}}
	h := newHarness(t, nil, f)
	h.upload("phone", tok('a'), tok('c'))
	startCard(t, h)
	fail.Lock()
	failing = true
	fail.Unlock()
	h.clk.add(15 * time.Second)
	h.e.AutoOpState(state(2, "ended", "")) // the end gets a 503
	h.settle(t)
	if _, _, u := h.e.tokens.Counts(); u != 0 {
		t.Fatalf("update tokens = %d after the end", u)
	}
	fail.Lock()
	failing = false
	fail.Unlock()
	h.clk.add(endRetryWait)
	h.e.Tick()
	h.settle(t)
	got := f.events()
	ends := 0
	for _, p := range got {
		if p.event == "end" && p.token == tok('c') {
			ends++
		}
	}
	if ends != 2 || h.e.endRetry != nil {
		t.Fatalf("pushes = %+v, want the end twice to the update token", got)
	}
}

func TestSlotStateCarriesATimeStamp(t *testing.T) {
	h := newHarness(t, nil, &fakeAPNs{})
	h.e.Republish()
	var st slotState
	if err := json.Unmarshal(h.pub.get("muehle/hf/autopush/state"), &st); err != nil {
		t.Fatal(err)
	}
	if st.TS != t0.Format(time.RFC3339) {
		t.Fatalf("ts = %q", st.TS)
	}
}
