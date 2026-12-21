package abtest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"antcompare/internal/autoop"
	"antcompare/internal/export"
	"antcompare/internal/session"
)

func TestHappyPath(t *testing.T) {
	h := newHarness(t, autoop.FakeOptions{}, nil)
	out, err := h.run()
	if err != nil {
		t.Fatalf("test: %v\nfake: %s", err, h.fake.Describe())
	}
	if !out.Started || out.Primary != "DL9ET" || out.Blocks < 8 { // 20 min of 6+2-slot blocks (the fake confirms late)
		t.Fatalf("outcome %+v", out)
	}
	if st := kinds(h.events(), session.KindStart); len(st) != 1 || st[0].Primary != "DL9ET" {
		t.Errorf("start event %+v: the configured call must be recorded", st)
	}
	if b0 := kinds(h.events(), session.KindBlock0); len(b0) != 1 || b0[0].T.Unix()%15 != 0 || !b0[0].T.Equal(h.block0Start().Truncate(15*time.Second)) {
		t.Errorf("block0 events %+v: want one at the slot of the block 0 note", b0)
	}
	h.assertSafe(true, "DL9ET")
	acts := actions(h.sent())
	if acts[0] != "start_session" {
		t.Fatalf("first command %v", acts[0])
	}
	if got := string(h.sent()[0].Value); !strings.HasPrefix(got, `{"rule_set":"antcompare.gess","mode":"auto","max_s":`) {
		t.Errorf("start value %s", got)
	}
	v := h.fake.View()
	h.settleFake()
	v = h.fake.View()
	if v.DeCall != "DL9ET" || v.Session != autoop.SessionEnded || v.Selected != "port3" || v.Choice != "port3" || v.BadSig != 0 {
		t.Errorf("end state %+v", v)
	}

	evs := h.events()
	// Every transmission is in an even slot, and none in a slot in which the antenna
	// switch moved (a guard slot). The block grid moves after a late switch, so the
	// guard slots are found from the switch commands, not from the slot index.
	switched := map[int64]bool{}
	for _, e := range kinds(evs, session.KindCmd) {
		switched[e.T.Unix()/15] = true
	}
	for _, e := range kinds(evs, session.KindTxLine) {
		idx := e.TxLine.PeriodStartMs / 1000 / 15
		if idx%2 != 0 || switched[idx] {
			t.Errorf("tx in slot %d (odd or a switch slot)", idx)
		}
	}
	// The call changes before the antenna: for every port change, the call that was
	// active just before it is the call of the new port.
	want := map[string]string{"port3": "DL9ET/A", "port6": "DL9ET/B"}
	var active string
	changes := 0
	for _, e := range evs {
		switch e.Kind {
		case session.KindCall:
			if e.Call.State == session.CallActive {
				active = e.Call.Call
			}
		case session.KindPort:
			if e.Port == "port3" && changes == 0 {
				continue // the initial state
			}
			if active == "DL9ET" && e.Port == "port3" {
				continue // the restore after the cleanup went back to the primary call
			}
			changes++
			if want[e.Port] != active {
				t.Errorf("port %s switched while the call was %s", e.Port, active)
			}
		}
	}
	if changes < 8 {
		t.Errorf("only %d antenna changes", changes)
	}
	h.assertSwitchTimes()
	if len(kinds(evs, session.KindCallReq)) < 10 || len(kinds(evs, session.KindCmdResult)) == 0 || len(kinds(evs, session.KindAutoOp)) == 0 {
		t.Errorf("events: call_req %d cmd_result %d autoop %d", len(kinds(evs, session.KindCallReq)),
			len(kinds(evs, session.KindCmdResult)), len(kinds(evs, session.KindAutoOp)))
	}
	if len(kinds(evs, session.KindPower)) != 1 {
		t.Errorf("power events %d", len(kinds(evs, session.KindPower)))
	}
	st := export.NewTimeline(evs)
	if st.CallA != "DL9ET/A" || st.CallB != "DL9ET/B" || !st.HasCalls() {
		t.Errorf("timeline calls %q %q", st.CallA, st.CallB)
	}
	if !strings.Contains(h.out.String(), "ok   set-my-call") {
		t.Errorf("preflight output:\n%s", h.out.String())
	}
}

func TestPreflightOnlySendsNothing(t *testing.T) {
	h := newHarness(t, autoop.FakeOptions{}, func(c *Config) { c.PreflightOnly = true })
	out, err := h.run()
	if err != nil || !out.Preflown {
		t.Fatalf("%v %+v", err, out)
	}
	if len(h.sent()) != 0 || len(h.fake.Commands()) != 0 {
		t.Errorf("preflight published %v", actions(h.sent()))
	}
	if n := len(h.events()); n != 0 {
		t.Errorf("preflight wrote %d events", n)
	}
}

// Without a session 75auto keeps now_ms of /beat at its last view update, so a
// stale now_ms must not fail the preflight; the exact check runs after the start.
func TestIdleBeatWithStaleNowMs(t *testing.T) {
	h := newHarness(t, autoop.FakeOptions{IdleNowMs: 1}, func(c *Config) { c.PreflightOnly = true })
	if _, err := h.run(); err != nil {
		t.Fatalf("preflight: %v\n%s", err, h.out.String())
	}
	if !strings.Contains(h.out.String(), "ok   clock skew (whole seconds") {
		t.Errorf("preflight output:\n%s", h.out.String())
	}
}

// A clock that is off by less than the whole-second check can see passes the
// preflight; the exact check after the start stops the test and cleans up.
func TestExactSkewAfterStart(t *testing.T) {
	h := newHarness(t, autoop.FakeOptions{SkewMs: 1500, IdleNowMs: 1}, nil)
	_, err := h.run()
	if !errors.Is(err, ErrClockSkew) {
		t.Fatalf("error %v", err)
	}
	h.assertSafe(true, "DL9ET")
}

// The live 75auto answered start_session while its retained /state still said
// "ended"; that must not end the test.
func TestStaleEndedStateAfterStart(t *testing.T) {
	h := newHarness(t, autoop.FakeOptions{StaleEndedOnStart: true}, func(c *Config) { c.Duration = 6 * time.Minute })
	out, err := h.run()
	if err != nil {
		t.Fatalf("%v\n%s", err, h.fake.Describe())
	}
	if out.Blocks < 2 {
		t.Errorf("blocks %d", out.Blocks)
	}
	h.assertSafe(true, "DL9ET")
}

func TestPreflightRefuses(t *testing.T) {
	cases := []struct {
		name string
		fo   autoop.FakeOptions
		mut  func(*Config)
		want string
	}{
		{"session open", autoop.FakeOptions{SessionOpen: true}, nil, "no session open"},
		{"unknown rule set", autoop.FakeOptions{}, func(c *Config) { c.RuleSet = "nope.gess" }, "rule set nope.gess"},
		{"clock skew", autoop.FakeOptions{SkewMs: 5000}, nil, "clock skew"},
		{"no beat", autoop.FakeOptions{NoBeat: true}, nil, "fresh /beat"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t, c.fo, c.mut)
			out, err := h.run()
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error %v, want %q", err, c.want)
			}
			if out.Started || len(h.sent()) != 0 {
				t.Errorf("something was sent: %v", actions(h.sent()))
			}
			h.assertSafe(false, "")
		})
	}
}

func TestStartRefused(t *testing.T) {
	h := newHarness(t, autoop.FakeOptions{StartRefuse: "busy"}, nil)
	out, err := h.run()
	if !autoop.IsRefused(err, "busy") {
		t.Fatalf("error %v", err)
	}
	if out.Started || strings.Join(actions(h.sent()), ",") != "start_session" {
		t.Errorf("sent %v", actions(h.sent()))
	}
	h.assertSafe(false, "")
}

func TestStartNoAnswerEndsTheSessionOnce(t *testing.T) {
	h := newHarness(t, autoop.FakeOptions{NoAnswer: map[string]bool{"start_session": true}}, nil)
	_, err := h.run()
	if !errors.Is(err, autoop.ErrNoAnswer) {
		t.Fatalf("error %v", err)
	}
	if got := strings.Join(actions(h.sent()), ","); got != "start_session,end_session" {
		t.Errorf("sent %s", got)
	}
	h.assertSafe(false, "")
}

// Ctrl-C while antcompare waits for the answer of an executed start_session: the
// session runs, so the cleanup must end it.
func TestCancelWhileStartIsUnansweredEndsTheSession(t *testing.T) {
	h := newHarness(t, autoop.FakeOptions{LoseAnswer: map[string]bool{"start_session": true}}, nil)
	h.clk.OnAdvance(func(time.Time) {
		if len(h.fake.Commands()) > 0 {
			h.cancel()
		}
	})
	_, err := h.run()
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error %v", err)
	}
	if got := strings.Join(actions(h.sent()), ","); got != "start_session,end_session" {
		t.Errorf("sent %s", got)
	}
	if v := h.fake.View(); v.Session != autoop.SessionEnded {
		t.Errorf("end state %+v", v)
	}
}

func TestPresenceTooShort(t *testing.T) {
	h := newHarness(t, autoop.FakeOptions{PresenceS: 600}, nil)
	out, err := h.run()
	if !errors.Is(err, ErrPresence) {
		t.Fatalf("error %v", err)
	}
	if !out.Started {
		t.Fatal("not started")
	}
	h.assertSafe(true, "DL9ET")
	if got := actions(h.sent()); got[len(got)-1] != "end_session" {
		t.Errorf("sent %v", got)
	}
	for _, a := range actions(h.sent()) {
		if strings.HasPrefix(a, "my_call") && a != `my_call {"call":"DL9ET"}` {
			t.Errorf("a call change before the presence check: %s", a)
		}
	}
}

// The presence shrinks during the run: the run stops before it ends and cleans up.
func TestPresenceRunsOutMidRun(t *testing.T) {
	h := newHarness(t, autoop.FakeOptions{PresenceCutAfter: 8 * time.Minute}, nil)
	_, err := h.run()
	if !errors.Is(err, ErrPresence) {
		t.Fatalf("error %v", err)
	}
	h.assertSafe(true, "DL9ET")
	if d := h.clk.Now().Sub(time.Unix(base, 0)); d > 10*time.Minute {
		t.Errorf("stopped only after %s", d)
	}
}

// WSJT-X shows another DE call than call A (wrong -call-a, or an override left from
// an earlier run that the start did not clear): the test does not start blocks, and
// the cleanup sends the configured call back.
func TestDECallIsNotCallA(t *testing.T) {
	// WSJT-X starts on a left-over test call (the cleanup goes back to the
	// primary call DL9ET) or on another call (the cleanup keeps that call).
	for _, c := range []struct{ primary, want string }{{"DL9ET/B", "DL9ET"}, {"DL9ET/A", "DL9ET"}, {"DK0XX", "DK0XX"}} {
		t.Run(c.primary, func(t *testing.T) {
			h := newHarness(t, autoop.FakeOptions{Primary: c.primary, Allowed: []string{"DL9ET", "DL9ET/A", "DL9ET/B", "DK0XX"}}, nil)
			out, err := h.run()
			if !errors.Is(err, ErrFirstCall) {
				t.Fatalf("error %v", err)
			}
			if out.Primary != c.want || out.Blocks != 0 {
				t.Errorf("outcome %+v", out)
			}
			h.assertSafe(true, c.want)
		})
	}
}

func TestNextEvenLate(t *testing.T) {
	even := time.Unix(base, 0) // slot index divisible by 8
	cases := []struct{ from, want time.Duration }{
		{0, 13500 * time.Millisecond},
		{13500 * time.Millisecond, 43500 * time.Millisecond},
		{14 * time.Second, 43500 * time.Millisecond},
		{20 * time.Second, 43500 * time.Millisecond}, // inside the odd slot
		{43 * time.Second, 43500 * time.Millisecond},
	}
	for _, c := range cases {
		if got := NextEvenLate(even.Add(c.from)).Sub(even); got != c.want {
			t.Errorf("from +%v: +%v, want +%v", c.from, got, c.want)
		}
	}
}

func TestNoSetCallCapability(t *testing.T) {
	h := newHarness(t, autoop.FakeOptions{NoSetCall: true}, nil)
	out, err := h.run()
	if !errors.Is(err, ErrNoCapability) {
		t.Fatalf("error %v", err)
	}
	if out.Compared() {
		t.Fatalf("a run that stopped before its first block counts as compared: %+v", out)
	}
	h.assertSafe(true, "DL9ET")
}

// WSJT-X announces set-my-call only with its 15 s heartbeat; 75auto listens
// from the start of the session, so the capability can come 15 s late.
func TestSetCallAnnouncedLate(t *testing.T) {
	h := newHarness(t, autoop.FakeOptions{SetCallAfter: 16 * time.Second}, nil)
	if _, err := h.run(); err != nil {
		t.Fatalf("error %v", err)
	}
	h.assertSafe(true, "DL9ET")
}

// After Test returns the caller closes the session file, but the MQTT
// subscriptions stay until the client disconnects: later snapshots must not
// reach the closed writer.
func TestNoWriteAfterRunEnds(t *testing.T) {
	h := newHarness(t, autoop.FakeOptions{NoSetCall: true}, nil)
	var logBuf bytes.Buffer
	h.deps.Log = slog.New(slog.NewTextHandler(&logBuf, nil))
	if _, err := h.run(); !errors.Is(err, ErrNoCapability) {
		t.Fatalf("error %v", err)
	}
	h.w.Close()
	// Switch the port both ways, so one of them is a change the run would record.
	for _, port := range []string{"port6", "port3"} {
		if err := h.fake.Publish(context.Background(), h.fake.Prefix()+"/antenna-select/cmd",
			[]byte(`{"choose":{"band":"40m","port":"`+port+`"}}`)); err != nil {
			t.Fatal(err)
		}
		_ = h.clk.Sleep(context.Background(), 5*time.Second)
	}
	if strings.Contains(logBuf.String(), "write session") {
		t.Fatalf("event written after the run ended:\n%s", logBuf.String())
	}
}

func TestOddParityAbortsWithTxEven(t *testing.T) {
	h := newHarness(t, autoop.FakeOptions{Odd: true}, nil)
	_, err := h.run()
	if !errors.Is(err, ErrOddTX) || !strings.Contains(err.Error(), "Tx even/1st") {
		t.Fatalf("error %v", err)
	}
	h.assertSafe(true, "DL9ET")
	if v := h.fake.View(); v.DeCall != "DL9ET" || v.Session != autoop.SessionEnded {
		t.Errorf("end state %+v", v)
	}
}

func TestCallDeferredTooLong(t *testing.T) {
	h := newHarness(t, autoop.FakeOptions{DeferAlways: true}, nil)
	_, err := h.run()
	if !errors.Is(err, ErrCallDeferred) {
		t.Fatalf("error %v", err)
	}
	h.assertSafe(true, "DL9ET")
	if !containsNote(h.events(), "deferred") {
		t.Error("no deferral note")
	}
}

func TestCallDeferredThenDone(t *testing.T) {
	// 6 deferrals end in an odd slot, 7 in an even slot (the change is done after
	// second 13.5 of that slot): the switch still waits for second 13.5 of an even slot.
	for _, n := range []int{6, 7} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			h := newHarness(t, autoop.FakeOptions{DeferN: n}, nil)
			out, err := h.run()
			if err != nil {
				t.Fatalf("%v\n%s", err, h.fake.Describe())
			}
			h.assertSafe(true, "DL9ET")
			// A deferred change stretches its block, so there are fewer blocks than without.
			if out.Blocks < 4 || out.Blocks >= 12 {
				t.Errorf("blocks %d", out.Blocks)
			}
			if st := export.NewTimeline(h.events()); st.Quality.Deferred == 0 {
				t.Errorf("no deferral recorded: %+v", st.Quality)
			}
			h.assertSwitchTimes()
			for _, e := range kinds(h.events(), session.KindTxLine) {
				if idx := e.TxLine.PeriodStartMs / 1000 / 15; idx%2 != 0 {
					t.Errorf("tx in odd slot %d", idx)
				}
			}
		})
	}
}

func TestCallFailedTwice(t *testing.T) {
	h := newHarness(t, autoop.FakeOptions{FailEcho: 2}, nil)
	_, err := h.run()
	if !errors.Is(err, ErrCallFailed) {
		t.Fatalf("error %v", err)
	}
	h.assertSafe(true, "DL9ET")
}

func TestCallFailedOnceRetries(t *testing.T) {
	h := newHarness(t, autoop.FakeOptions{FailEcho: 1}, nil)
	if _, err := h.run(); err != nil {
		t.Fatalf("%v\n%s", err, h.fake.Describe())
	}
	h.assertSafe(true, "DL9ET")
	if st := export.NewTimeline(h.events()); st.Quality.Failed != 1 {
		t.Errorf("failed %d", st.Quality.Failed)
	}
}

func TestCallRefused(t *testing.T) {
	h := newHarness(t, autoop.FakeOptions{Allowed: []string{"DL9ET"}}, nil)
	_, err := h.run()
	if !autoop.IsRefused(err, autoop.ReasonNotAllowed) {
		t.Fatalf("error %v", err)
	}
	h.assertSafe(true, "DL9ET")
}

func TestLatchMidRun(t *testing.T) {
	h := newHarness(t, autoop.FakeOptions{LatchAfter: 8 * time.Minute}, nil)
	out, err := h.run()
	if !errors.Is(err, ErrLatched) {
		t.Fatalf("error %v", err)
	}
	if !out.Compared() {
		t.Errorf("a run stopped after several blocks does not count as compared: %+v", out)
	}
	h.assertSafe(true, "DL9ET")
	if v := h.fake.View(); v.Session != autoop.SessionEnded || v.DeCall != "DL9ET" {
		t.Errorf("end state %+v", v)
	}
}

// A stop in the warm-up comes before block 0: only one antenna, nothing to compare.
func TestLatchInWarmUpNotCompared(t *testing.T) {
	h := newHarness(t, autoop.FakeOptions{LatchAfter: 30 * time.Second}, nil)
	out, err := h.run()
	if !errors.Is(err, ErrLatched) {
		t.Fatalf("error %v", err)
	}
	if out.Compared() || out.Blocks != 0 {
		t.Errorf("outcome %+v", out)
	}
	h.assertSafe(true, "DL9ET")
}

func TestAutoOpOffline(t *testing.T) {
	h := newHarness(t, autoop.FakeOptions{OfflineAfter: 8 * time.Minute}, nil)
	start := h.clk.Now()
	_, err := h.run()
	if !errors.Is(err, ErrAutoOpOffline) {
		t.Fatalf("error %v", err)
	}
	h.assertSafe(true, "DL9ET")
	// It aborted about 30 s after the silence began, not at the end of the run.
	if d := h.clk.Now().Sub(start); d > 25*time.Minute {
		t.Errorf("took %s", d)
	}
}

func TestAntennaHaltsAbort(t *testing.T) {
	h := newHarness(t, autoop.FakeOptions{AntennaHalts: 3}, nil)
	_, err := h.run()
	if !errors.Is(err, ErrAntennaHalts) {
		t.Fatalf("error %v", err)
	}
	h.assertSafe(true, "DL9ET")
	if n := len(kinds(h.events(), session.KindHalt)); n < 3 {
		t.Errorf("halt events %d", n)
	}
}

// A halt line keeps its id when its result turns from sent to took-effect (with a
// new time_ms): it counts once, so two antenna halts do not abort the run.
func TestHaltCountsOncePerID(t *testing.T) {
	h := newHarness(t, autoop.FakeOptions{AntennaHalts: 2, HaltTookEffect: true}, nil)
	_, err := h.run()
	if err != nil {
		t.Fatalf("error %v", err)
	}
	h.assertSafe(true, "DL9ET")
	halts := kinds(h.events(), session.KindHalt)
	ids := map[int64]bool{}
	for _, e := range halts {
		if e.Halt.Cause == "antenna" {
			ids[e.Halt.ID] = true
		}
	}
	if len(ids) != 2 {
		t.Errorf("antenna halt ids %v", ids)
	}
}

func TestSwitchNeverSettles(t *testing.T) {
	// The ant-switch follows the first choice (port A, already selected) but then sticks.
	h := newHarness(t, autoop.FakeOptions{SwitchStuck: true}, nil)
	_, err := h.run()
	if !errors.Is(err, ErrSwitch) {
		t.Fatalf("error %v", err)
	}
	h.assertSafe(true, "DL9ET")
}

func TestBrokerLost(t *testing.T) {
	h := newHarness(t, autoop.FakeOptions{}, nil)
	var down time.Time
	h.clk.OnAdvance(func(now time.Time) {
		switch {
		case down.IsZero() && now.Sub(time.Unix(base, 0)) > 6*time.Minute:
			down = now
			h.fake.SetConnected(false)
		case !down.IsZero() && now.Sub(down) > 90*time.Second && !h.fake.Connected():
			h.fake.SetConnected(true)
		}
	})
	_, err := h.run()
	if !errors.Is(err, ErrBrokerLost) {
		t.Fatalf("error %v", err)
	}
	h.assertSafe(true, "DL9ET")
	if v := h.fake.View(); v.Session != autoop.SessionEnded {
		t.Errorf("session %s after the reconnect", v.Session)
	}
}

func TestContextCancelled(t *testing.T) {
	h := newHarness(t, autoop.FakeOptions{}, nil)
	h.clk.OnAdvance(func(now time.Time) {
		if now.Sub(time.Unix(base, 0)) > 9*time.Minute {
			h.cancel()
		}
	})
	_, err := h.run()
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error %v", err)
	}
	h.assertSafe(true, "DL9ET")
	h.settleFake()
	if v := h.fake.View(); v.Session != autoop.SessionEnded || v.DeCall != "DL9ET" || v.Selected != "port3" {
		t.Errorf("end state %+v", v)
	}
}

// Ctrl-C while 75auto halts TX for a call change: it refuses my_call with busy, so
// the cleanup asks again and the primary call still comes back before end_session.
func TestCancelDuringCallHaltRetriesBusy(t *testing.T) {
	h := newHarness(t, autoop.FakeOptions{}, nil)
	h.clk.OnAdvance(func(now time.Time) {
		if now.Sub(time.Unix(base, 0)) > 6*time.Minute && h.fake.View().CCStage == "halting" {
			h.cancel()
		}
	})
	_, err := h.run()
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error %v", err)
	}
	h.assertSafe(true, "DL9ET")
	busy := 0
	for _, e := range kinds(h.events(), session.KindCmdResult) {
		if e.Cmd.Action == "my_call" && e.Cmd.Reason == "busy" {
			busy++
		}
	}
	if busy == 0 {
		t.Errorf("no busy my_call: the scenario did not hit the halt")
	}
	h.settleFake()
	if v := h.fake.View(); v.Session != autoop.SessionEnded || v.DeCall != "DL9ET" {
		t.Errorf("end state %+v", v)
	}
	if !containsNote(h.events(), "cleanup done: DE call is DL9ET") {
		t.Errorf("no cleanup confirmation")
	}
}

func TestPanicStillCleansUp(t *testing.T) {
	h := newHarness(t, autoop.FakeOptions{}, nil)
	done := false
	h.clk.OnAdvance(func(now time.Time) {
		if !done && now.Sub(time.Unix(base, 0)) > 9*time.Minute {
			done = true
			panic("boom")
		}
	})
	_, err := h.run()
	if err == nil || !strings.Contains(err.Error(), "panic: boom") {
		t.Fatalf("error %v", err)
	}
	h.assertSafe(true, "DL9ET")
	h.settleFake()
	if v := h.fake.View(); v.Session != autoop.SessionEnded || v.DeCall != "DL9ET" || v.Selected != "port3" {
		t.Errorf("end state %+v", v)
	}
}

func TestObserveModeSendsNoTX(t *testing.T) {
	h := newHarness(t, autoop.FakeOptions{}, func(c *Config) { c.Mode = "observe"; c.Duration = 10 * time.Minute })
	out, err := h.run()
	if err != nil {
		t.Fatalf("%v\n%s", err, h.fake.Describe())
	}
	h.assertSafe(true, "DL9ET")
	if len(kinds(h.events(), session.KindTxLine)) != 0 || out.Blocks < 3 {
		t.Errorf("tx lines %d blocks %d", len(kinds(h.events(), session.KindTxLine)), out.Blocks)
	}
	if got := string(h.sent()[0].Value); !strings.Contains(got, `"mode":"observe"`) {
		t.Errorf("start value %s", got)
	}
}

func TestNoAutoopSwitchesOnly(t *testing.T) {
	h := newHarness(t, autoop.FakeOptions{}, func(c *Config) { c.NoAutoop = true; c.CallB = ""; c.Duration = 10 * time.Minute })
	out, err := h.run()
	if err != nil {
		t.Fatal(err)
	}
	if len(h.sent()) != 0 || out.Blocks < 3 {
		t.Errorf("sent %v blocks %d", actions(h.sent()), out.Blocks)
	}
	h.settleFake()
	if v := h.fake.View(); v.Selected != "port3" {
		t.Errorf("restore: %+v", v)
	}
}

func TestFixedCallsAndControl(t *testing.T) {
	// Call A always goes with antenna A and call B with antenna B, for every block.
	h := newHarness(t, autoop.FakeOptions{}, nil)
	o := &orch{cfg: h.cfg}
	for j := 0; j < 40; j++ {
		want, wantPort := "DL9ET/A", "port3"
		if j%2 == 1 {
			want, wantPort = "DL9ET/B", "port6"
		}
		if c, p := o.assign(j); c != want || p != wantPort {
			t.Errorf("block %d: %s/%s, want %s/%s", j, c, p, want, wantPort)
		}
	}
	o.cfg.Control = "calls"
	for j, c := range []string{"DL9ET/A", "DL9ET/B", "DL9ET/A", "DL9ET/B"} {
		if got, p := o.assign(j); got != c || p != "port3" {
			t.Errorf("control block %d: %s/%s", j, got, p)
		}
	}
	o.cfg.CallB, o.cfg.Control = "", ""
	if c, p := o.assign(1); c != "DL9ET/A" || p != "port6" {
		t.Errorf("one call: %s/%s", c, p)
	}
}

// The configured call DL9ET is call A and DL9ET/P call B: the test starts on call A
// without a change of the DE call, alternates, and the cleanup ends on DL9ET.
func TestConfiguredCallAsCallA(t *testing.T) {
	h := newHarness(t, autoop.FakeOptions{}, func(c *Config) { c.CallA, c.CallB = "DL9ET", "DL9ET/P" })
	out, err := h.run()
	if err != nil {
		t.Fatalf("test: %v\nfake: %s", err, h.fake.Describe())
	}
	if !out.Compared() || out.Primary != "DL9ET" || out.Blocks < 8 {
		t.Fatalf("outcome %+v", out)
	}
	h.assertSafe(true, "DL9ET")
	want := map[string]string{"port3": "DL9ET", "port6": "DL9ET/P"}
	var active string
	changes := 0
	for _, e := range h.events() {
		switch e.Kind {
		case session.KindCall:
			if e.Call.State == session.CallActive {
				active = e.Call.Call
			}
		case session.KindPort:
			if e.Port == "port3" && changes == 0 {
				continue // the initial state
			}
			changes++
			if want[e.Port] != active {
				t.Errorf("port %s switched while the call was %s", e.Port, active)
			}
		}
	}
	if changes < 8 {
		t.Errorf("only %d antenna changes", changes)
	}
	h.assertSwitchTimes()
	tl := export.NewTimeline(h.events())
	if tl.CallA != "DL9ET" || tl.CallB != "DL9ET/P" || tl.Primary != "DL9ET" || !tl.HasCalls() {
		t.Errorf("timeline %q %q primary %q", tl.CallA, tl.CallB, tl.Primary)
	}
}

func TestControlCallsRun(t *testing.T) {
	h := newHarness(t, autoop.FakeOptions{}, func(c *Config) { c.Control = "calls"; c.Duration = 10 * time.Minute })
	if _, err := h.run(); err != nil {
		t.Fatalf("%v\n%s", err, h.fake.Describe())
	}
	h.assertSafe(true, "DL9ET")
	for _, e := range kinds(h.events(), session.KindPort) {
		if e.Port != "port3" {
			t.Errorf("antenna moved to %s in a control run", e.Port)
		}
	}
	calls := map[string]bool{}
	for _, e := range kinds(h.events(), session.KindCall) {
		if e.Call.State == session.CallActive {
			calls[e.Call.Call] = true
		}
	}
	if !calls["DL9ET/A"] || !calls["DL9ET/B"] {
		t.Errorf("calls %v", calls)
	}
}

func TestConfigValidate(t *testing.T) {
	for _, c := range []Config{
		{Block: 5, CallA: "X", Mode: "auto", Duration: 1},
		{Block: 4, CallA: "X", Mode: "auto", Duration: 1},
		{Block: 8, Mode: "auto", Duration: 1},
		{Block: 8, CallA: "X", Mode: "nope", Duration: 1},
		{Block: 8, CallA: "X", Mode: "auto", Duration: 1, Control: "calls"},
		{Block: 8, CallA: "X", Mode: "auto", Duration: 6 * time.Hour}, // max_s above 6 h
		{Block: 8, CallA: "X", Mode: "auto", Duration: 1, Warmup: -time.Second},
	} {
		if err := c.Validate(); err == nil {
			t.Errorf("accepted %+v", c)
		}
	}
	ok := Config{Block: 8, CallA: "X", CallB: "Y", Mode: "auto", Duration: 1}
	if err := ok.Validate(); err != nil || ok.RuleSet != DefaultRuleSet {
		t.Errorf("%v %q", err, ok.RuleSet)
	}
	// The default test: 3 min + 90 min + 10 min + 2 blocks of 8 slots.
	def := Config{Block: 8, CallA: "X", Mode: "auto", Duration: 90 * time.Minute, Warmup: 3 * time.Minute}
	if err := def.Validate(); err != nil || def.maxS() != 107*60 {
		t.Errorf("default: %v max_s %d", err, def.maxS())
	}
}

func TestWaitUploads(t *testing.T) {
	h := newHarness(t, autoop.FakeOptions{}, nil)
	f := &fakeFetch{n: []int{10, 40, 52, 52, 52}}
	start := h.clk.Now()
	n, err := WaitUploads(h.ctx, h.clk, f, []string{"DL9ET"}, false, start, start, 20*time.Minute, h.deps.Log)
	if err != nil || n != 52 || f.calls != 4 {
		t.Errorf("n=%d calls=%d err=%v", n, f.calls, err)
	}
	if d := h.clk.Now().Sub(start); d != 6*time.Minute {
		t.Errorf("waited %s", d)
	}
	f = &fakeFetch{n: []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}}
	n, _ = WaitUploads(h.ctx, h.clk, f, []string{"DL9ET"}, false, start, start, 6*time.Minute, h.deps.Log)
	if f.calls != 4 || n != 4 {
		t.Errorf("max wait: n=%d calls=%d", n, f.calls)
	}
	if n, _ := WaitUploads(h.ctx, h.clk, f, nil, false, start, start, 0, h.deps.Log); n != 0 {
		t.Error("zero wait fetched")
	}
}

func TestSwitchNowFits(t *testing.T) {
	even := time.Unix(base, 0) // slot index divisible by 8
	for _, c := range []struct {
		from time.Duration
		want bool
	}{
		{2 * time.Second, false},          // even (TX) slot
		{15500 * time.Millisecond, true},  // odd slot, 14.5 s left
		{26 * time.Second, true},          // odd slot, 4 s left
		{26500 * time.Millisecond, false}, // odd slot, 3.5 s left
	} {
		if got := SwitchNowFits(even.Add(c.from)); got != c.want {
			t.Errorf("at +%v: got %v, want %v", c.from, got, c.want)
		}
	}
}

func TestGridShift(t *testing.T) {
	for _, c := range []struct{ req, sw, want int64 }{
		{101, 101, 0}, // the switch in the request slot: no shift
		{101, 100, 0},
		{101, 102, 2}, // +13.5 s of the guard slot: one CQ lost, move one TX period
		{101, 103, 2}, // a later receive slot
		{101, 104, 4}, // +13.5 s of the first slot of the block
		{101, 107, 6},
	} {
		if got := GridShift(c.req, c.sw); got != c.want {
			t.Errorf("GridShift(%d, %d) = %d, want %d", c.req, c.sw, got, c.want)
		}
	}
}

// A QSO that defers the call change must not take its time from the next block:
// the antenna stays at least one full block on each port.
func TestDeferredBlockKeepsItsLength(t *testing.T) {
	for _, n := range []int{6, 7, 9} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			h := newHarness(t, autoop.FakeOptions{DeferN: n}, nil)
			if _, err := h.run(); err != nil {
				t.Fatalf("%v\n%s", err, h.fake.Describe())
			}
			block0 := h.block0Start()
			var at []time.Time
			for _, e := range h.events() {
				if e.Kind == session.KindCmd && e.T.After(block0) {
					at = append(at, e.T)
				}
			}
			if len(at) < 4 {
				t.Fatalf("only %d choices", len(at))
			}
			// The last command is the restore at the end of the run. A deferral of the
			// last change can still shorten the last block (it cannot be foreseen), so
			// TestOnTimeSwitchHasNoLateNote checks the last block instead.
			at = at[:len(at)-1]
			const block = 6 * 15 * time.Second
			for i := 1; i < len(at); i++ {
				if gap := at[i].Sub(at[i-1]); gap < block-5*time.Second {
					t.Errorf("switch %d: %s after the previous one, want about %s or more", i, gap, block)
				}
			}
			for _, e := range kinds(h.events(), session.KindTxLine) {
				if idx := e.TxLine.PeriodStartMs / 1000 / 15; idx%2 != 0 {
					t.Errorf("tx in odd slot %d", idx)
				}
			}
			if !containsNote(h.events(), "slots late") {
				t.Error("no note about the late switch")
			}
		})
	}
}

// Without deferrals the switch is never more than the guard slot late: no note.
func TestOnTimeSwitchHasNoLateNote(t *testing.T) {
	h := newHarness(t, autoop.FakeOptions{}, nil)
	if _, err := h.run(); err != nil {
		t.Fatalf("%v\n%s", err, h.fake.Describe())
	}
	if containsNote(h.events(), "slots late") {
		t.Error("late note without a deferral")
	}
	// The fake confirms the call after the switch window, so each block moves the
	// grid by 2 slots and the request slots no longer line up with the end. The last
	// block must still have its full length (the gap from its switch to the restore).
	block0 := h.block0Start()
	var at []time.Time
	for _, e := range h.events() {
		if e.Kind == session.KindCmd && e.T.After(block0) {
			at = append(at, e.T)
		}
	}
	if len(at) < 3 {
		t.Fatalf("only %d choices", len(at))
	}
	if gap := at[len(at)-1].Sub(at[len(at)-2]); gap < 6*15*time.Second-5*time.Second {
		t.Errorf("last block %s, want about %s or more", gap, 6*15*time.Second)
	}
}

// With the grid shifted by the late call confirmations, the request slots no longer
// line up with the end: the last block must still get all its CQ periods (counted from
// the TX lines, not from the restore command, which comes after the cleanup).
func TestLastBlockGetsAllCQPeriods(t *testing.T) {
	for _, d := range []int{20, 21, 22, 23} {
		t.Run(fmt.Sprint(d), func(t *testing.T) {
			h := newHarness(t, autoop.FakeOptions{}, func(c *Config) {
				c.Block = 8
				c.Duration = time.Duration(d) * time.Minute
			})
			if _, err := h.run(); err != nil {
				t.Fatalf("%v\n%s", err, h.fake.Describe())
			}
			block0 := h.block0Start()
			var runs []int
			last := ""
			for _, e := range kinds(h.events(), session.KindTxLine) {
				if e.T.Before(block0) {
					continue
				}
				f := strings.Fields(e.TxLine.Text)
				if len(f) < 2 {
					continue
				}
				if f[1] != last {
					runs = append(runs, 0)
					last = f[1]
				}
				runs[len(runs)-1]++
			}
			if len(runs) < 3 {
				t.Fatalf("only %d blocks: %v", len(runs), runs)
			}
			// Block 0 starts mid-run; every later block has Block/2 own (even) periods.
			for i, n := range runs[1:] {
				if n < 8/2 {
					t.Errorf("block %d: %d TX periods, want at least %d (runs %v)", i+1, n, 8/2, runs)
				}
			}
		})
	}
}
