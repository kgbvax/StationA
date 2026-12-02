package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	"antcompare/internal/clock"
	"antcompare/internal/session"
)

// Bus is the part of the station bus the run needs. Handlers must never publish.
type Bus interface {
	Publish(ctx context.Context, topic string, payload []byte) error
	Subscribe(topic string, h func(topic string, payload []byte, retained bool)) error
	Connected() bool
}

// Config for one run.
type Config struct {
	Prefix   string // topic prefix, e.g. "muehle/hf"
	Band     string // e.g. "40m"
	A, B     session.Antenna
	Block    int
	Duration time.Duration

	// Clock is the time source of the hooked loop (default: the wall clock).
	Clock clock.Clock

	// The two-call test (antcompare test) records its calls in the start event.
	CallA, CallB string
	Control      string
	Primary      string // the configured call of WSJT-X (recorded in the start event)

	// CheckOnly stops after the checks of the bus (nothing is recorded or sent).
	CheckOnly bool

	// The hooks. With Boundary set, Run does no A/B scheduling of its own: it
	// calls Prepare once, then runs the loop for Duration, which calls Guard about
	// every 500 ms and Boundary at +2.0 s and +13.5 s of every slot. OnEnd runs
	// when the loop ends for any reason, also an error, a cancelled ctx or a panic
	// (cause is then the error, or nil), before the band choice is restored. The
	// context OnEnd gets is not cancelled.
	Prepare  func(ctx context.Context, st *Station) error
	Boundary func(ctx context.Context, st *Station, p Plan) error
	Guard    func(ctx context.Context, st *Station) error
	OnEnd    func(ctx context.Context, st *Station, cause error)
}

// Station holds the latest station state seen on the bus. Paho handlers only update
// it and record events; they never publish (a blocking publish in a handler
// deadlocks).
type Station struct {
	bus Bus
	cfg Config
	clk clock.Clock
	w   *session.Writer
	log *slog.Logger

	mu        sync.Mutex
	radioOK   bool
	band      string
	tx        string
	txStart   time.Time // last rx->tx edge
	freq      int64
	port      string
	selSource string
	choice    *bandChoice
	seen      map[string]bool
	restore   string
	wmu       sync.Mutex // guards recording, stopped and buf
	recording bool
	stopped   bool // the run ended: the session file may be closed, events are dropped
	buf       []session.Event
}

type radioState struct {
	FreqHz       int64  `json:"freq_hz"`
	Band         string `json:"band"`
	TX           string `json:"tx"`
	DeviceOnline bool   `json:"device_online"`
	RFPowerW     *int   `json:"rf_power_w"`
}

type switchState struct {
	Selected string `json:"selected"`
}

type bandChoice struct {
	Band     string   `json:"band"`
	Options  []string `json:"options"`
	Selected string   `json:"selected"`
}

type selectState struct {
	Source     string      `json:"source"`
	BandChoice *bandChoice `json:"band_choice"`
}

// Record writes an event; T defaults to the clock. Until the checks of the run
// passed, events (the retained snapshots) wait in a buffer, so a run that only checks
// leaves nothing in the session file.
func (b *Station) Record(e session.Event) {
	if e.T.IsZero() {
		e.T = b.clk.Now()
	}
	b.wmu.Lock()
	defer b.wmu.Unlock()
	if b.stopped {
		return
	}
	if !b.recording {
		b.buf = append(b.buf, e)
		return
	}
	b.write(e)
}

func (b *Station) write(e session.Event) {
	if err := b.w.Write(e); err != nil {
		b.log.Error("write session", "err", err)
	}
}

func (b *Station) startRecording() {
	b.wmu.Lock()
	defer b.wmu.Unlock()
	b.recording = true
	for _, e := range b.buf {
		b.write(e)
	}
	b.buf = nil
}

// stopRecording ends the recording when Run returns. The MQTT subscriptions stay
// until the client disconnects, so later snapshots must not reach the writer,
// which the caller closes.
func (b *Station) stopRecording() {
	b.wmu.Lock()
	defer b.wmu.Unlock()
	b.stopped, b.recording, b.buf = true, false, nil
}

func (b *Station) onRadio(payload []byte) {
	var s radioState
	if err := json.Unmarshal(payload, &s); err != nil {
		b.log.Warn("radio/state not JSON", "err", err)
		return
	}
	now := b.clk.Now()
	b.mu.Lock()
	defer b.mu.Unlock()
	first := !b.seen["radio"]
	b.seen["radio"] = true
	b.radioOK = s.DeviceOnline
	b.band = s.Band
	if first && s.RFPowerW != nil {
		b.Record(session.Event{T: now, Kind: session.KindPower, Power: &session.PowerEvent{Watts: *s.RFPowerW}})
	}
	if s.TX != "" && s.TX != b.tx {
		if s.TX == "tx" {
			b.txStart = now
		}
		b.tx = s.TX
		b.Record(session.Event{T: now, Kind: session.KindTX, TX: s.TX})
	}
	if s.FreqHz != 0 && s.FreqHz != b.freq {
		b.freq = s.FreqHz
		b.Record(session.Event{T: now, Kind: session.KindFreq, FreqHz: s.FreqHz})
	}
}

func (b *Station) onSwitch(payload []byte) {
	var s switchState
	if err := json.Unmarshal(payload, &s); err != nil {
		b.log.Warn("ant-switch/state not JSON", "err", err)
		return
	}
	now := b.clk.Now()
	b.mu.Lock()
	defer b.mu.Unlock()
	b.seen["switch"] = true
	if s.Selected != "" && s.Selected != b.port {
		b.port = s.Selected
		b.Record(session.Event{T: now, Kind: session.KindPort, Port: s.Selected})
	}
}

func (b *Station) onSelect(payload []byte) {
	var s selectState
	if err := json.Unmarshal(payload, &s); err != nil {
		b.log.Warn("antenna-select/state not JSON", "err", err)
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.seen["select"] = true
	if s.Source != b.selSource && b.selSource != "" {
		b.log.Info("antenna-select source changed", "from", b.selSource, "to", s.Source)
	}
	b.selSource = s.Source
	b.choice = s.BandChoice
}

// Snapshot is the station state at one moment.
type Snapshot struct {
	RadioOK   bool
	Band, TX  string
	TXStart   time.Time
	Port      string
	SelSource string
	Choice    *bandChoice
	SeenAll   bool
	Connected bool
}

// Snap copies the station state.
func (b *Station) Snap() Snapshot {
	b.mu.Lock()
	defer b.mu.Unlock()
	return Snapshot{b.radioOK, b.band, b.tx, b.txStart, b.port, b.selSource, b.choice,
		b.seen["radio"] && b.seen["switch"] && b.seen["select"], b.bus.Connected()}
}

// Restore is the band choice that was active at the start.
func (b *Station) Restore() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.restore
}

// Config of the run.
func (b *Station) Config() Config { return b.cfg }

// Choose sends the one-shot antenna-select band choice for port and records it.
func (b *Station) Choose(ctx context.Context, port string) error {
	payload := fmt.Sprintf(`{"choose":{"band":%q,"port":%q}}`, b.cfg.Band, port)
	pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := b.bus.Publish(pctx, b.cfg.Prefix+"/antenna-select/cmd", []byte(payload)); err != nil {
		b.log.Error("publish choose", "port", port, "err", err)
		return err
	}
	b.Record(session.Event{Kind: session.KindCmd, Port: port})
	return nil
}

func newStation(bus Bus, cfg Config, w *session.Writer, log *slog.Logger) *Station {
	clk := cfg.Clock
	if clk == nil {
		clk = clock.Real{}
	}
	return &Station{bus: bus, cfg: cfg, clk: clk, w: w, log: log, seen: map[string]bool{}}
}

// check verifies the preconditions on the bus.
func (b *Station) check() error {
	s, cfg := b.Snap(), b.cfg
	switch {
	case !s.RadioOK:
		return errors.New("radio is not online (radio/state.device_online false)")
	case s.Band != cfg.Band:
		return fmt.Errorf("radio is on %q, not %s", s.Band, cfg.Band)
	case s.SelSource != "auto":
		return fmt.Errorf("antenna-select source is %q, not auto: release the operator hold / manual first", s.SelSource)
	case s.Choice == nil || s.Choice.Band != cfg.Band:
		return fmt.Errorf("antenna-select offers no band choice on %s", cfg.Band)
	case !slices.Contains(s.Choice.Options, cfg.A.Port) || !slices.Contains(s.Choice.Options, cfg.B.Port):
		return fmt.Errorf("ports %s/%s not in the %s options %v", cfg.A.Port, cfg.B.Port, cfg.Band, s.Choice.Options)
	}
	return nil
}

// open subscribes and waits for the retained snapshots.
func (b *Station) open(ctx context.Context) error {
	subs := map[string]func([]byte){
		b.cfg.Prefix + "/radio/state":          b.onRadio,
		b.cfg.Prefix + "/ant-switch/state":     b.onSwitch,
		b.cfg.Prefix + "/antenna-select/state": b.onSelect,
	}
	for topic, h := range subs {
		h := h
		if err := b.bus.Subscribe(topic, func(_ string, p []byte, _ bool) { h(p) }); err != nil {
			return fmt.Errorf("subscribe %s: %w", topic, err)
		}
	}
	deadline := b.clk.Now().Add(10 * time.Second)
	for !b.Snap().SeenAll {
		if b.clk.Now().After(deadline) {
			return errors.New("no retained state from radio, ant-switch or antenna-select within 10 s")
		}
		if err := b.clk.Sleep(ctx, 200*time.Millisecond); err != nil {
			return err
		}
	}
	return nil
}

// Run executes the schedule until the duration ends or ctx is cancelled, then
// restores the band choice that was active at start.
func Run(ctx context.Context, bus Bus, cfg Config, w *session.Writer, log *slog.Logger) error {
	st := newStation(bus, cfg, w, log)
	defer st.stopRecording()
	if err := st.open(ctx); err != nil {
		return err
	}
	if err := st.check(); err != nil {
		return err
	}
	if cfg.CheckOnly {
		return nil
	}
	s := st.Snap()
	st.restore = s.Choice.Selected
	st.startRecording()
	st.Record(session.Event{Kind: session.KindStart, Band: cfg.Band, A: &cfg.A, B: &cfg.B,
		Restore: st.restore, Block: cfg.Block, CallA: cfg.CallA, CallB: cfg.CallB,
		Control: cfg.Control, Primary: cfg.Primary})
	log.Info("run started", "band", cfg.Band, "a", cfg.A.Port, "b", cfg.B.Port,
		"block_slots", cfg.Block, "duration", cfg.Duration, "restore", st.restore, "port_now", s.Port)
	if cfg.Boundary != nil {
		return st.runHooked(ctx)
	}
	return st.runPlain(ctx)
}

// restoreAntenna puts the original band choice back, after the radio stopped
// transmitting (antenna-select would defer the change under TX anyway).
func (b *Station) restoreAntenna(ctx context.Context) {
	deadline := b.clk.Now().Add(30 * time.Second)
	for b.Snap().TX == "tx" && b.clk.Now().Before(deadline) {
		if b.clk.Sleep(ctx, 250*time.Millisecond) != nil {
			break
		}
	}
	if err := b.Choose(ctx, b.restore); err != nil {
		b.log.Error("restore band choice", "port", b.restore, "err", err)
	}
	b.Record(session.Event{Kind: session.KindEnd})
	b.log.Info("run ended, choice restored", "port", b.restore)
}

// runHooked is the loop of the two-call test.
func (b *Station) runHooked(ctx context.Context) (err error) {
	defer func() {
		if r := recover(); r != nil {
			b.log.Error("panic in the run loop", "panic", r, "stack", string(debug.Stack()))
			err = fmt.Errorf("panic: %v", r)
		}
		cctx := context.WithoutCancel(ctx)
		if b.cfg.OnEnd != nil {
			func() {
				defer func() {
					if r := recover(); r != nil {
						b.log.Error("panic in OnEnd", "panic", r, "stack", string(debug.Stack()))
					}
				}()
				b.cfg.OnEnd(cctx, b, err)
			}()
		}
		b.restoreAntenna(cctx)
	}()
	if b.cfg.Prepare != nil {
		if err = b.cfg.Prepare(ctx, b); err != nil {
			return err
		}
	}
	end := b.clk.Now().Add(b.cfg.Duration)
	last := b.clk.Now()
	for {
		at, slot, late := NextMoment(last)
		if !at.Before(end) {
			return nil
		}
		for now := b.clk.Now(); now.Before(at); now = b.clk.Now() {
			if b.cfg.Guard != nil {
				if err = b.cfg.Guard(ctx, b); err != nil {
					return err
				}
			}
			if err = b.clk.Sleep(ctx, min(at.Sub(now), 500*time.Millisecond)); err != nil {
				return err
			}
		}
		p := PlanBoundary(slot, b.cfg.Block)
		p.Late = late
		if err = b.cfg.Boundary(ctx, b, p); err != nil {
			return err
		}
		last = at
		if n := b.clk.Now(); n.After(last) {
			last = n
		}
	}
}

// runPlain is the one-callsign schedule of `antcompare run`.
func (b *Station) runPlain(ctx context.Context) error {
	cfg, log := b.cfg, b.log
	restore := b.restore
	defer func() {
		_ = b.Choose(context.WithoutCancel(ctx), restore)
		b.Record(session.Event{Kind: session.KindEnd})
		log.Info("run ended, choice restored", "port", restore)
	}()

	sched := Schedule{Block: cfg.Block}
	end := time.Now().Add(cfg.Duration)
	last := ""
	afterTX := 0
	var verify time.Time
	var verifyPort string
	for {
		at, slot := NextDecision(time.Now())
		if at.After(end) {
			return nil
		}
		timer := time.NewTimer(time.Until(at))
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
		s := b.Snap()
		if !verify.IsZero() && time.Now().After(verify) && s.Port != verifyPort {
			log.Warn("switch did not follow", "want", verifyPort, "selected", s.Port,
				"antenna_select_source", s.SelSource)
		}
		verify = time.Time{}
		if s.Band != cfg.Band || !s.RadioOK {
			log.Warn("radio not on the test band, switching paused", "band", s.Band, "online", s.RadioOK)
			last = ""
			continue
		}
		want := cfg.A.Port
		if sched.UseB(slot) {
			want = cfg.B.Port
		}
		if want == last && s.Port == want {
			continue
		}
		if SwitchFollowsOwnTX(s.TXStart, slot.Add(-SlotSeconds*time.Second)) {
			afterTX++
			if afterTX == 1 || afterTX%10 == 0 {
				log.Warn("switch comes right after your own TX: WSJT-X transmits in the slot that ends a block; set WSJT-X to Tx even/1st",
					"count", afterTX, "block_slots", cfg.Block)
			}
		}
		if s.TX == "tx" {
			log.Warn("still transmitting at the switch moment; antenna-select defers the change", "port", want)
		}
		if err := b.Choose(ctx, want); err != nil {
			continue
		}
		last = want
		verify, verifyPort = time.Now().Add(5*time.Second), want
		log.Info("antenna", "port", want, "from_slot", slot.UTC().Format("15:04:05"))
	}
}
