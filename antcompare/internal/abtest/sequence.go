package abtest

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"antcompare/internal/autoop"
	"antcompare/internal/run"
	"antcompare/internal/session"
)

// guard is the supervisor hook of the run loop.
func (o *orch) guard(ctx context.Context, _ *run.Station) error { return o.supervise(ctx) }

// assign is the call and the port of block j (block 0 = A side). Block j is on side
// A when j is even. Call A always goes with antenna A and call B with antenna B, so a
// report's sender call alone tells the antenna. With -control calls the antenna stays
// on A and only the calls alternate.
func (o *orch) assign(j int) (call, port string) {
	cfg := o.cfg
	callA, callB := strings.ToUpper(cfg.CallA), strings.ToUpper(cfg.CallB)
	sideB := j%2 == 1
	if callB == "" { // one call: the same barrier, the same call each time
		if sideB {
			return callA, cfg.B.Port
		}
		return callA, cfg.A.Port
	}
	call, port = callA, cfg.A.Port
	if sideB {
		call, port = callB, cfg.B.Port
	}
	if cfg.Control == "calls" {
		port = cfg.A.Port
	}
	return call, port
}

// prepare starts the session and brings the station to the first block: call A on
// antenna A, the first transmission checked, the clock at a block boundary.
func (o *orch) prepare(ctx context.Context, st *run.Station) error {
	o.st = st
	cfg := o.cfg
	o.startAt = o.now()
	o.startMs = o.startAt.UnixMilli()
	o.lastTXAt = o.startAt
	n := int64(cfg.Block)

	if cfg.NoAutoop {
		if err := o.settle(ctx, cfg.A.Port); err != nil {
			return err
		}
		return o.alignToBoundary(ctx, n)
	}
	o.tracking = true
	if err := o.startSession(ctx); err != nil {
		return err
	}
	if err := o.checkSession(ctx); err != nil {
		return err
	}
	callA, portA := o.assign(0)
	if err := o.changeCall(ctx, callA, portA, false); err != nil {
		return err
	}
	if cfg.Mode == "auto" {
		if err := o.firstTX(ctx, callA); err != nil {
			return err
		}
	}
	if err := o.alignToBoundary(ctx, n); err != nil {
		return err
	}
	o.warm = true
	o.lastTXAt = o.now()
	return nil
}

func (o *orch) startSession(ctx context.Context) error {
	cfg := o.cfg
	maxS := cfg.maxS()
	o.maybe = true
	_, err := o.send(ctx, autoop.ActStart, autoop.StartValue{RuleSet: cfg.RuleSet, Mode: cfg.Mode, MaxS: maxS})
	switch {
	case err == nil:
		o.started = true
		o.out.Started = true
		o.note("session started: rule set %s, mode %s, max_s %d", cfg.RuleSet, cfg.Mode, maxS)
		return nil
	case isRefused(err), isNotAllowed(err), errors.Is(err, autoop.ErrNoKey):
		// 75auto said no, or nothing was published.
		o.maybe = false
		return fmt.Errorf("start_session: %w", err)
	default:
		// No answer, a cancelled context while waiting for it, or a publish error
		// after which the message may still have gone out: the session may run.
		// The cleanup ends it if there is one.
		return fmt.Errorf("start_session: %w", err)
	}
}

func isNotAllowed(err error) bool {
	var n *autoop.NotAllowedError
	return errors.As(err, &n)
}

func isPublishError(err error) bool {
	var p *autoop.PublishError
	return errors.As(err, &p)
}

func isRefused(err error) bool {
	var r *autoop.RefusedError
	return errors.As(err, &r)
}

// checkSession waits for the first Status (the primary call), the presence time and
// the set-my-call capability.
func (o *orch) checkSession(ctx context.Context) error {
	cfg := o.cfg
	ok, err := o.waitUntil(ctx, statusWait, func() bool {
		s := o.d.Auto.Snapshot().State
		return s.Session.State == autoop.SessionRunning && s.Station.DeCall != "" &&
			(cfg.Mode != "auto" || s.PresenceEndMs > 0)
	})
	if err != nil {
		return err
	}
	s := o.d.Auto.Snapshot().State
	if !ok {
		return fmt.Errorf("no Status from WSJT-X (or no presence time) within %s after the start (session %q, de_call %q)",
			statusWait, s.Session.State, s.Station.DeCall)
	}
	// 75auto clears a call override left from an earlier run at the session start;
	// give that a moment before the DE call counts as the primary call.
	callA, callB, primary := strings.ToUpper(cfg.CallA), strings.ToUpper(cfg.CallB), strings.ToUpper(cfg.Primary)
	if primary == "" {
		primary = callA
	}
	if _, err := o.waitUntil(ctx, 10*time.Second, func() bool {
		return strings.EqualFold(o.d.Auto.Snapshot().State.Station.DeCall, primary)
	}); err != nil {
		return err
	}
	s = o.d.Auto.Snapshot().State
	de := strings.ToUpper(s.Station.DeCall)
	if de != primary {
		// The cleanup goes back to the configured call: the primary call when
		// WSJT-X still shows a test call (a left-over override), else the call
		// WSJT-X shows.
		o.primary = de
		if de == callA || de == callB {
			o.primary = primary
		}
		o.out.Primary = o.primary
		return fmt.Errorf("%w: WSJT-X shows the DE call %s, not the primary call %s (-call must be the configured call of WSJT-X)",
			ErrFirstCall, de, primary)
	}
	o.primary = de
	o.out.Primary = o.primary
	o.note("primary call %s", o.primary)
	// The exact clock check: now_ms of /beat only moves while a session runs, so
	// the preflight could only check whole seconds.
	since := o.now()
	if _, err := o.waitUntil(ctx, 10*time.Second, func() bool {
		return o.d.Auto.Snapshot().BeatAt.After(since)
	}); err != nil {
		return err
	}
	if snap := o.d.Auto.Snapshot(); snap.BeatAt.After(since) {
		if skew, precise, ok := snap.Beat.Skew(snap.BeatAt, true); ok && precise {
			o.note("clock skew %s", skew.Round(time.Millisecond))
			if skew.Abs() > time.Second {
				return fmt.Errorf("%w: %s", ErrClockSkew, skew.Round(time.Millisecond))
			}
		}
	} else {
		o.note("no /beat within 10 s after the start: exact clock check skipped")
	}
	if ok, err := o.waitUntil(ctx, capabilityWait, func() bool {
		return o.d.Auto.Snapshot().State.Station.CanSetCall
	}); err != nil {
		return err
	} else if !ok {
		return fmt.Errorf("%w: not announced within %s after the start", ErrNoCapability, capabilityWait)
	}
	s = o.d.Auto.Snapshot().State
	if cfg.Mode == "auto" {
		need := cfg.Warmup + cfg.Duration + presenceReserve
		have := time.Duration(s.PresenceEndMs-s.NowMs) * time.Millisecond
		if have < need {
			return fmt.Errorf("%w: %s of presence left, the test needs %s (warm-up %s + run %s + %s reserve); touch at the station and start again",
				ErrPresence, have.Round(time.Second), need, cfg.Warmup, cfg.Duration, presenceReserve)
		}
		o.presenceOK = true
	}
	return nil
}

// changeCall asks for the call, waits until 75auto confirms it, and puts the
// antenna switch on the port: at once (timed false), or (timed true) at once when
// the call is confirmed early enough in a receive slot, else at the next +13.5 s
// of an even slot.
func (o *orch) changeCall(ctx context.Context, call, port string, timed bool) error {
	failures, busy := 0, 0
	for {
		reqAt := o.now()
		_, err := o.send(ctx, autoop.ActMyCal, autoop.MyCallValue{Call: call, Port: port})
		o.st.Record(session.Event{Kind: session.KindCallReq, Call: &session.CallEvent{Call: call, Port: port}})
		if err != nil {
			switch {
			case autoop.IsRefused(err, autoop.ReasonBusy) && busy < 5:
				busy++
				if err := o.sleep(ctx, 2*time.Second); err != nil {
					return err
				}
				continue
			case errors.Is(err, autoop.ErrNoAnswer):
				if d := o.d.Auto.Snapshot().DownFor(o.now()); d > 0 {
					return fmt.Errorf("my_call %s: no answer: %w", call, ErrAutoOpOffline)
				}
				failures++
				if failures >= 2 {
					return fmt.Errorf("my_call %s: %w", call, ErrCallFailed)
				}
				continue
			case isPublishError(err):
				// The broker link is down: the supervisor aborts after 60 s.
				if err := o.sleep(ctx, 2*time.Second); err != nil {
					return err
				}
				continue
			default:
				return fmt.Errorf("my_call %s: %w", call, err)
			}
		}
		redo, err := o.awaitCall(ctx, call, reqAt, &failures)
		if err != nil {
			return err
		}
		if redo {
			continue
		}
		break
	}
	if port == "" {
		return nil
	}
	if timed && !o.switchNowFits() {
		if err := o.waitNextLate(ctx); err != nil {
			return err
		}
	}
	o.switchAt = o.now()
	return o.settle(ctx, port)
}

// GridShift is the number of slots by which the block grid moves when the antenna
// switch of a block goes out in slot sw instead of in the request slot req (odd).
// Every block gets the same number of CQ slots (N/2). The reference is the switch
// in the request slot, the normal case live: the first CQ of the new block is then
// in slot req+1. A switch at +13.5 s of the guard slot (sw = req+1, 75auto confirmed
// the call late in the request slot) gives 2, because that block loses its CQ in
// the guard slot. A switch in a later odd slot sw puts the first CQ in sw+1, a
// switch at +13.5 s of an even slot sw puts it in sw+2. The shift is that delay,
// rounded up to an even number of slots, so the TX slots stay even. Without the
// shift, a QSO that defers the call change takes its time from the next block
// (that block starts late but ends on the old grid).
func GridShift(req, sw int64) int64 {
	d := sw - req
	if d <= 0 {
		return 0
	}
	if d%2 != 0 {
		d++
	}
	return d
}

// shifted is the plan of slot p.Slot on the block grid moved by o.shift slots.
// Block is the index on the moved grid; the hook does not use it.
func (o *orch) shifted(p run.Plan) run.Plan {
	if o.shift == 0 {
		return p
	}
	d := time.Duration(o.shift) * run.SlotSeconds * time.Second
	q := run.PlanBoundary(p.Slot.Add(-d), o.cfg.Block)
	q.Slot, q.Late = p.Slot, p.Late
	q.Boundary = q.Boundary.Add(d)
	return q
}

// switchLead is the time that the switch needs before the next slot starts: the
// settle check (3 s) and a margin. 75auto halts the CQ run 1 s before the next own
// slot when the switch is not at the port of the call by then.
const switchLead = 4 * time.Second

// switchNowFits reports whether the switch can move at once, after the call is
// confirmed: in an odd (receive) slot, with switchLead left before the next slot.
// 75auto changes the call in a CQ run without a halt, so the next CQ goes out
// with the new call; the antenna must be on the new port before that CQ. Only
// that receive slot loses its decodes (antenna changed inside the slot).
func (o *orch) switchNowFits() bool { return SwitchNowFits(o.now()) }

// SwitchNowFits is switchNowFits at the time now.
func SwitchNowFits(now time.Time) bool {
	s := run.SlotStart(now)
	if run.SlotIndex(s)%2 == 0 {
		return false
	}
	return s.Add(run.SlotSeconds*time.Second).Sub(now) >= switchLead
}

// awaitCall waits for the call change to be done. It returns true when the change
// failed and should be asked again.
func (o *orch) awaitCall(ctx context.Context, call string, reqAt time.Time, failures *int) (bool, error) {
	reqMs := reqAt.UnixMilli()
	var deferSince time.Time
	for {
		if err := o.sleep(ctx, pollStep); err != nil {
			return false, err
		}
		s := o.d.Auto.Snapshot().State.Station
		cc := s.CallChange
		now := o.now()
		if cc == nil || !strings.EqualFold(cc.Call, call) || cc.AtMs < reqMs-1500 {
			if now.Sub(reqAt) > 20*time.Second {
				return false, fmt.Errorf("my_call %s: no call_change in /state after 20 s", call)
			}
			continue
		}
		switch cc.State {
		case autoop.CallDone:
			if strings.EqualFold(s.DeCall, call) {
				return false, nil
			}
		case autoop.CallFailed:
			*failures++
			o.note("call change to %s failed: %s", call, cc.Reason)
			if *failures >= 2 {
				return false, fmt.Errorf("my_call %s: %w", call, ErrCallFailed)
			}
			return true, nil
		case autoop.CallDeferred:
			if deferSince.IsZero() {
				deferSince = now
				o.note("call change to %s deferred: %s", call, cc.Reason)
			}
		}
		limit := reqAt
		if !deferSince.IsZero() {
			limit = deferSince
		}
		if now.Sub(limit) > callDeferLimit {
			return false, fmt.Errorf("my_call %s (%s): %w", call, cc.State, ErrCallDeferred)
		}
	}
}

// waitNextLate sleeps until second 13.5 of the next even slot: the guard slot b-2
// when the call change is done in time. A late change waits for the next even
// slot: 75auto holds every CQ until the switch is at the port, so that slot has no
// TX either, and the antenna never changes right before an even (TX) slot without
// an odd receive slot on the new antenna in between.
func (o *orch) waitNextLate(ctx context.Context) error {
	now := o.now()
	return o.sleep(ctx, NextEvenLate(now).Sub(now))
}

// NextEvenLate is the first second 13.5 of an even slot after t.
func NextEvenLate(t time.Time) time.Time {
	s := run.SlotStart(t)
	if run.SlotIndex(s)%2 != 0 {
		s = s.Add(-run.SlotSeconds * time.Second)
	}
	at := s.Add(run.LateOffset)
	for !at.After(t) {
		at = at.Add(2 * run.SlotSeconds * time.Second)
	}
	return at
}

// settle sends the choice and checks that ant-switch follows within 3 s; one retry.
func (o *orch) settle(ctx context.Context, port string) error {
	for attempt := 0; attempt < 2; attempt++ {
		if err := o.st.Choose(ctx, port); err != nil {
			return fmt.Errorf("choose %s: %w", port, err)
		}
		ok, err := o.waitUntil(ctx, switchSettle, func() bool { return o.st.Snap().Port == port })
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
		o.note("antenna switch did not follow to %s, retrying", port)
	}
	return fmt.Errorf("%w: %s not selected after a retry (ant-switch shows %s)", ErrSwitch, port, o.st.Snap().Port)
}

// firstTX waits for the first own transmission: even slot, on call A.
func (o *orch) firstTX(ctx context.Context, call string) error {
	since := o.startMs
	var first *autoop.TxLine
	ok, err := o.waitUntil(ctx, o.cfg.Warmup+time.Minute, func() bool {
		for _, l := range o.d.Auto.Snapshot().State.TxLines {
			if l.PeriodStartMs >= since {
				c := l
				first = &c
				return true
			}
		}
		return false
	})
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w: none within the warm-up of %s", ErrNoTX, o.cfg.Warmup)
	}
	if (first.PeriodStartMs/1000/run.SlotSeconds)%2 != 0 {
		return fmt.Errorf("%w (period %s)", ErrOddTX, time.UnixMilli(first.PeriodStartMs).UTC().Format("15:04:05"))
	}
	if !hasWord(first.Text, call) {
		return fmt.Errorf("first transmission %w: %q", ErrFirstCall, first.Text)
	}
	o.note("first transmission %q in an even slot", first.Text)
	// the rest of the warm-up
	left := o.startAt.Add(o.cfg.Warmup).Sub(o.now())
	if left > 0 {
		return o.sleep(ctx, left)
	}
	return nil
}

func hasWord(text, w string) bool {
	for _, f := range strings.Fields(text) {
		if strings.EqualFold(f, w) {
			return true
		}
	}
	return false
}

// alignToBoundary sleeps until a slot that is a multiple of the block length, at
// least two slots ahead, and fixes block 0 there.
func (o *orch) alignToBoundary(ctx context.Context, n int64) error {
	idx := run.SlotIndex(o.now()) + 2
	if r := idx % n; r != 0 {
		idx += n - r
	}
	o.k0 = idx / n
	at := time.Unix(idx*run.SlotSeconds, 0)
	if err := o.sleep(ctx, at.Sub(o.now())); err != nil {
		return err
	}
	o.curJ = 0
	o.loopStart = o.now()
	o.endAt = o.loopStart.Add(o.cfg.Duration)
	if o.st != nil {
		// The warm-up and this wait run on antenna A with call A; without this
		// mark the export would count them as part of block 0.
		o.st.Record(session.Event{T: at, Kind: session.KindBlock0})
	}
	o.note("block 0 starts at %s", at.UTC().Format("15:04:05"))
	return nil
}

// boundary is the Boundary hook: it acts at +2.0 s of the b-3 slot (the call change
// protocol, blocking until the antenna is on its port) and, without 75auto, at +13.5 s of
// the b-1 slot (the plain antenna switch).
func (o *orch) boundary(ctx context.Context, st *run.Station, p run.Plan) error {
	p = o.shifted(p)
	if o.endAt.IsZero() || o.now().Add(3*run.SlotSeconds*time.Second).After(o.endAt) {
		return nil // too close to the end for another block
	}
	// After a grid shift the request slots no longer line up with the end: a block
	// that cannot get its full length before the end is not started, so the last
	// block is never short (the current block runs on to the end instead). p.Slot is
	// the request slot b-3, so the new block fills slots p+3 .. p+3+Block-1.
	if !o.cfg.NoAutoop && run.SlotIndex(p.Slot)+3+int64(o.cfg.Block) > run.SlotIndex(o.endAt) {
		return nil
	}
	if o.cfg.NoAutoop {
		if p.Phase == run.PhaseReceive && p.Late {
			j := o.curJ + 1
			_, port := o.assign(j)
			if err := o.settle(ctx, port); err != nil {
				return err
			}
			o.curJ = j
			o.out.Blocks++
		}
		return nil
	}
	if p.Phase != run.PhaseRequest || p.Late || run.SlotIndex(p.Slot) < o.minReq {
		return nil
	}
	j := o.curJ + 1
	call, port := o.assign(j)
	o.note("block %d: call %s, port %s", j, call, port)
	if err := o.changeCall(ctx, call, port, true); err != nil {
		return err
	}
	o.curJ = j
	o.out.Blocks++
	req := run.SlotIndex(p.Slot)
	d := GridShift(req, run.SlotIndex(o.switchAt))
	o.shift += d
	if d > 2 { // more than the guard slot: a deferred call change
		o.note("block %d: antenna switch %d slots late, the later blocks move by %d slots", j, d, d)
	}
	// The grid moved by d, so its first request slot after this one would come
	// right after the switch. The next block change is one full block later.
	o.minReq = req + int64(o.cfg.Block) + d
	return nil
}
