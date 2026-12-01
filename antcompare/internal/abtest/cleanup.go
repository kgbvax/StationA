package abtest

import (
	"context"
	"errors"
	"strings"
	"time"

	"antcompare/internal/autoop"
	"antcompare/internal/run"
)

// cleanup is the OnEnd hook. It runs after a normal end, an error, a cancelled
// context and a panic, and it does not stop at the first failure:
//
//  1. my_call(primary) and wait up to 30 s for the primary call to be active;
//  2. end_session, with 2 retries, and stop as the last resort;
//  3. confirm that the DE call is the primary call.
//
// run.Run restores the antenna afterwards, once the radio receives.
func (o *orch) cleanup(ctx context.Context, st *run.Station, cause error) {
	o.st = st
	o.ending = true
	if cause != nil {
		o.log.Error("test ended early", "err", cause)
		o.note("test ended early: %v", cause)
	}
	if o.cfg.NoAutoop || !(o.started || o.maybe) {
		return
	}
	o.tracking = true
	primary := o.primary
	if primary == "" {
		primary = strings.ToUpper(o.cfg.Primary)
		if primary == "" {
			primary = strings.ToUpper(o.cfg.CallA)
		}
		o.note("primary call not confirmed, using %s", primary)
	}
	step := func(s string) { o.out.Cleanup = append(o.out.Cleanup, s) }

	if o.started {
		step("my_call " + primary)
		reqAt := o.now()
		_, err := o.cleanupSend(ctx, autoop.ActMyCal, autoop.MyCallValue{Call: primary})
		// busy: a call change halts TX or waits for its echo (at most about 5 s);
		// ask again after it.
		for i := 0; i < 5 && autoop.IsRefused(err, autoop.ReasonBusy); i++ {
			_ = o.clk.Sleep(ctx, 2*time.Second)
			reqAt = o.now()
			_, err = o.cleanupSend(ctx, autoop.ActMyCal, autoop.MyCallValue{Call: primary})
		}
		switch {
		case err != nil:
			o.note("cleanup: my_call %s: %v", primary, err)
		default:
			ok := o.waitFree(ctx, cleanupCallWait, func() bool {
				s := o.d.Auto.Snapshot().State.Station
				cc := s.CallChange
				return cc != nil && strings.EqualFold(cc.Call, primary) && cc.State == autoop.CallDone &&
					cc.AtMs >= reqAt.UnixMilli()-1500 && strings.EqualFold(s.DeCall, primary)
			})
			if !ok {
				o.note("cleanup: the call %s was not confirmed within %s", primary, cleanupCallWait)
			}
		}
	}

	ended := false
	for i := 0; i < 3 && !ended; i++ {
		step("end_session")
		_, err := o.cleanupSend(ctx, autoop.ActEnd, nil)
		switch {
		case err == nil, autoop.IsRefused(err, autoop.ReasonNoSession):
			ended = true
		default:
			o.note("cleanup: end_session attempt %d: %v", i+1, err)
			_ = o.clk.Sleep(ctx, time.Second)
		}
	}
	if !ended && o.started {
		step("stop")
		if _, err := o.cleanupSend(ctx, autoop.ActStop, nil); err != nil && !errors.Is(err, autoop.ErrNoAnswer) {
			o.note("cleanup: stop: %v", err)
		} else if err != nil {
			o.note("cleanup: stop got no answer")
		}
	}

	if o.started {
		ok := o.waitFree(ctx, cleanupDEConfirm, func() bool {
			s := o.d.Auto.Snapshot().State.Station
			return strings.EqualFold(s.DeCall, primary) || s.DeCall == ""
		})
		if ok {
			o.note("cleanup done: DE call is %s", primary)
		} else {
			o.note("cleanup: the DE call is %q, not %s: check WSJT-X", o.d.Auto.Snapshot().State.Station.DeCall, primary)
		}
	}
}

// cleanupSend is send with a patient retry when the command cannot be published at
// all (the broker link is down): the cleanup is worth waiting a minute for.
func (o *orch) cleanupSend(ctx context.Context, action string, value any) (autoop.CmdResult, error) {
	for i := 0; ; i++ {
		r, err := o.send(ctx, action, value)
		var pe *autoop.PublishError
		if !errors.As(err, &pe) || i >= 12 {
			return r, err
		}
		o.log.Warn("cleanup: cannot publish, waiting", "action", action, "err", err)
		_ = o.clk.Sleep(ctx, 5*time.Second)
	}
}
