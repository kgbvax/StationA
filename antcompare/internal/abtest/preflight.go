package abtest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"antcompare/internal/autoop"
)

// preflight checks everything it can without a side effect: it sends nothing to
// 75auto and nothing to the station. A failed check lists every problem it found.
func (o *orch) preflight(ctx context.Context) error {
	var fails []string
	check := func(ok bool, name, detail string) {
		mark := "ok  "
		if !ok {
			mark = "FAIL"
			fails = append(fails, name+": "+detail)
		}
		fmt.Fprintf(o.d.Out, "%s %s", mark, name)
		if !ok && detail != "" {
			fmt.Fprintf(o.d.Out, " (%s)", detail)
		}
		fmt.Fprintln(o.d.Out)
	}

	if o.cfg.Wake != nil && o.d.Auto.Snapshot().Status != "online" {
		o.log.Info("auto-op is offline, waking the shack PC")
		if err := o.cfg.Wake(ctx); err != nil {
			o.log.Warn("wake failed", "err", err)
		}
		o.waitFree(ctx, 4*time.Minute, func() bool { return o.d.Auto.Snapshot().Status == "online" })
	}
	// Without a session 75auto sends /beat every 10 s, but a /state publish counts
	// as a beat, so two /beat messages can be 20 s apart; wait for a fresh one.
	o.waitFree(ctx, 25*time.Second, func() bool {
		s := o.d.Auto.Snapshot()
		return s.Status != "" && s.HaveBeat && s.HaveState && s.HaveMeta && o.now().Sub(s.BeatAt) < 8*time.Second
	})
	if err := ctx.Err(); err != nil {
		return err
	}
	s := o.d.Auto.Snapshot()
	now := o.now()

	if k, ok := o.d.Auto.(interface{ HasKey() bool }); ok {
		check(k.HasKey(), "signing key", "no key loaded")
	}
	check(s.Status == "online", "auto-op online", fmt.Sprintf("/status is %q", s.Status))
	check(s.HaveMeta && s.Meta.Capabilities.Commands == "operate" && s.Meta.Capabilities.Signed, "commands=operate, signed",
		fmt.Sprintf("meta commands=%q signed=%t", s.Meta.Capabilities.Commands, s.Meta.Capabilities.Signed))
	check(s.HaveBeat && now.Sub(s.LiveAt) < 25*time.Second, "fresh /beat", "no /beat or live /state in the last 25 s")
	if s.HaveBeat {
		running := s.HaveState && s.State.Session.State == autoop.SessionRunning
		skew, precise, ok := s.Beat.Skew(s.BeatAt, running)
		switch {
		case !ok:
			check(false, "clock skew", fmt.Sprintf("/beat has no usable time (ts %q)", s.Beat.TS))
		case precise:
			check(skew.Abs() <= time.Second, "clock skew", fmt.Sprintf("auto-op clock is %s off, the limit is 1 s", skew.Round(time.Millisecond)))
		default:
			// Whole seconds only: in step is -1 s .. 0 s; allow one more second each way.
			check(skew >= -2*time.Second && skew <= time.Second, "clock skew (whole seconds; exact check after the start)",
				fmt.Sprintf("auto-op clock is about %s off, the limit is 1 s", skew.Round(time.Second)))
		}
	}
	if s.HaveState {
		st := s.State.Session.State
		check(st != autoop.SessionRunning && st != autoop.SessionConnecting, "no session open",
			fmt.Sprintf("a session is %s (%s, %s): end it first, antcompare never ends an operator's session",
				st, s.State.Session.RuleSet, s.State.Session.Mode))
		if rs := s.State.Start.RuleSets; len(rs) > 0 {
			check(slices.Contains(rs, o.cfg.RuleSet), "rule set "+o.cfg.RuleSet, "not in "+strings.Join(rs, ", "))
		}
	} else {
		check(false, "auto-op /state", "no /state received")
	}
	fmt.Fprintln(o.d.Out, "ok   set-my-call is checked when the session runs (can_set_call)")
	if o.d.Fetch != nil {
		pctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		err := o.d.Fetch.Ping(pctx)
		cancel()
		d := ""
		if err != nil {
			d = err.Error()
		}
		check(err == nil, "horstreporter reachable", d)
	}
	if len(fails) > 0 {
		return errors.New("preflight failed: " + strings.Join(fails, "; "))
	}
	return nil
}
