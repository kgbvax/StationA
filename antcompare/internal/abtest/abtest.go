// Package abtest is the orchestrator of `antcompare test`: a two-call FT8 antenna
// A/B test driven through 75auto. It preflights, starts a 75auto session with a
// deadline, binds the call, alternates call and antenna in blocks with a guard slot,
// supervises the run and always cleans up (call back to the primary call, session
// ended, antenna restored). It never touches the operator presence: the run has to
// fit in the remaining presence time, and the commands touch, arm_cq and mode are
// not in the allowlist of package autoop.
//
// The clock, the auto-op client, the station bus and the horstreporter fetcher are
// injected, so a test runs the whole sequence against autoop.Fake on a fake clock.
package abtest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"antcompare/internal/autoop"
	"antcompare/internal/clock"
	"antcompare/internal/export"
	"antcompare/internal/run"
	"antcompare/internal/session"
)

// DefaultRuleSet is the 75auto rule set of the test.
const DefaultRuleSet = "antcompare.gess"

// Timing limits of the run protocol.
const (
	autoOpDownLimit  = 30 * time.Second // auto-op unreachable
	brokerLostLimit  = 60 * time.Second // broker link down
	callDeferLimit   = 4 * time.Minute  // my_call deferred or pending
	switchSettle     = 3 * time.Second  // ant-switch follows a choice
	noTXLimit        = 6 * time.Minute  // no own transmission while a run is going
	bandLimit        = 30 * time.Second // radio off the test band
	maxAntennaHalts  = 3                // the third antenna halt aborts
	cleanupCallWait  = 30 * time.Second
	cleanupDEConfirm = 10 * time.Second
	presenceReserve  = 5 * time.Minute
	presenceStop     = 2 * time.Minute // stop the run when less presence is left
	pollStep         = 250 * time.Millisecond
	statusWait       = 20 * time.Second
	// capabilityWait: WSJT-X announces its extensions (set-my-call) with each
	// 15 s heartbeat, and 75auto only listens once the session started.
	capabilityWait = 20 * time.Second
	reconnectGrace = 15 * time.Second
)

// The reasons a test aborts. They wrap into the error Test returns.
var (
	ErrLatched       = errors.New("75auto latched a stop")
	ErrAutoOpOffline = errors.New("auto-op offline for more than 30 s")
	ErrBrokerLost    = errors.New("broker link lost for more than 60 s")
	ErrOddTX         = errors.New("transmission in an odd slot: set WSJT-X to Tx even/1st")
	ErrCallDeferred  = errors.New("call change deferred for more than 4 min")
	ErrCallFailed    = errors.New("call change failed twice")
	ErrSwitch        = errors.New("antenna switch did not settle")
	ErrAntennaHalts  = errors.New("third antenna halt")
	ErrSafetyHalt    = errors.New("75auto made a safety halt")
	ErrPresence      = errors.New("operator presence too short for the test")
	ErrClockSkew     = errors.New("the clock of 75auto is more than 1 s off")
	ErrNoTX          = errors.New("no transmission")
	ErrSessionEnded  = errors.New("the 75auto session ended")
	ErrBand          = errors.New("radio left the test band")
	ErrNoCapability  = errors.New("WSJT-X cannot set the call (set-my-call)")
	ErrFirstCall     = errors.New("not on call A")
)

// AutoOp is the part of autoop.Client the orchestrator uses.
type AutoOp interface {
	Send(ctx context.Context, action string, value any) (autoop.CmdResult, error)
	Snapshot() autoop.Snap
}

// Fetcher is horstreporter.
type Fetcher interface {
	Ping(ctx context.Context) error
	Fetch(ctx context.Context, calls []string, expectB bool, t0, t1 time.Time) ([]export.HorstSpot, error)
}

// Config of one test.
type Config struct {
	Prefix       string // station topic prefix, e.g. muehle/hf
	Band         string
	A, B         session.Antenna
	CallA, CallB string // call B "" = one call (the same barrier, the same call each time)
	// Primary is the configured call of WSJT-X, used for regular operation. The
	// session must start on it, and the cleanup goes back to it. "" = CallA.
	Primary  string
	Block    int // slots per block: even, at least 6
	Duration time.Duration
	Warmup   time.Duration
	Control  string // "calls": the antenna stays on A, only the calls alternate
	Mode     string // "auto" (CQ through 75auto) or "observe" (no TX)
	NoAutoop bool   // antenna switching only, no 75auto
	RuleSet  string
	// PreflightOnly stops after the preflight.
	PreflightOnly bool
	// Wake, if set, is called when auto-op is offline (the shack PC sleeps); the
	// preflight then waits for it to come online.
	Wake func(ctx context.Context) error
}

// Validate checks the parameters.
func (c *Config) Validate() error {
	switch {
	case c.Block < 6 || c.Block%2 != 0:
		return fmt.Errorf("block %d: must be even and at least 6 slots (the guard protocol needs b-3 .. b)", c.Block)
	case c.CallA == "":
		return errors.New("call A is required")
	case c.Mode != "auto" && c.Mode != "observe":
		return fmt.Errorf("mode %q: want auto or observe", c.Mode)
	case c.Control != "" && c.Control != "calls":
		return fmt.Errorf("control %q: want calls or empty", c.Control)
	case c.Control == "calls" && (c.CallB == "" || c.NoAutoop):
		return errors.New("-control calls needs two calls and 75auto")
	case c.Duration <= 0:
		return errors.New("duration must be positive")
	case c.Warmup < 0:
		return errors.New("warmup must not be negative")
	case !c.NoAutoop && c.maxS() > maxSessionS:
		return fmt.Errorf("warm-up + duration + margin is %ds; 75auto takes max_s up to %ds (6 h)", c.maxS(), maxSessionS)
	}
	c.CallA, c.CallB, c.Primary = strings.ToUpper(c.CallA), strings.ToUpper(c.CallB), strings.ToUpper(c.Primary)
	if c.Primary == "" {
		c.Primary = c.CallA
	}
	if c.RuleSet == "" {
		c.RuleSet = DefaultRuleSet
	}
	return nil
}

// maxSessionS is the largest max_s 75auto accepts.
const maxSessionS = 6 * 3600

// maxS is the session time limit sent with start_session: the warm-up, the run, and
// a margin of 10 minutes and two blocks for stretched blocks and the cleanup.
func (c *Config) maxS() int {
	margin := 10*time.Minute + 2*time.Duration(c.Block)*run.SlotSeconds*time.Second
	return int((c.Warmup + c.Duration + margin) / time.Second)
}

// Deps are the injected parts.
type Deps struct {
	Clock  clock.Clock
	Auto   AutoOp
	Bus    run.Bus
	Fetch  Fetcher
	Writer *session.Writer
	Log    *slog.Logger
	Out    io.Writer // preflight lines; nil = discard
}

// Outcome describes what the test did, for the caller and for the tests.
type Outcome struct {
	Started  bool   // start_session was accepted
	Primary  string // the configured call (DE call of the first Status)
	Blocks   int    // blocks started after the warm-up
	Cleanup  []string
	Preflown bool
}

// Compared reports whether the run reached its second block, so that both antennas
// carried a block. A run that stopped earlier has nothing to compare: the upload wait
// and the analysis are skipped.
func (o *Outcome) Compared() bool { return o != nil && o.Blocks > 0 }

type orch struct {
	cfg Config
	d   Deps
	clk clock.Clock
	log *slog.Logger
	out *Outcome

	st *run.Station

	tracking bool
	ending   bool // the cleanup runs: an ended session is expected
	startAt  time.Time
	startMs  int64 // startAt in ms, to ignore the lines of an older session
	started  bool  // start_session accepted
	// sawRunning: /state showed the session running after the start. Until then a
	// retained /state of the previous session can still say "ended".
	sawRunning bool
	maybe      bool // start_session may have been executed
	primary    string
	curJ       int
	k0         int64 // absolute block number of block 0
	// shift is the number of slots (even) by which the block grid moved after late
	// antenna switches, so that a late block keeps its full length.
	shift      int64
	switchAt   time.Time // when changeCall sent the last antenna choice
	minReq     int64     // first slot index at which the next call change may be requested
	endAt      time.Time
	warm       bool // warm-up done: the no-TX supervision is on
	presenceOK bool // the presence check passed: supervise the presence left
	lastTXAt   time.Time
	loopStart  time.Time

	// recorder state
	prevAuto    string
	prevCmdID   string
	prevDE      string
	prevPort    string
	prevCC      string
	seenTx      map[int64]bool
	haltRes     map[int64]string // halt log line id -> latest result
	haltCounted map[int64]bool
	antHalts    int
	pendingErr  error
	brokerDown  time.Time
	graceUntil  time.Time
	bandOff     time.Time
	lastConnect bool
}

// Test runs the whole sequence up to the cleanup. It returns the Outcome and the
// reason the test ended early (nil for a normal end). Uploads, fetch and analysis
// are the caller's job.
func Test(ctx context.Context, d Deps, cfg Config) (*Outcome, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if d.Clock == nil {
		d.Clock = clock.Real{}
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	if d.Out == nil {
		d.Out = io.Discard
	}
	o := &orch{cfg: cfg, d: d, clk: d.Clock, log: d.Log, out: &Outcome{},
		seenTx: map[int64]bool{}, haltRes: map[int64]string{}, haltCounted: map[int64]bool{}, lastConnect: true}
	if !cfg.NoAutoop {
		if err := o.preflight(ctx); err != nil {
			return o.out, err
		}
	}
	rc := run.Config{
		Prefix: cfg.Prefix, Band: cfg.Band, A: cfg.A, B: cfg.B, Block: cfg.Block, Duration: cfg.Duration,
		Clock: d.Clock, CallA: strings.ToUpper(cfg.CallA), CallB: strings.ToUpper(cfg.CallB),
		Control: cfg.Control, Primary: strings.ToUpper(cfg.Primary), CheckOnly: cfg.PreflightOnly,
		Prepare: o.prepare, Boundary: o.boundary, Guard: o.guard, OnEnd: o.cleanup,
	}
	err := run.Run(ctx, d.Bus, rc, d.Writer, d.Log)
	if cfg.PreflightOnly && err == nil {
		o.out.Preflown = true
	}
	return o.out, err
}

// -- time helpers -----------------------------------------------------------

func (o *orch) now() time.Time { return o.clk.Now() }

// sleep waits d in steps and supervises the run in between.
func (o *orch) sleep(ctx context.Context, d time.Duration) error {
	end := o.now().Add(d)
	for {
		if err := o.supervise(ctx); err != nil {
			return err
		}
		left := end.Sub(o.now())
		if left <= 0 {
			return nil
		}
		if err := o.clk.Sleep(ctx, min(left, pollStep)); err != nil {
			return err
		}
	}
}

// waitUntil polls cond (supervised) until it holds or timeout passes.
func (o *orch) waitUntil(ctx context.Context, timeout time.Duration, cond func() bool) (bool, error) {
	end := o.now().Add(timeout)
	for {
		if err := o.supervise(ctx); err != nil {
			return false, err
		}
		if cond() {
			return true, nil
		}
		if !o.now().Before(end) {
			return false, nil
		}
		if err := o.clk.Sleep(ctx, pollStep); err != nil {
			return false, err
		}
	}
}

// waitFree is waitUntil without supervision, for the cleanup.
func (o *orch) waitFree(ctx context.Context, timeout time.Duration, cond func() bool) bool {
	end := o.now().Add(timeout)
	for {
		o.record(o.d.Auto.Snapshot())
		if cond() {
			return true
		}
		if !o.now().Before(end) {
			return false
		}
		if o.clk.Sleep(ctx, pollStep) != nil {
			return cond()
		}
	}
}

func (o *orch) note(format string, a ...any) {
	msg := fmt.Sprintf(format, a...)
	o.log.Info("note", "text", msg)
	if o.st != nil {
		o.st.Record(session.Event{Kind: session.KindNote, Note: msg})
	}
}

// send sends one command and records the result.
func (o *orch) send(ctx context.Context, action string, value any) (autoop.CmdResult, error) {
	r, err := o.d.Auto.Send(ctx, action, value)
	o.record(o.d.Auto.Snapshot())
	return r, err
}
