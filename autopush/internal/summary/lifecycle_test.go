// SPDX-License-Identifier: AGPL-3.0-or-later

package summary

import (
	"encoding/json"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC)

func at(d time.Duration) time.Time { return t0.Add(d) }

var beat = []byte(`{"ts":"2026-12-12T18:00:00Z","state_seq":1,"now_ms":1795703561000,"slot_offset_ms":100}`)

const renewAge = 7*time.Hour + 30*time.Minute

// started returns a machine whose card started at t0+1s with a 200.
func started(t *testing.T) *Machine {
	t.Helper()
	m := NewMachine(nil)
	if a := m.State(doc(1), t0); len(a) != 0 {
		t.Fatalf("retained state gave %+v", a)
	}
	a := m.Beat(beat, at(time.Second))
	if len(a) != 1 || a[0].Kind != Start {
		t.Fatalf("beat gave %+v, want one start", a)
	}
	m.StartResult(true, at(time.Second))
	return m
}

// run sends a beat and a tick every second in (from, to] and collects the
// actions.
func run(m *Machine, from, to time.Duration) []Action {
	var out []Action
	for d := from + time.Second; d <= to; d += time.Second {
		out = append(out, m.Beat(beat, at(d))...)
		out = append(out, m.Tick(at(d))...)
	}
	return out
}

func one(t *testing.T, a []Action, kind Kind, prio int) Action {
	t.Helper()
	if len(a) != 1 || a[0].Kind != kind || a[0].Priority != prio {
		t.Fatalf("actions = %+v, want one %v at priority %d", a, kind, prio)
	}
	return a[0]
}

func none(t *testing.T, a []Action) {
	t.Helper()
	if len(a) != 0 {
		t.Fatalf("actions = %+v, want none", a)
	}
}

func TestRetainedStateAloneGivesNothing(t *testing.T) {
	m := NewMachine(nil)
	none(t, m.State(doc(5), t0))
	none(t, m.State(doc(5), at(time.Second))) // the same seq again
	for d := time.Second; d <= time.Minute; d += time.Second {
		none(t, m.Tick(at(d)))
	}
	if m.Record().Active {
		t.Fatal("card on record without a start")
	}
}

func TestBeatAfterRetainedStateStartsOnce(t *testing.T) {
	m := NewMachine(nil)
	none(t, m.State(doc(5, withDX("VK9XQ")), t0))
	a := one(t, m.Beat(beat, at(2*time.Second)), Start, 10)
	want := Content{State: "running", Mode: "auto", Band: "20m", DXCall: "VK9XQ", BusyPct: 41, Updated: at(2 * time.Second).Unix()}
	if a.Content != want {
		t.Fatalf("start content = %+v\nwant %+v", a.Content, want)
	}
	if a.Station != "DL9ET" || !a.StaleAt.Equal(at(2*time.Second+5*time.Minute)) {
		t.Fatalf("start station %q stale %v", a.Station, a.StaleAt)
	}
	none(t, m.Beat(beat, at(4*time.Second)))
	if r := m.Record(); !r.Active || !r.Started.Equal(at(2*time.Second)) {
		t.Fatalf("record = %+v", r)
	}
}

func TestNewSeqMakesStateFresh(t *testing.T) {
	m := NewMachine(nil)
	none(t, m.State(doc(5), t0))
	one(t, m.State(doc(6), at(time.Second)), Start, 10)
}

func TestReplayGivesNoCard(t *testing.T) {
	m := NewMachine(nil)
	none(t, m.State(doc(5, withSource("replay")), t0))
	none(t, m.Beat(beat, at(time.Second)))
	none(t, m.State(doc(6, withSource("replay")), at(2*time.Second)))
	none(t, run(m, 2*time.Second, time.Minute))
}

func TestReplayEndsAnActiveCard(t *testing.T) {
	m := started(t)
	a := one(t, m.State(doc(2, withSource("replay")), at(5*time.Second)), End, 10)
	if a.Content.State != "ended" {
		t.Fatalf("end content = %+v", a.Content)
	}
}

func TestChangesArePacedTenSeconds(t *testing.T) {
	m := started(t) // start pushed at t0+1s
	a := one(t, m.State(doc(2, withDX("VK9XQ")), at(12*time.Second)), Update, 5)
	if a.Content.DXCall != "VK9XQ" || a.Content.Updated != at(12*time.Second).Unix() {
		t.Fatalf("update = %+v", a.Content)
	}
	if !a.StaleAt.Equal(at(12*time.Second + 5*time.Minute)) {
		t.Fatalf("stale at %v", a.StaleAt)
	}
	none(t, m.State(doc(3, withDX("VK9XQ"), withStage("RPT")), at(15*time.Second)))
	none(t, m.Tick(at(16*time.Second)))
	none(t, m.Tick(at(21*time.Second)))
	a = one(t, m.Tick(at(22*time.Second)), Update, 5)
	if a.Content.Stage != "RPT" || a.Content.Updated != at(22*time.Second).Unix() {
		t.Fatalf("held update = %+v", a.Content)
	}
	none(t, m.Tick(at(23*time.Second)))
}

func TestChangeSoonAfterStartWaits(t *testing.T) {
	m := started(t)
	none(t, m.State(doc(2, withDX("VK9XQ")), at(4*time.Second)))
	none(t, m.Tick(at(10*time.Second)))
	one(t, m.Tick(at(11*time.Second)), Update, 5)
}

func TestProposalAndLatchedStopGoAtOnceAtPriority10(t *testing.T) {
	m := started(t)
	a := one(t, m.State(doc(2, withPending("K1ABC")), at(3*time.Second)), Update, 10)
	if a.Content.PendingCall != "K1ABC" {
		t.Fatalf("proposal update = %+v", a.Content)
	}
	a = one(t, m.State(doc(3, withPending("K1ABC"), withLatched("Operator stop.")), at(4*time.Second)), Update, 10)
	if a.Content.State != "stopped" || a.Content.StopReason != "Operator stop." {
		t.Fatalf("stop update = %+v", a.Content)
	}
	// The proposal goes away: an ordinary change, paced.
	none(t, m.State(doc(4, withLatched("Operator stop.")), at(5*time.Second)))
	a = one(t, m.Tick(at(14*time.Second)), Update, 5)
	if a.Content.PendingCall != "" {
		t.Fatalf("cleared proposal = %+v", a.Content)
	}
}

func TestBusyOnlyChangeAtMostOncePerMinute(t *testing.T) {
	m := started(t) // start pushed at t0+1s with busy 41
	none(t, m.State(doc(2, withBusy(55)), at(20*time.Second)))
	got := run(m, 20*time.Second, 70*time.Second)
	none(t, m.State(doc(3, withBusy(60)), at(70*time.Second)))
	got = append(got, run(m, 70*time.Second, 130*time.Second)...)
	if len(got) != 2 {
		t.Fatalf("actions = %+v, want two updates", got)
	}
	for i, w := range []struct {
		at   time.Duration
		busy int
	}{{61 * time.Second, 55}, {121 * time.Second, 60}} {
		if got[i].Kind != Update || got[i].Priority != 5 || got[i].Content.BusyPct != w.busy || got[i].Content.Updated != at(w.at).Unix() {
			t.Errorf("action %d = %+v, want busy %d at %v", i, got[i], w.busy, w.at)
		}
	}
}

func TestStatusOfflineGivesPriority10Update(t *testing.T) {
	m := started(t) // last fresh message at t0+1s
	a := one(t, m.Status(false, at(3*time.Second)), Update, 10)
	if a.Content.OfflineSince != at(time.Second).Unix() {
		t.Fatalf("offline since %d, want %d", a.Content.OfflineSince, at(time.Second).Unix())
	}
	none(t, m.Status(false, at(4*time.Second)))
	none(t, m.Tick(at(20*time.Second)))
}

func TestTenSecondsWithoutFreshMessageIsOffline(t *testing.T) {
	m := started(t)
	none(t, m.Tick(at(10*time.Second)))
	a := one(t, m.Tick(at(11*time.Second)), Update, 10)
	if a.Content.OfflineSince != at(time.Second).Unix() {
		t.Fatalf("offline since %d", a.Content.OfflineSince)
	}
	none(t, m.Tick(at(30*time.Second)))
	// A retained /state with the known seq is not fresh.
	none(t, m.State(doc(1), at(31*time.Second)))
}

func TestNoCardNothingBefore25Seconds(t *testing.T) {
	m := NewMachine(nil)
	none(t, m.State(doc(1, withState("not-started")), t0))
	none(t, m.Beat(beat, at(time.Second)))
	for d := time.Second; d <= 40*time.Second; d += time.Second {
		none(t, m.Tick(at(d)))
	}
	none(t, m.Status(false, at(41*time.Second)))
}

func TestFreshStateAfterOfflineClearsOfflineSince(t *testing.T) {
	m := started(t)
	one(t, m.Tick(at(11*time.Second)), Update, 10)
	a := one(t, m.Beat(beat, at(30*time.Second)), Update, 5)
	if a.Content.OfflineSince != 0 || a.Content.State != "running" {
		t.Fatalf("back online = %+v", a.Content)
	}
	if r := m.Record(); r.Offline {
		t.Fatalf("record still offline: %+v", r)
	}
}

func TestStatusOnlineAloneDoesNotClearOffline(t *testing.T) {
	m := started(t)
	one(t, m.Status(false, at(2*time.Second)), Update, 10)
	none(t, m.Status(true, at(3*time.Second)))
	none(t, m.Tick(at(20*time.Second)))
}

func TestClosedSessionWhileOfflineEnds(t *testing.T) {
	m := started(t)
	one(t, m.Status(false, at(2*time.Second)), Update, 10)
	a := one(t, m.State(doc(2, withState("ended")), at(60*time.Second)), End, 10)
	if a.Content.State != "ended" || !a.DismissAt.Equal(at(60*time.Second+15*time.Minute)) {
		t.Fatalf("end = %+v", a)
	}
	if m.Record().Active {
		t.Fatal("record kept after end")
	}
}

func TestSessionEndedGivesEndThatStays15Minutes(t *testing.T) {
	m := started(t)
	a := one(t, m.State(doc(2, withState("ended"), withDX("VK9XQ")), at(20*time.Second)), End, 10)
	if a.Content.State != "ended" || a.Content.DXCall != "VK9XQ" || a.Content.Updated != at(20*time.Second).Unix() {
		t.Fatalf("end content = %+v", a.Content)
	}
	if !a.DismissAt.Equal(at(20*time.Second + 15*time.Minute)) {
		t.Fatalf("dismiss at %v", a.DismissAt)
	}
	if r := m.Record(); r.Active {
		t.Fatalf("record = %+v", r)
	}
	none(t, run(m, 20*time.Second, 5*time.Minute))
}

func TestCardOfAge7h30IsRenewed(t *testing.T) {
	m := started(t) // started at t0+1s
	renewAt := time.Second + renewAge
	m.Beat(beat, at(renewAt-time.Second))
	a := m.Tick(at(renewAt))
	if len(a) != 2 || a[0].Kind != End || a[1].Kind != Start {
		t.Fatalf("actions = %+v, want end then start", a)
	}
	if a[1].Content.State != "running" || a[1].Station != "DL9ET" {
		t.Fatalf("new start = %+v", a[1])
	}
	if r := m.Record(); !r.Active || !r.Started.Equal(at(renewAt)) || r.StartOK {
		t.Fatalf("record = %+v", r)
	}
}

func TestOfflineCardOfAge7h30IsDropped(t *testing.T) {
	m := started(t)
	one(t, m.Status(false, at(time.Minute)), Update, 10)
	renewAt := time.Second + renewAge
	for _, x := range m.Tick(at(renewAt - time.Second)) { // a keepalive may come
		if x.Kind != Update {
			t.Fatalf("before 7 h 30 min: %+v", x)
		}
	}
	one(t, m.Tick(at(renewAt)), End, 10)
	if m.Record().Active {
		t.Fatal("record kept")
	}
	none(t, m.Tick(at(renewAt+time.Second)))
	one(t, m.Beat(beat, at(renewAt+time.Minute)), Start, 10)
	none(t, run(m, renewAt+time.Minute, renewAt+time.Minute+20*time.Second))
}

func TestRestartWithRecordGivesUpdateNotStart(t *testing.T) {
	m := started(t)
	b, err := json.Marshal(m.Record())
	if err != nil {
		t.Fatal(err)
	}
	var rec Record
	if err := json.Unmarshal(b, &rec); err != nil {
		t.Fatal(err)
	}
	m2 := NewMachine(&rec)
	none(t, m2.State(doc(1), at(time.Minute))) // retained
	a := one(t, m2.Beat(beat, at(time.Minute+time.Second)), Update, 5)
	if a.Content.State != "running" || a.Content.OfflineSince != 0 {
		t.Fatalf("resync update = %+v", a.Content)
	}
	none(t, m2.Beat(beat, at(time.Minute+2*time.Second)))
}

func TestKeepaliveAfterTwoMinutes(t *testing.T) {
	m := started(t) // start pushed at t0+1s
	got := run(m, time.Second, 2*time.Minute+time.Second)
	a := one(t, got, Update, 5)
	if a.Content.Updated != at(2*time.Minute+time.Second).Unix() || a.Content.State != "running" {
		t.Fatalf("keepalive = %+v", a.Content)
	}
}

func TestStartIsRetriedUntil200(t *testing.T) {
	m := NewMachine(nil)
	m.State(doc(1), t0)
	one(t, m.Beat(beat, at(time.Second)), Start, 10)
	m.StartResult(false, at(2*time.Second)) // 503: retry 30 s later
	if got := run(m, 2*time.Second, 31*time.Second); len(got) != 0 {
		t.Fatalf("before backoff: %+v", got)
	}
	a := one(t, run(m, 31*time.Second, 32*time.Second), Start, 10)
	if a.Content.Updated != at(32*time.Second).Unix() {
		t.Fatalf("retry content = %+v", a.Content)
	}
	m.StartResult(false, at(33*time.Second)) // backoff doubles to 60 s
	if got := starts(run(m, 33*time.Second, 92*time.Second)); len(got) != 0 {
		t.Fatalf("before second backoff: %+v", got)
	}
	one(t, starts(run(m, 92*time.Second, 93*time.Second)), Start, 10)
	m.StartResult(true, at(94*time.Second))
	if got := starts(run(m, 94*time.Second, 20*time.Minute)); len(got) != 0 {
		t.Fatalf("start after 200: %+v", got)
	}
}

func TestStartBackoffIsCappedAtFiveMinutes(t *testing.T) {
	m := NewMachine(nil)
	m.State(doc(1), t0)
	m.Beat(beat, at(time.Second))
	now := time.Second
	for range 5 { // 30 s, 1, 2, 4 min, then capped at 5 min
		m.StartResult(false, at(now))
		for len(starts(run(m, now, now+time.Second))) == 0 {
			now += time.Second
			if now > time.Hour {
				t.Fatal("no retry")
			}
		}
		now += time.Second
	}
	m.StartResult(false, at(now))
	if got := starts(run(m, now, now+5*time.Minute-time.Second)); len(got) != 0 {
		t.Fatalf("retry before the 5 min cap: %+v", got)
	}
	one(t, starts(run(m, now+5*time.Minute-time.Second, now+5*time.Minute)), Start, 10)
}

func TestNoStartRetryAfterSessionEnds(t *testing.T) {
	m := NewMachine(nil)
	m.State(doc(1), t0)
	m.Beat(beat, at(time.Second))
	m.StartResult(false, at(2*time.Second))
	one(t, m.State(doc(2, withState("ended")), at(5*time.Second)), End, 10)
	none(t, run(m, 5*time.Second, 10*time.Minute))
}

func TestMalformedStateKeepsTheLastView(t *testing.T) {
	m := started(t)
	one(t, m.State(doc(2, withDX("VK9XQ")), at(12*time.Second)), Update, 5)
	none(t, m.State([]byte(`{"seq":3,"session":"broken"`), at(13*time.Second)))
	none(t, m.State([]byte(`{"seq":"4","session":{"state":"ended"}}`), at(14*time.Second)))
	got := run(m, 14*time.Second, 2*time.Minute+12*time.Second)
	a := one(t, got, Update, 5) // keepalive with the last good view
	if a.Content.DXCall != "VK9XQ" || a.Content.State != "running" {
		t.Fatalf("keepalive = %+v", a.Content)
	}
}

func starts(a []Action) []Action {
	var out []Action
	for _, x := range a {
		if x.Kind == Start {
			out = append(out, x)
		}
	}
	return out
}
