package abtest

import (
	"context"
	"fmt"
	"strings"
	"time"

	"antcompare/internal/autoop"
	"antcompare/internal/run"
	"antcompare/internal/session"
)

// record writes the changes in the auto-op state to the session: liveness, command
// results, the active call, the call-change states, transmitted periods and halts.
// It runs only while tracking (from the start_session command on), and it notes the
// violations the supervisor aborts on.
func (o *orch) record(snap autoop.Snap) {
	if !o.tracking || o.st == nil || !snap.HaveState {
		return
	}
	now := o.now()
	s := snap.State
	rec := func(e session.Event) { e.T = now; o.st.Record(e) }

	online := snap.Status == "online"
	key := fmt.Sprintf("%t|%s|%t|%t|%d|%d", online, s.Session.State, s.Latched, s.Station.CanSetCall,
		s.PresenceEndMs, s.Session.EndsAtMs)
	if key != o.prevAuto {
		o.prevAuto = key
		rec(session.Event{Kind: session.KindAutoOp, AutoOp: &session.AutoOpEvent{
			Online: online, Session: s.Session.State, Latched: s.Latched, DeCall: s.Station.DeCall,
			CanSetCall: s.Station.CanSetCall, PresenceEndMs: s.PresenceEndMs, EndsAtMs: s.Session.EndsAtMs}})
	}
	if lc := s.Remote.LastCmd; lc != nil && lc.CmdID != o.prevCmdID {
		o.prevCmdID = lc.CmdID
		rec(session.Event{Kind: session.KindCmdResult, Cmd: &session.CmdEvent{CmdID: lc.CmdID, Action: lc.Action,
			Result: lc.Result, Reason: lc.Reason}})
	}

	// The active call, with the port that was requested for it once the change is
	// done. While a new change is under way the active call and port stay as they were.
	de, cc := s.Station.DeCall, s.Station.CallChange
	if de != "" {
		port := o.prevPort
		if de != o.prevDE {
			port = ""
		}
		if cc != nil && cc.State == autoop.CallDone && strings.EqualFold(cc.Call, de) {
			port = cc.Port
		}
		if de != o.prevDE || port != o.prevPort {
			o.prevDE, o.prevPort = de, port
			rec(session.Event{Kind: session.KindCall, Call: &session.CallEvent{Call: de, Port: port, State: session.CallActive}})
		}
	}
	if cc != nil {
		if k := cc.Call + "|" + cc.Port + "|" + cc.State + "|" + cc.Reason; k != o.prevCC {
			o.prevCC = k
			rec(session.Event{Kind: session.KindCall, Call: &session.CallEvent{Call: cc.Call, Port: cc.Port, State: cc.State, Reason: cc.Reason}})
		}
	}

	for _, l := range s.TxLines {
		if l.PeriodStartMs < o.startMs-int64(run.SlotSeconds*1000) || o.seenTx[l.PeriodStartMs] {
			continue
		}
		o.seenTx[l.PeriodStartMs] = true
		o.lastTXAt = now
		rec(session.Event{Kind: session.KindTxLine, TxLine: &session.TxLineEvent{PeriodStartMs: l.PeriodStartMs, Text: l.Text}})
		if (l.PeriodStartMs/1000/run.SlotSeconds)%2 != 0 && o.pendingErr == nil && !o.cfg.NoAutoop {
			o.pendingErr = fmt.Errorf("%w (period %s)", ErrOddTX, time.UnixMilli(l.PeriodStartMs).UTC().Format("15:04:05"))
		}
	}

	// A log line keeps its id while its result changes (sent, then took-effect) and
	// time_ms follows the latest change, so a halt is keyed by its id: recorded on
	// each change of the result, counted once.
	for _, l := range s.Log {
		if l.Action != "halt" && l.Action != "end-tx" {
			continue
		}
		if l.TimeMs < o.startMs-5000 {
			continue
		}
		if prev, ok := o.haltRes[l.ID]; ok && prev == l.Result {
			continue
		}
		o.haltRes[l.ID] = l.Result
		rec(session.Event{Kind: session.KindHalt, Halt: &session.HaltEvent{ID: l.ID, Action: l.Action, Cause: l.Cause,
			Reason: l.Reason}})
		if (l.Result != "sent" && l.Result != "took-effect") || o.haltCounted[l.ID] {
			continue
		}
		o.haltCounted[l.ID] = true
		switch l.Cause {
		case "call", "":
		case "antenna":
			o.antHalts++
			if o.antHalts >= maxAntennaHalts && o.pendingErr == nil {
				o.pendingErr = fmt.Errorf("%w (%d antenna halts)", ErrAntennaHalts, o.antHalts)
			}
		case "stop":
			// the latch follows; supervise reports it
		default:
			if o.pendingErr == nil {
				o.pendingErr = fmt.Errorf("%w: %s", ErrSafetyHalt, l.Cause)
			}
		}
	}
}

// supervise records the state and returns the reason to abort, if there is one.
func (o *orch) supervise(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	now := o.now()
	var snap autoop.Snap
	if !o.cfg.NoAutoop {
		snap = o.d.Auto.Snapshot()
		o.record(snap)
	}
	if o.pendingErr != nil {
		return o.pendingErr
	}
	if o.st == nil {
		return nil
	}
	ss := o.st.Snap()

	// broker link
	if !ss.Connected {
		if o.brokerDown.IsZero() {
			o.brokerDown = now
			o.log.Warn("broker link lost")
		}
		if now.Sub(o.brokerDown) > brokerLostLimit {
			return fmt.Errorf("%w (since %s)", ErrBrokerLost, o.brokerDown.UTC().Format("15:04:05"))
		}
	} else if !o.brokerDown.IsZero() {
		o.log.Info("broker link back", "after", now.Sub(o.brokerDown).Round(time.Second))
		o.brokerDown = time.Time{}
		o.graceUntil = now.Add(reconnectGrace)
	}

	// the radio on the test band
	if ss.Band != o.cfg.Band || !ss.RadioOK {
		if o.bandOff.IsZero() {
			o.bandOff = now
		}
		if now.Sub(o.bandOff) > bandLimit {
			return fmt.Errorf("%w (band %q, online %t)", ErrBand, ss.Band, ss.RadioOK)
		}
	} else {
		o.bandOff = time.Time{}
	}
	if o.cfg.NoAutoop || !o.tracking {
		return nil
	}

	// auto-op
	if ss.Connected && now.After(o.graceUntil) {
		if d := snap.DownFor(now); d > autoOpDownLimit {
			return fmt.Errorf("%w (%s)", ErrAutoOpOffline, d.Round(time.Second))
		}
	}
	if snap.HaveState {
		if snap.State.Latched {
			return fmt.Errorf("%w (stop_reason in /state)", ErrLatched)
		}
		if o.started && snap.State.Session.State == autoop.SessionRunning {
			o.sawRunning = true
		}
		if o.started && o.sawRunning && snap.State.Session.State == autoop.SessionEnded && !o.ending {
			return ErrSessionEnded
		}
		// The run never outlasts the operator presence: stop while there is still
		// time for the cleanup. antcompare never extends the presence itself.
		if o.presenceOK && o.cfg.Mode == "auto" {
			left := time.Duration(snap.State.PresenceEndMs-snap.State.NowMs)*time.Millisecond - now.Sub(snap.StateAt)
			if snap.State.PresenceEndMs == 0 || left < presenceStop {
				return fmt.Errorf("%w: %s of presence left; the test stops before it ends", ErrPresence, left.Round(time.Second))
			}
		}
	}
	// odd transmission seen on the radio (the first one in an odd slot)
	if !ss.TXStart.IsZero() && ss.TXStart.After(o.startAt) && run.SlotIndex(ss.TXStart.Add(2*time.Second))%2 != 0 {
		return fmt.Errorf("%w (PTT at %s)", ErrOddTX, ss.TXStart.UTC().Format("15:04:05"))
	}
	if o.warm && o.cfg.Mode == "auto" && now.Sub(o.lastTXAt) > noTXLimit {
		return fmt.Errorf("%w for %s", ErrNoTX, now.Sub(o.lastTXAt).Round(time.Second))
	}
	return nil
}
