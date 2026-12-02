package autoop

import (
	"bytes"
	"context"
	"crypto/hmac"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

// Fake is an in-memory station bus with a simulated 75auto and station behind it,
// for tests. It implements Transport (and the run.Bus of the same shape). It checks
// the signature, the ts window and the repeated cmd_id of every command like 75auto
// does, and plays scripted scenarios. A test calls Tick from a clock hook
// (clock.Fake.OnAdvance) so the simulated station moves with the virtual time.
//
// Simplifications: WSJT-X transmits a CQ in every slot of one parity when the gate
// allows it; a call change runs at the end of each slot's decode batch (+14 s).
type Fake struct {
	o FakeOptions

	mu   sync.Mutex
	now  time.Time
	subs map[string][]func(string, []byte, bool)
	ret  map[string][]byte
	out  []fakeMsg

	connected bool
	seenIDs   map[string]bool
	cmds      []FakeCmd
	badSig    int

	// 75auto
	sess         string // not-started, running, ended
	mode         string
	ruleSet      string
	startedAt    time.Time
	capAnnounced bool
	endsAt       time.Time
	presenceEnd  time.Time
	latched      bool
	txEnabled    bool
	transmitting bool
	deCall       string
	cc           *CallChange
	ccStage      string // "", halting, setting, echo
	ccNext       time.Time
	deferLeft    int
	failLeft     int
	txLines      []TxLine
	logLines     []LogLine
	logID        int64
	lastCmd      *CmdResult
	seq          int64
	dirty        bool
	lastState    time.Time
	lastBeat     time.Time
	silent       bool
	halts        int
	nextHalt     time.Time
	effectAt     map[int64]time.Time // log id -> when it turns took-effect

	// station
	selected   string // ant-switch/state.selected
	choice     string // antenna-select band_choice.selected
	switchTo   string
	switchAt   time.Time
	radioTX    string
	txStartSlt time.Time
}

// FakeOptions scripts a Fake.
type FakeOptions struct {
	Prefix     string   // station topic prefix (default muehle/hf)
	AutoPrefix string   // default Prefix + "/auto-op"
	Key        []byte   // signing key (default 32 x 0x42)
	Band       string   // default 40m
	Ports      []string // antenna-select options (default port3, port6)
	Initial    string   // initial band choice (default Ports[0])
	Primary    string   // the configured call (default DL9ET)
	Allowed    []string // calls my_call accepts (default Primary, Primary/A, /B and /P)
	RuleSets   []string // default antcompare.gess, everyday.gess
	PresenceS  int      // presence time from a start in auto mode (default 4 h)
	// PresenceCutAfter cuts the presence to 90 s from now, this long after the start.
	PresenceCutAfter time.Duration
	NoSetCall        bool // WSJT-X lacks set-my-call
	// SetCallAfter: set-my-call is announced only this long after the start (WSJT-X
	// sends its extensions with the 15 s heartbeat).
	SetCallAfter time.Duration
	Odd          bool   // WSJT-X transmits in the odd slots
	SessionOpen  bool   // a session is open from the start (an operator's)
	StartRefuse  string // refuse start_session with this reason
	NoAnswer     map[string]bool
	LoseAnswer   map[string]bool // run the command but never publish its last_cmd
	DeferN       int             // every call change is deferred for this many batches
	DeferAlways  bool            // never executes
	FailEcho     int             // the next n call changes get no echo (failed)
	SkewMs       int64
	// StaleEndedOnStart publishes the accepted start_session result with the
	// session still "ended", as the live 75auto did once: the running state
	// follows with the next /state.
	StaleEndedOnStart bool
	// IdleNowMs is the now_ms of /beat while no session runs, as 75auto keeps
	// the time of its last view update there (0 = the true time).
	IdleNowMs    int64
	LatchAfter   time.Duration // latch this long after the session start
	OfflineAfter time.Duration // go silent this long after the session start
	AntennaHalts int           // log this many antenna halts, one per minute from the session start
	// HaltTookEffect turns each antenna halt line into took-effect 500 ms later, with
	// a new time_ms and the same id (as 75auto does).
	HaltTookEffect bool
	SwitchStuck    bool          // the antenna switch never follows a choice
	SwitchDelay    time.Duration // default 1 s
	NoBeat         bool          // never publish /beat
	NoMeta         bool
}

type fakeMsg struct {
	topic    string
	payload  []byte
	retained bool
}

// FakeCmd is one command the fake accepted as valid.
type FakeCmd struct {
	Action string
	Value  string // compact JSON, "null" for none
	ID     string
	At     time.Time
}

// NewFake makes a fake bus. Nothing is published until the first Tick or Subscribe.
func NewFake(o FakeOptions, start time.Time) *Fake {
	if o.Prefix == "" {
		o.Prefix = "muehle/hf"
	}
	if o.AutoPrefix == "" {
		o.AutoPrefix = o.Prefix + "/auto-op"
	}
	if len(o.Key) == 0 {
		o.Key = bytes.Repeat([]byte{0x42}, KeyBytes)
	}
	if o.Band == "" {
		o.Band = "40m"
	}
	if len(o.Ports) == 0 {
		o.Ports = []string{"port3", "port6"}
	}
	if o.Initial == "" {
		o.Initial = o.Ports[0]
	}
	if o.Primary == "" {
		o.Primary = "DL9ET"
	}
	if len(o.Allowed) == 0 {
		o.Allowed = []string{o.Primary, o.Primary + "/A", o.Primary + "/B", o.Primary + "/P"}
	}
	if len(o.RuleSets) == 0 {
		o.RuleSets = []string{"antcompare.gess", "everyday.gess"}
	}
	if o.PresenceS == 0 {
		o.PresenceS = 4 * 3600
	}
	if o.SwitchDelay == 0 {
		o.SwitchDelay = time.Second
	}
	f := &Fake{o: o, now: start, subs: map[string][]func(string, []byte, bool){}, ret: map[string][]byte{},
		connected: true, seenIDs: map[string]bool{}, sess: SessionNotStarted, radioTX: "rx",
		selected: o.Initial, choice: o.Initial, failLeft: o.FailEcho}
	if o.SessionOpen {
		f.sess, f.mode, f.ruleSet, f.startedAt = SessionRunning, "confirm", "everyday.gess", start
		f.deCall = o.Primary
	}
	f.mu.Lock()
	f.publishStation(true)
	f.publishState(true)
	f.publishStatus("online")
	if !o.NoMeta {
		f.publishMeta()
	}
	msgs := f.take()
	f.mu.Unlock()
	f.deliver(msgs)
	return f
}

// Prefix is the station topic prefix.
func (f *Fake) Prefix() string { return f.o.Prefix }

// Commands returns the valid commands received so far.
func (f *Fake) Commands() []FakeCmd {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]FakeCmd(nil), f.cmds...)
}

// FakeView is the simulated state for assertions.
type FakeView struct {
	Session   string
	Latched   bool
	DeCall    string
	Selected  string
	Choice    string
	TxEnabled bool
	BadSig    int
	TxLines   []TxLine
	CCStage   string // "", halting, setting, echo
}

// View copies the simulated state.
func (f *Fake) View() FakeView {
	f.mu.Lock()
	defer f.mu.Unlock()
	return FakeView{Session: f.sess, Latched: f.latched, DeCall: f.deCall, Selected: f.selected,
		Choice: f.choice, TxEnabled: f.txEnabled, BadSig: f.badSig, TxLines: append([]TxLine(nil), f.txLines...), CCStage: f.ccStage}
}

// SetConnected simulates the broker link going down or up.
func (f *Fake) SetConnected(v bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.connected = v
}

// Connected implements Transport.
func (f *Fake) Connected() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.connected
}

// Subscribe implements Transport: the retained message comes first.
func (f *Fake) Subscribe(topic string, h func(string, []byte, bool)) error {
	f.mu.Lock()
	f.subs[topic] = append(f.subs[topic], h)
	p, ok := f.ret[topic]
	f.mu.Unlock()
	if ok {
		h(topic, append([]byte(nil), p...), true)
	}
	return nil
}

// Publish implements Transport.
func (f *Fake) Publish(ctx context.Context, topic string, payload []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	if !f.connected {
		f.mu.Unlock()
		return errors.New("fake bus: not connected")
	}
	switch topic {
	case f.o.AutoPrefix + "/cmd":
		f.handleCmd(payload)
	case f.o.Prefix + "/antenna-select/cmd":
		f.handleChoose(payload)
	}
	msgs := f.take()
	f.mu.Unlock()
	f.deliver(msgs)
	return nil
}

func (f *Fake) take() []fakeMsg {
	m := f.out
	f.out = nil
	return m
}

func (f *Fake) deliver(msgs []fakeMsg) {
	for _, m := range msgs {
		f.mu.Lock()
		hs := append([]func(string, []byte, bool){}, f.subs[m.topic]...)
		f.mu.Unlock()
		for _, h := range hs {
			h(m.topic, append([]byte(nil), m.payload...), false)
		}
	}
}

func (f *Fake) put(topic string, v any, retain bool) {
	var b []byte
	switch x := v.(type) {
	case string:
		b = []byte(x)
	default:
		b, _ = json.Marshal(v)
	}
	if retain {
		f.ret[topic] = b
	}
	f.out = append(f.out, fakeMsg{topic: topic, payload: b})
}

func (f *Fake) publishStatus(s string) { f.put(f.o.AutoPrefix+"/status", s, true) }

func (f *Fake) publishMeta() {
	m := map[string]any{"schema": "1.0", "role": "auto-op", "link": "none", "host": "bwpc",
		"capabilities": map[string]any{"schema_name": "auto-op/v1", "commands": "operate", "signed": true}}
	f.put(f.o.AutoPrefix+"/meta", m, true)
}

func (f *Fake) publishStation(force bool) {
	f.put(f.o.Prefix+"/radio/state", map[string]any{"freq_hz": 7074000, "band": f.o.Band, "tx": f.radioTX,
		"device_online": true, "rf_power_w": 50}, true)
	f.put(f.o.Prefix+"/ant-switch/state", map[string]any{"selected": f.selected}, true)
	f.put(f.o.Prefix+"/antenna-select/state", map[string]any{"source": "auto",
		"band_choice": map[string]any{"band": f.o.Band, "options": f.o.Ports, "selected": f.choice}}, true)
}

func (f *Fake) canSetCall() bool {
	return f.sess == SessionRunning && !f.o.NoSetCall && !f.now.Before(f.startedAt.Add(f.o.SetCallAfter))
}

func (f *Fake) nowMs() int64 { return f.now.UnixMilli() + f.o.SkewMs }

func (f *Fake) stateDoc() State {
	s := State{TS: f.now.UTC().Format(time.RFC3339), Seq: f.seq, NowMs: f.nowMs()}
	s.Session = Session{State: f.sess, RuleSet: f.ruleSet, Mode: f.mode}
	if !f.endsAt.IsZero() {
		s.Session.EndsAtMs = f.endsAt.UnixMilli()
	}
	s.Start.RuleSets = f.o.RuleSets
	s.Station = Station{Band: f.o.Band, TxEnabled: f.txEnabled, Transmitting: f.transmitting, DeCall: f.deCall,
		CanSetCall: f.canSetCall()}
	if f.cc != nil {
		c := *f.cc
		s.Station.CallChange = &c
	}
	if !f.presenceEnd.IsZero() {
		s.PresenceEndMs = f.presenceEnd.UnixMilli() + f.o.SkewMs
	}
	s.Latched = f.latched
	n := len(f.txLines)
	s.TxLines = append([]TxLine{}, f.txLines[max(0, n-6):]...)
	for i := len(f.logLines) - 1; i >= 0 && len(s.Log) < 12; i-- {
		s.Log = append(s.Log, f.logLines[i])
	}
	s.Remote = Remote{Commands: "operate", LastCmd: f.lastCmd}
	return s
}

func (f *Fake) publishState(retain bool) {
	if f.silent {
		return
	}
	f.seq++
	f.put(f.o.AutoPrefix+"/state", f.stateDoc(), true)
	f.dirty = false
	f.lastState = f.now
}

// -- commands ---------------------------------------------------------------

type fakeWire struct {
	Action string          `json:"action"`
	Value  json.RawMessage `json:"value"`
	TS     string          `json:"ts"`
	CmdID  string          `json:"cmd_id"`
	Sig    string          `json:"sig"`
}

func (f *Fake) answer(w fakeWire, ok bool, reason string) {
	r := &CmdResult{CmdID: w.CmdID, Action: w.Action, Result: ResultAccepted, AtMs: f.nowMs()}
	if !ok {
		r.Result, r.Reason = ResultRefused, reason
	}
	if !f.o.LoseAnswer[w.Action] {
		f.lastCmd = r
	}
	f.publishState(true)
}

func (f *Fake) handleCmd(payload []byte) {
	if f.silent {
		return
	}
	var w fakeWire
	if err := json.Unmarshal(payload, &w); err != nil {
		f.badSig++
		return
	}
	got, err := hex.DecodeString(strings.ToLower(w.Sig))
	want := Sign(f.o.Key, w.Action, w.Value, w.TS, w.CmdID)
	wb, _ := hex.DecodeString(want)
	if err != nil || !hmac.Equal(got, wb) {
		f.badSig++
		return
	}
	ts, err := time.Parse(time.RFC3339Nano, w.TS)
	if err != nil {
		f.answer(w, false, "too old")
		return
	}
	limit := 15 * time.Second
	if w.Action == ActStop {
		limit = 60 * time.Second
	}
	switch {
	case f.now.Sub(ts) > limit:
		f.answer(w, false, "too old")
		return
	case ts.Sub(f.now) > 5*time.Second:
		f.answer(w, false, "too new")
		return
	}
	if f.seenIDs[w.CmdID] {
		return
	}
	f.seenIDs[w.CmdID] = true
	var cv bytes.Buffer
	if len(w.Value) == 0 || json.Compact(&cv, w.Value) != nil {
		cv.Reset()
		cv.WriteString("null")
	}
	f.cmds = append(f.cmds, FakeCmd{Action: w.Action, Value: cv.String(), ID: w.CmdID, At: f.now})
	if f.o.NoAnswer[w.Action] {
		return
	}
	switch w.Action {
	case ActStart:
		f.cmdStart(w)
	case ActEnd:
		if f.sess != SessionRunning && f.sess != "connecting" {
			f.answer(w, false, ReasonNoSession)
			return
		}
		f.endSession()
		f.answer(w, true, "")
	case ActStop:
		f.latch()
		f.answer(w, true, "")
	case ActMyCal:
		f.cmdMyCall(w)
	default:
		// touch, arm_cq, mode, ...: antcompare must never send them; the test
		// asserts it from Commands.
		f.answer(w, true, "")
	}
}

// keyOrder reports the keys of a JSON object in message order.
func keyOrder(raw json.RawMessage) []string {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil
	}
	var keys []string
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return nil
		}
		keys = append(keys, t.(string))
		var skip json.RawMessage
		if dec.Decode(&skip) != nil {
			return nil
		}
	}
	return keys
}

func (f *Fake) cmdStart(w fakeWire) {
	var v struct {
		RuleSet string `json:"rule_set"`
		Mode    string `json:"mode"`
		MaxS    *int   `json:"max_s"`
	}
	order := keyOrder(w.Value)
	wantOrder := []string{"rule_set", "mode", "max_s"}
	okOrder := len(order) >= 2 && slices.Equal(order, wantOrder[:len(order)])
	if err := json.Unmarshal(w.Value, &v); err != nil || v.RuleSet == "" || v.Mode == "" || !okOrder ||
		(v.MaxS != nil && *v.MaxS <= 0) {
		f.answer(w, false, ReasonBadValue)
		return
	}
	if f.o.StartRefuse != "" {
		f.answer(w, false, f.o.StartRefuse)
		return
	}
	if f.sess == SessionRunning || f.sess == "connecting" {
		f.answer(w, false, ReasonBusy)
		return
	}
	if !slices.Contains(f.o.RuleSets, v.RuleSet) {
		f.answer(w, false, "unknown rule set")
		return
	}
	f.sess, f.mode, f.ruleSet, f.startedAt = SessionRunning, v.Mode, v.RuleSet, f.now
	f.latched, f.txEnabled, f.transmitting, f.cc, f.ccStage = false, false, false, nil, ""
	f.deCall = f.o.Primary
	f.endsAt, f.presenceEnd = time.Time{}, time.Time{}
	if v.MaxS != nil {
		f.endsAt = f.now.Add(time.Duration(*v.MaxS) * time.Second)
	}
	if v.Mode == "auto" {
		f.presenceEnd = f.now.Add(time.Duration(f.o.PresenceS) * time.Second)
	}
	if f.o.AntennaHalts > 0 {
		f.halts, f.nextHalt = f.o.AntennaHalts, f.now.Add(time.Minute)
	}
	if f.o.StaleEndedOnStart {
		f.sess = SessionEnded
		f.answer(w, true, "")
		f.sess, f.dirty = SessionRunning, true
		return
	}
	f.answer(w, true, "")
}

func (f *Fake) cmdMyCall(w fakeWire) {
	var v struct {
		Call string `json:"call"`
		Port string `json:"port"`
	}
	order := keyOrder(w.Value)
	if err := json.Unmarshal(w.Value, &v); err != nil || v.Call == "" ||
		!(slices.Equal(order, []string{"call"}) || slices.Equal(order, []string{"call", "port"})) {
		f.answer(w, false, ReasonBadValue)
		return
	}
	switch {
	case f.sess != SessionRunning:
		f.answer(w, false, ReasonNoSession)
	case !slices.Contains(f.o.Allowed, v.Call):
		f.answer(w, false, ReasonNotAllowed)
	case !f.canSetCall():
		f.answer(w, false, ReasonNotSupported)
	case f.ccStage != "":
		f.answer(w, false, ReasonBusy)
	default:
		f.cc = &CallChange{Call: v.Call, Port: v.Port, State: CallPending, AtMs: f.nowMs()}
		f.deferLeft = f.o.DeferN
		f.answer(w, true, "")
	}
}

func (f *Fake) handleChoose(payload []byte) {
	var m struct {
		Choose struct {
			Band string `json:"band"`
			Port string `json:"port"`
		} `json:"choose"`
	}
	if json.Unmarshal(payload, &m) != nil || m.Choose.Band != f.o.Band || !slices.Contains(f.o.Ports, m.Choose.Port) {
		return
	}
	f.choice = m.Choose.Port
	f.switchTo, f.switchAt = m.Choose.Port, f.now.Add(f.o.SwitchDelay)
	f.publishStation(false)
}

func (f *Fake) latch() {
	f.latched, f.txEnabled = true, false
	f.deCall = f.o.Primary
	f.cc = nil
	f.ccStage = ""
	f.logLines = append(f.logLines, f.logLine("halt", "stop", resultSent))
	f.publishState(true)
}

// resultSent is the result of a sent halt in the log.
const resultSent = "sent"

func (f *Fake) logLine(action, cause, result string) LogLine {
	f.logID++
	return LogLine{ID: f.logID, TimeMs: f.nowMs(), Action: action, Cause: cause, Result: result}
}

func (f *Fake) endSession() {
	f.txEnabled, f.transmitting = false, false
	f.setTX("rx")
	f.deCall = f.o.Primary
	f.cc, f.ccStage = nil, ""
	f.sess = SessionEnded
	f.presenceEnd = time.Time{}
	f.endsAt = time.Time{}
}

func (f *Fake) setTX(v string) {
	if f.radioTX != v {
		f.radioTX = v
		f.publishStation(false)
	}
}

// -- the simulated station --------------------------------------------------

func slotStart(t time.Time) time.Time {
	u := t.Unix()
	return time.Unix(u-u%15, 0)
}

// Tick moves the simulation to now. Call it from a clock.Fake hook.
func (f *Fake) Tick(now time.Time) {
	f.mu.Lock()
	prev := f.now
	f.now = now
	f.step(prev, now)
	if !f.silent {
		if f.dirty || now.Sub(f.lastState) >= time.Second {
			f.publishState(true)
		}
		if !f.o.NoBeat && now.Sub(f.lastBeat) >= 2*time.Second {
			f.lastBeat = now
			nowMs := f.nowMs()
			if f.o.IdleNowMs != 0 && f.sess != SessionRunning {
				nowMs = f.o.IdleNowMs
			}
			f.put(f.o.AutoPrefix+"/beat", Beat{TS: time.UnixMilli(f.nowMs()).UTC().Format(time.RFC3339), StateSeq: f.seq, NowMs: nowMs,
				SlotOffsetMs: now.Sub(slotStart(now)).Milliseconds()}, false)
		}
	}
	msgs := f.take()
	f.mu.Unlock()
	f.deliver(msgs)
}

// crossed reports whether offset into any slot lies in (prev, now].
func crossed(prev, now time.Time, off time.Duration) bool {
	for _, s := range []time.Time{slotStart(prev), slotStart(now)} {
		if t := s.Add(off); t.After(prev) && !t.After(now) {
			return true
		}
	}
	return false
}

func (f *Fake) step(prev, now time.Time) {
	if f.switchTo != "" && !now.Before(f.switchAt) && f.radioTX != "tx" && !f.o.SwitchStuck {
		f.selected, f.switchTo = f.switchTo, ""
		f.publishStation(false)
	}
	if f.sess != SessionRunning {
		return
	}
	if !f.endsAt.IsZero() && !now.Before(f.endsAt) {
		f.endSession()
		f.dirty = true
		return
	}
	if f.o.PresenceCutAfter > 0 && !now.Before(f.startedAt.Add(f.o.PresenceCutAfter)) &&
		!f.presenceEnd.IsZero() && f.presenceEnd.Sub(now) > 90*time.Second {
		f.presenceEnd = now.Add(90 * time.Second)
		f.dirty = true
	}
	if f.o.SetCallAfter > 0 && !f.capAnnounced && f.canSetCall() {
		f.capAnnounced = true
		f.dirty = true
	}
	if f.o.LatchAfter > 0 && !f.latched && !now.Before(f.startedAt.Add(f.o.LatchAfter)) {
		f.latch()
	}
	if f.o.OfflineAfter > 0 && !f.silent && !now.Before(f.startedAt.Add(f.o.OfflineAfter)) {
		f.silent = true
		f.publishStatus("offline")
	}
	if f.halts > 0 && !now.Before(f.nextHalt) {
		f.halts--
		f.nextHalt = f.nextHalt.Add(time.Minute)
		l := f.logLine("halt", "antenna", resultSent)
		f.logLines = append(f.logLines, l)
		if f.o.HaltTookEffect {
			if f.effectAt == nil {
				f.effectAt = map[int64]time.Time{}
			}
			f.effectAt[l.ID] = now.Add(500 * time.Millisecond)
		}
		f.dirty = true
	}
	for id, at := range f.effectAt {
		if now.Before(at) {
			continue
		}
		delete(f.effectAt, id)
		for i := range f.logLines {
			if f.logLines[i].ID == id {
				f.logLines[i].Result, f.logLines[i].TimeMs = "took-effect", f.nowMs()
			}
		}
		f.dirty = true
	}
	// the call change stages
	if f.ccStage != "" && !now.Before(f.ccNext) {
		f.ccAdvance(now)
	}
	// transmission: even slots (odd for Odd), +0.3 s .. +13.0 s
	if crossed(prev, now, 300*time.Millisecond) {
		s := slotStart(now)
		if idx := s.Unix() / 15; (idx%2 == 1) == f.o.Odd {
			f.tryTX(s)
		}
	}
	if f.transmitting && crossed(prev, now, 13*time.Second) {
		f.transmitting = false
		f.setTX("rx")
		f.dirty = true
	}
	if crossed(prev, now, 14*time.Second) {
		f.batch(now)
	}
}

func (f *Fake) gateOpen() bool {
	if f.mode != "auto" || f.latched {
		return false
	}
	if !f.endsAt.IsZero() && !f.now.Before(f.endsAt) {
		return false
	}
	if f.cc != nil {
		if f.cc.State != CallDone || f.deCall != f.cc.Call {
			return false
		}
		if f.cc.Port != "" && f.selected != f.cc.Port {
			return false
		}
	}
	return true
}

func (f *Fake) tryTX(s time.Time) {
	if !f.gateOpen() {
		return
	}
	f.txEnabled, f.transmitting = true, true
	f.txStartSlt = s
	f.txLines = append(f.txLines, TxLine{PeriodStartMs: s.UnixMilli(), Band: f.o.Band, DF: 1500,
		Text: "CQ " + f.deCall + " JO32"})
	f.setTX("tx")
	f.dirty = true
}

func (f *Fake) batch(now time.Time) {
	if f.cc == nil || (f.cc.State != CallPending && f.cc.State != CallDeferred) {
		return
	}
	if f.transmitting {
		f.cc.State, f.cc.Reason = CallDeferred, "transmitting"
		f.dirty = true
		return
	}
	if f.o.DeferAlways || f.deferLeft > 0 {
		f.deferLeft--
		f.cc.State, f.cc.Reason = CallDeferred, "qso in progress"
		f.dirty = true
		return
	}
	f.cc.Reason = ""
	if f.txEnabled {
		f.cc.State, f.ccStage = CallHalting, "halting"
		f.txEnabled = false
		f.logLines = append(f.logLines, f.logLine("halt", "call", resultSent))
		f.ccNext = now.Add(300 * time.Millisecond)
	} else {
		f.cc.State, f.ccStage = CallSetting, "setting"
		f.ccNext = now.Add(200 * time.Millisecond)
	}
	f.dirty = true
}

func (f *Fake) ccAdvance(now time.Time) {
	switch f.ccStage {
	case "halting":
		f.cc.State, f.ccStage = CallSetting, "setting"
		f.ccNext = now.Add(200 * time.Millisecond)
	case "setting":
		if f.failLeft > 0 {
			f.failLeft--
			f.ccStage = "echo"
			f.ccNext = now.Add(2 * time.Second)
		} else {
			f.deCall = f.cc.Call
			f.cc.State, f.ccStage = CallDone, ""
		}
	case "echo":
		f.cc.State, f.cc.Reason, f.ccStage = CallFailed, "no echo", ""
	}
	f.cc.AtMs = f.nowMs()
	f.dirty = true
}

// Describe is a one-line summary for test failures.
func (f *Fake) Describe() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	cc := "-"
	if f.cc != nil {
		cc = fmt.Sprintf("%s/%s", f.cc.Call, f.cc.State)
	}
	return fmt.Sprintf("session=%s latched=%v de=%s cc=%s port=%s tx=%v", f.sess, f.latched, f.deCall, cc, f.selected, f.transmitting)
}
