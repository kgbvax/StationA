package lock

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"wrc-rotator-bridge/internal/rotor"
)

type fakeDev struct {
	mu    sync.Mutex
	sets  []float64
	stops int
	jogs  []string
	az    float64
	err   error
	onSet func() // runs inside SetAz, before it records (simulates a slow write)
}

func (f *fakeDev) SetAz(az float64) error {
	if f.onSet != nil {
		f.onSet()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sets = append(f.sets, az)
	return f.err
}
func (f *fakeDev) Stop() error { f.mu.Lock(); defer f.mu.Unlock(); f.stops++; return nil }
func (f *fakeDev) Jog(dir string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.jogs = append(f.jogs, dir)
	return nil
}
func (f *fakeDev) Readback() (float64, bool) { return f.az, true }

type clock struct{ t time.Time }

func (c *clock) now() time.Time      { return c.t }
func (c *clock) add(d time.Duration) { c.t = c.t.Add(d) }
func quiet() *slog.Logger            { return slog.New(slog.NewTextHandler(io.Discard, nil)) }
func newGate(hold time.Duration) (*Gate, *fakeDev, *clock) {
	c := &clock{t: time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)}
	d := &fakeDev{}
	return New(d, quiet(), c.now, hold), d, c
}

const storm = `{"ant_mode":"storm","lock":{"seq":1,"ground":true,"retract":true,"park_az":180}}`

func TestUnlockedPassesThrough(t *testing.T) {
	g, d, _ := newGate(0)
	if err := g.SetAz(90); err != nil {
		t.Fatal(err)
	}
	if err := g.Jog("fwd"); err != nil {
		t.Fatal(err)
	}
	if len(d.sets) != 1 || len(d.jogs) != 1 {
		t.Fatalf("sets=%v jogs=%v", d.sets, d.jogs)
	}
}

func TestStartupHold(t *testing.T) {
	g, d, c := newGate(3 * time.Second)
	g.StartHold()
	if err := g.SetAz(90); !errors.Is(err, rotor.ErrLocked) {
		t.Fatalf("set_az during startup hold: %v, want ErrLocked", err)
	}
	if err := g.Stop(); err != nil || d.stops != 1 {
		t.Fatal("stop must pass during the startup hold")
	}
	c.add(3 * time.Second)
	if err := g.SetAz(90); err != nil {
		t.Fatalf("after hold with no ant-mode state (rollout): %v", err)
	}
	g2, _, _ := newGate(3 * time.Second)
	g2.Apply(nil) // empty retained = normal
	if err := g2.SetAz(90); err != nil {
		t.Fatalf("normal state seen ends the hold early: %v", err)
	}
}

// A slow broker must not use the hold up: it runs from StartHold (MQTT
// connected), and motion is refused before that.
func TestStartupHoldRunsFromConnect(t *testing.T) {
	g, d, c := newGate(3 * time.Second)
	c.add(30 * time.Second) // ConnectRetry waiting for the broker
	if err := g.SetAz(90); !errors.Is(err, rotor.ErrLocked) {
		t.Fatalf("set_az before MQTT connected: %v, want ErrLocked", err)
	}
	g.StartHold()
	c.add(2 * time.Second)
	if err := g.SetAz(90); !errors.Is(err, rotor.ErrLocked) {
		t.Fatalf("set_az inside the hold from connect: %v, want ErrLocked", err)
	}
	c.add(time.Second)
	if err := g.SetAz(90); err != nil {
		t.Fatalf("after the hold from connect: %v", err)
	}
	if len(d.sets) != 1 {
		t.Fatalf("sets %v", d.sets)
	}
	// A disabled lock (hold 0) never holds, connected or not.
	g0, _, _ := newGate(0)
	if err := g0.SetAz(1); err != nil {
		t.Fatalf("hold 0: %v", err)
	}
}

func TestLockedRefusesMotionAllowsStop(t *testing.T) {
	g, d, _ := newGate(0)
	if !g.Apply([]byte(storm)) {
		t.Fatal("label change not reported")
	}
	if g.Label() != "storm" {
		t.Fatalf("label %q", g.Label())
	}
	for _, err := range []error{g.SetAz(10), g.Jog("rev"), g.SetAzOverride(10, "maintenance")} {
		if !errors.Is(err, rotor.ErrLocked) {
			t.Fatalf("motion while storm-locked: %v", err)
		}
	}
	if err := g.Stop(); err != nil || d.stops != 1 {
		t.Fatal("stop refused")
	}
	if len(d.sets) != 0 || len(d.jogs) != 0 {
		t.Fatalf("motion leaked: %v %v", d.sets, d.jogs)
	}
}

func TestMalformedKeepsLastKnown(t *testing.T) {
	g, _, _ := newGate(0)
	g.Apply([]byte(storm))
	g.Apply([]byte(`{"ant_mode":`))
	if g.Label() != "storm" {
		t.Fatal("malformed payload unlocked the rotator")
	}
	g.Apply([]byte(`{"ant_mode":"normal"}`))
	if err := g.SetAz(5); err != nil {
		t.Fatalf("normal must unlock: %v", err)
	}
}

func TestMaintenanceNudge(t *testing.T) {
	g, d, _ := newGate(0)
	g.Apply([]byte(`{"ant_mode":"maintenance","lock":{"seq":2,"nudge":true}}`))
	g.Observe(online(95, false))
	if err := g.SetAz(100); !errors.Is(err, rotor.ErrLocked) {
		t.Fatal("untagged set_az accepted in maintenance")
	}
	if err := g.SetAzOverride(100, "something"); !errors.Is(err, rotor.ErrLocked) {
		t.Fatal("wrong override tag accepted")
	}
	if err := g.SetAzOverride(100, "maintenance"); err != nil {
		t.Fatal(err)
	}
	if err := g.Jog("fwd"); !errors.Is(err, rotor.ErrLocked) {
		t.Fatal("jog accepted in maintenance")
	}
	g.Apply([]byte(`{"ant_mode":"maintenance","lock":{"seq":2,"nudge":false}}`))
	if err := g.SetAzOverride(100, "maintenance"); !errors.Is(err, rotor.ErrLocked) {
		t.Fatal("nudge accepted without lock.nudge")
	}
	if len(d.sets) != 1 {
		t.Fatalf("sets %v", d.sets)
	}
}

func online(az float64, moving bool) rotor.State {
	return rotor.State{Az: az, Moving: moving, DeviceOnline: true}
}

func TestParkOncePerSeq(t *testing.T) {
	g, d, c := newGate(0)
	g.Apply([]byte(storm))
	g.Step()
	if len(d.sets) != 0 {
		t.Fatal("park sent while device offline")
	}
	g.Observe(online(10, false))
	c.add(StableFor - time.Second)
	g.Step()
	if len(d.sets) != 0 {
		t.Fatal("park sent before the readback was stable")
	}
	c.add(time.Second)
	g.Step()
	if len(d.sets) != 1 || d.sets[0] != 180 {
		t.Fatalf("park not sent: %v", d.sets)
	}
	g.Step()
	if len(d.sets) != 1 {
		t.Fatal("park sent twice")
	}
	g.Observe(online(100, true))
	g.Observe(online(179, false))
	if !g.park.arrived {
		t.Fatal("arrival not detected")
	}
	// Republish of the same lock: no re-park. Drift: no re-park.
	g.Apply([]byte(storm))
	g.Observe(online(150, false))
	c.add(time.Minute)
	g.Step()
	if len(d.sets) != 1 {
		t.Fatalf("re-parked on republish/drift: %v", d.sets)
	}
	// New seq (repark): parks again.
	g.Apply([]byte(`{"ant_mode":"storm","lock":{"seq":2,"park_az":200}}`))
	c.add(StableFor)
	g.Step()
	if len(d.sets) != 2 || d.sets[1] != 200 {
		t.Fatalf("repark: %v", d.sets)
	}
}

func TestParkResentAfterReconnectOnlyIfNotArrived(t *testing.T) {
	g, d, c := newGate(0)
	g.Apply([]byte(storm))
	g.Observe(online(10, false))
	c.add(StableFor)
	g.Step()
	g.Observe(online(50, true))
	g.Observe(rotor.State{}) // WRC lost mid-park
	g.Observe(online(60, false))
	c.add(StableFor)
	g.Step()
	if len(d.sets) != 2 {
		t.Fatalf("park not re-sent after reconnect: %v", d.sets)
	}
	g.Observe(online(180, false))
	g.Observe(rotor.State{})
	g.Observe(online(180, false))
	c.add(StableFor)
	g.Step()
	if len(d.sets) != 2 {
		t.Fatalf("arrived park re-sent: %v", d.sets)
	}
}

func TestStopCancelsPark(t *testing.T) {
	g, d, c := newGate(0)
	g.Apply([]byte(storm))
	g.Observe(online(10, false))
	c.add(StableFor)
	g.Step()
	_ = g.Stop()
	g.Observe(online(60, false))
	g.Observe(rotor.State{})
	g.Observe(online(60, false))
	c.add(time.Minute)
	g.Step()
	if len(d.sets) != 1 {
		t.Fatalf("cancelled park resumed: %v", d.sets)
	}
}

const maint = `{"ant_mode":"maintenance","lock":{"seq":5,"park_az":0,"nudge":true}}`

// A nudge during an underway maintenance park ends the park: a later WRC
// reconnect must not turn the boom back to park_az.
func TestNudgeEndsUnderwayPark(t *testing.T) {
	g, d, c := newGate(0)
	g.Apply([]byte(maint))
	g.Observe(online(180, false))
	c.add(StableFor)
	g.Step()
	g.Observe(online(50, true))
	if err := g.SetAzOverride(45, "maintenance"); err != nil {
		t.Fatal(err)
	}
	g.Observe(online(45, false))
	g.Observe(rotor.State{}) // WRC lost
	g.Observe(online(45, false))
	c.add(time.Minute)
	g.Step()
	if len(d.sets) != 2 || d.sets[0] != 0 || d.sets[1] != 45 {
		t.Fatalf("sets %v, want [0 45] (no re-park after the nudge)", d.sets)
	}
}

// A nudge before the park was sent ends it too (the operator has the azimuth).
func TestNudgeBeforeParkSentEndsPark(t *testing.T) {
	g, d, c := newGate(0)
	g.Apply([]byte(maint))
	g.Observe(online(180, false))
	if err := g.SetAzOverride(170, "maintenance"); err != nil {
		t.Fatal(err)
	}
	c.add(time.Minute)
	g.Observe(online(170, false))
	c.add(StableFor)
	g.Step()
	if len(d.sets) != 1 || d.sets[0] != 170 {
		t.Fatalf("sets %v, want only the nudge", d.sets)
	}
}

// A nudge while antmode is still grounding/retracting (lock.nudge set, no
// park_az yet) ends the park for that seq too: when park_az lands later the
// boom must not turn back to the preset on its own — not live, and not after
// a bridge restart.
func TestNudgeBeforeParkAzEndsPark(t *testing.T) {
	const early = `{"ant_mode":"maintenance","lock":{"seq":5,"ground":true,"nudge":true}}`
	path := filepath.Join(t.TempDir(), "park.json")
	g, d, c := newPersistGate(t, path)
	g.Apply([]byte(early))
	g.Observe(online(180, false))
	if err := g.SetAzOverride(170, "maintenance"); err != nil {
		t.Fatal(err)
	}
	g.Observe(online(170, false))
	g.Apply([]byte(maint)) // park_az 0 arrives for the same seq
	c.add(time.Minute)
	g.Observe(online(170, false))
	c.add(StableFor)
	g.Step()
	if len(d.sets) != 1 || d.sets[0] != 170 {
		t.Fatalf("sets %v, want only the nudge (park_az after a nudge re-armed the park)", d.sets)
	}

	// Restart: the nudge before park_az is remembered for the seq.
	g2, d2, c2 := newPersistGate(t, path)
	g2.Apply([]byte(maint))
	g2.Observe(online(170, false))
	c2.add(time.Minute)
	g2.Step()
	if len(d2.sets) != 0 {
		t.Fatalf("restart re-parked a nudged seq: %v", d2.sets)
	}
	// A new seq parks again.
	g2.Apply([]byte(`{"ant_mode":"maintenance","lock":{"seq":6,"park_az":0,"nudge":true}}`))
	c2.add(StableFor)
	g2.Step()
	if len(d2.sets) != 1 || d2.sets[0] != 0 {
		t.Fatalf("new seq after a nudged one: %v", d2.sets)
	}
}

// The park write in flight and a nudge are ordered: the nudge lands last.
func TestNudgeWaitsForParkWrite(t *testing.T) {
	g, d, c := newGate(0)
	g.Apply([]byte(maint))
	g.Observe(online(180, false))
	c.add(StableFor)
	entered, release := make(chan struct{}), make(chan struct{})
	first := true
	d.onSet = func() {
		if first {
			first = false
			close(entered)
			<-release
		}
	}
	stepped := make(chan struct{})
	go func() { g.Step(); close(stepped) }()
	<-entered
	nudged := make(chan error)
	go func() { nudged <- g.SetAzOverride(175, "maintenance") }()
	select {
	case err := <-nudged:
		t.Fatalf("nudge did not wait for the park write in flight: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	<-stepped
	if err := <-nudged; err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.sets) != 2 || d.sets[1] != 175 {
		t.Fatalf("sets %v, want the park then the nudge", d.sets)
	}
}

func newPersistGate(t *testing.T, path string) (*Gate, *fakeDev, *clock) {
	t.Helper()
	g, d, c := newGate(0)
	g.PersistTo(path)
	return g, d, c
}

// A finished park survives a bridge restart: the same seq is not parked
// again (no re-aim after drift, a stop or a nudge stays respected).
func TestRestartKeepsFinishedPark(t *testing.T) {
	path := filepath.Join(t.TempDir(), "park.json")
	g, d, c := newPersistGate(t, path)
	g.Apply([]byte(storm))
	g.Observe(online(10, false))
	c.add(StableFor)
	g.Step()
	g.Observe(online(179, false)) // arrived
	if len(d.sets) != 1 {
		t.Fatalf("sets %v", d.sets)
	}

	// Restart after drift to 190.
	g2, d2, c2 := newPersistGate(t, path)
	g2.Apply([]byte(storm))
	g2.Observe(online(190, false))
	c2.add(time.Minute)
	g2.Step()
	if len(d2.sets) != 0 {
		t.Fatalf("restart re-parked a finished seq: %v", d2.sets)
	}
	// A new seq parks.
	g2.Apply([]byte(`{"ant_mode":"storm","lock":{"seq":2,"park_az":200}}`))
	c2.add(StableFor)
	g2.Step()
	if len(d2.sets) != 1 || d2.sets[0] != 200 {
		t.Fatalf("new seq after restart: %v", d2.sets)
	}
}

func TestRestartKeepsCancelledAndNudgedPark(t *testing.T) {
	for _, tc := range []struct {
		name, lock string
		end        func(t *testing.T, g *Gate)
	}{
		{"stop", storm, func(_ *testing.T, g *Gate) { _ = g.Stop() }},
		{"nudge", maint, func(t *testing.T, g *Gate) {
			if err := g.SetAzOverride(95, "maintenance"); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "park.json")
			g, _, c := newPersistGate(t, path)
			g.Apply([]byte(tc.lock))
			g.Observe(online(100, false))
			c.add(StableFor)
			g.Step()
			tc.end(t, g)

			g2, d2, c2 := newPersistGate(t, path)
			g2.Apply([]byte(tc.lock))
			g2.Observe(online(60, false))
			c2.add(time.Minute)
			g2.Step()
			if len(d2.sets) != 0 {
				t.Fatalf("restart re-parked after %s: %v", tc.name, d2.sets)
			}
		})
	}
}

// A park underway at the restart (sent, never arrived) is sent again, and a
// record for another mode/park_az does not match.
func TestRestartResendsUnfinishedPark(t *testing.T) {
	path := filepath.Join(t.TempDir(), "park.json")
	g, _, c := newPersistGate(t, path)
	g.Apply([]byte(storm))
	g.Observe(online(10, false))
	c.add(StableFor)
	g.Step() // sent, restart before arrival

	g2, d2, c2 := newPersistGate(t, path)
	g2.Apply([]byte(storm))
	g2.Observe(online(90, false))
	c2.add(StableFor)
	g2.Step()
	if len(d2.sets) != 1 || d2.sets[0] != 180 {
		t.Fatalf("unfinished park not re-sent after restart: %v", d2.sets)
	}
	g2.Observe(online(180, false)) // arrived, recorded

	g3, d3, c3 := newPersistGate(t, path)
	g3.Apply([]byte(`{"ant_mode":"maintenance","lock":{"seq":1,"park_az":180}}`))
	g3.Observe(online(90, false))
	c3.add(StableFor)
	g3.Step()
	if len(d3.sets) != 1 {
		t.Fatalf("record for another mode matched: %v", d3.sets)
	}
}

func TestUnreadableParkRecordIgnored(t *testing.T) {
	path := filepath.Join(t.TempDir(), "park.json")
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	g, d, c := newPersistGate(t, path)
	g.Apply([]byte(storm))
	g.Observe(online(10, false))
	c.add(StableFor)
	g.Step()
	if len(d.sets) != 1 {
		t.Fatalf("sets %v", d.sets)
	}
}

func TestAlreadyAtPark(t *testing.T) {
	g, d, c := newGate(0)
	g.Apply([]byte(storm))
	g.Observe(online(181, false))
	c.add(StableFor)
	g.Step()
	if len(d.sets) != 0 || !g.park.arrived {
		t.Fatalf("sets %v arrived %v", d.sets, g.park.arrived)
	}
}

func TestParkWriteFailureRetries(t *testing.T) {
	g, d, c := newGate(0)
	d.err = errors.New("wrc: websocket not connected")
	g.Apply([]byte(storm))
	g.Observe(online(10, false))
	c.add(StableFor)
	g.Step()
	d.err = nil
	g.Step()
	if len(d.sets) != 2 {
		t.Fatalf("failed park write not retried: %v", d.sets)
	}
}

func TestUnlockClearsPark(t *testing.T) {
	g, d, c := newGate(0)
	g.Apply([]byte(`{"ant_mode":"storm","lock":{"seq":1,"ground":true}}`))
	g.Observe(online(10, false))
	c.add(StableFor)
	g.Step()
	if len(d.sets) != 0 {
		t.Fatal("parked without park_az")
	}
	g.Apply([]byte(`{"ant_mode":"normal"}`))
	g.Step()
	if g.Label() != "" || len(d.sets) != 0 {
		t.Fatal("normal did not clear")
	}
}

func TestCreepIsNotStable(t *testing.T) {
	g, d, c := newGate(0)
	g.Apply([]byte(storm))
	// Wind creep with moving=false: 0.5° per second never exceeds the
	// per-frame band, but 2.5° from where the window started is not still.
	az := 10.0
	g.Observe(online(az, false))
	for i := 0; i < 5; i++ {
		c.add(time.Second)
		az += 0.5
		g.Observe(online(az, false))
		g.Step()
	}
	if len(d.sets) != 0 {
		t.Fatalf("park sent while the readback crept: %v", d.sets)
	}
	c.add(StableFor)
	g.Step()
	if len(d.sets) != 1 {
		t.Fatalf("park not sent once the readback held: %v", d.sets)
	}
}

func TestStopRacingParkWriteStillWins(t *testing.T) {
	g, d, c := newGate(0)
	g.Apply([]byte(storm))
	g.Observe(online(10, false))
	c.add(StableFor)
	// The operator stop lands while the park write is in flight (it may
	// reach the WRC first); the gate must stop again after the write.
	d.onSet = func() { _ = g.Stop() }
	g.Step()
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.sets) != 1 || d.stops != 2 {
		t.Fatalf("sets=%v stops=%d, want the park then a second stop", d.sets, d.stops)
	}
}

func TestStopAfterParkWriteNoExtraStop(t *testing.T) {
	g, d, c := newGate(0)
	g.Apply([]byte(storm))
	g.Observe(online(10, false))
	c.add(StableFor)
	g.Step()
	_ = g.Stop()
	if d.stops != 1 {
		t.Fatalf("stops=%d, want 1", d.stops)
	}
}

func TestRefusalStreakWarnsAgainOnNewReason(t *testing.T) {
	var out bytes.Buffer
	c := &clock{t: time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)}
	g := New(&fakeDev{}, slog.New(slog.NewTextHandler(&out, nil)), c.now, 3*time.Second)
	_ = g.SetAz(1) // startup hold: Warn
	_ = g.SetAz(2) // same streak: Info
	g.Apply([]byte(storm))
	_ = g.SetAz(3) // lock entered: Warn again
	_ = g.Jog("fwd")
	g.Apply([]byte(`{"ant_mode":"maintenance","lock":{"seq":2}}`))
	_ = g.SetAz(4) // lock label changed: Warn again
	if n := strings.Count(out.String(), "level=WARN"); n != 3 {
		t.Fatalf("%d Warn lines, want 3:\n%s", n, out.String())
	}
}

// A park.json written before park_az became optional still matches.
func TestParkRecordOldFormat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "park.json")
	rec := `{"ant_mode":"storm","seq":1,"park_az":180,"outcome":"arrived"}`
	if err := os.WriteFile(path, []byte(rec), 0o600); err != nil {
		t.Fatal(err)
	}
	g, d, c := newPersistGate(t, path)
	g.Apply([]byte(storm))
	g.Observe(online(150, false))
	c.add(time.Minute)
	g.Step()
	if len(d.sets) != 0 {
		t.Fatalf("old-format record not honoured: %v", d.sets)
	}
}

// The maintenance nudge is bounded: a tagged set_az more than the nudge
// maximum (default 10°) from the readback is refused, so a client with the
// tag (or an old console that sent tap-to-aim) cannot slew the brakeless
// G-450 a full sweep. The distance is linear in rotor coordinates (the
// 0..450° travel with the overlap), never wrapped mod 360. Without a readback
// (WRC offline, never seen) the nudge cannot be bounded and is refused.
func TestNudgeBounded(t *testing.T) {
	g, d, c := newGate(0)
	var buf bytes.Buffer
	g.log = slog.New(slog.NewTextHandler(&buf, nil))
	g.Apply([]byte(maint))

	if err := g.SetAzOverride(100, "maintenance"); !errors.Is(err, rotor.ErrLocked) {
		t.Fatalf("nudge with no readback: %v, want ErrLocked", err)
	}
	g.Observe(online(100, false))
	for _, az := range []float64{111, 89, 280} {
		if err := g.SetAzOverride(az, "maintenance"); !errors.Is(err, rotor.ErrLocked) {
			t.Fatalf("nudge to %v from readback 100: %v, want ErrLocked", az, err)
		}
	}
	if n := strings.Count(buf.String(), "level=WARN"); n != 1 {
		t.Fatalf("refusal streak logged %d Warns, want 1:\n%s", n, buf.String())
	}
	if len(d.sets) != 0 {
		t.Fatalf("refused nudge reached the WRC: %v", d.sets)
	}
	// A refused nudge does not end the park.
	c.add(StableFor)
	g.Step()
	if len(d.sets) != 1 || d.sets[0] != 0 {
		t.Fatalf("park after a refused nudge: %v, want [0]", d.sets)
	}
	// Within the bound (inclusive) both ways.
	for _, az := range []float64{110, 90, 105} {
		if err := g.SetAzOverride(az, "maintenance"); err != nil {
			t.Fatalf("nudge to %v from readback 100: %v", az, err)
		}
	}
	// The overlap: 358 + 5 is 363, not 3° the long way round.
	g.Observe(online(358, false))
	if err := g.SetAzOverride(363, "maintenance"); err != nil {
		t.Fatalf("nudge into the overlap: %v", err)
	}
	if err := g.SetAzOverride(3, "maintenance"); !errors.Is(err, rotor.ErrLocked) {
		t.Fatalf("nudge to 3 from 358 (a 355° sweep): %v, want ErrLocked", err)
	}
	// WRC lost: the last readback is stale, the nudge is refused.
	g.Observe(rotor.State{})
	if err := g.SetAzOverride(360, "maintenance"); !errors.Is(err, rotor.ErrLocked) {
		t.Fatalf("nudge with the WRC offline: %v, want ErrLocked", err)
	}
	// Configurable bound.
	g.Observe(online(100, false))
	g.SetNudgeMax(20)
	if err := g.SetAzOverride(120, "maintenance"); err != nil {
		t.Fatalf("nudge within nudge_max_deg 20: %v", err)
	}
	if want := []float64{0, 110, 90, 105, 363, 120}; len(d.sets) != len(want) {
		t.Fatalf("sets %v, want %v", d.sets, want)
	}
}

// A maintenance nudge must stay inside the rotor's 0..450° travel: a target
// just past an end stop is within nudge_max_deg of the readback but could be
// read by the WRC as a ~350° sweep.
func TestNudgeStaysInTravel(t *testing.T) {
	g, d, _ := newGate(0)
	g.Apply([]byte(maint))
	for _, tc := range []struct{ readback, az float64 }{{2, -6}, {448, 455}, {0, -0.5}} {
		g.Observe(online(tc.readback, false))
		if err := g.SetAzOverride(tc.az, "maintenance"); !errors.Is(err, rotor.ErrLocked) {
			t.Fatalf("nudge %v from %v: %v, want ErrLocked", tc.az, tc.readback, err)
		}
	}
	g.Observe(online(2, false))
	if err := g.SetAzOverride(0, "maintenance"); err != nil {
		t.Fatalf("nudge to the 0° end stop: %v", err)
	}
	g.Observe(online(448, false))
	if err := g.SetAzOverride(450, "maintenance"); err != nil {
		t.Fatalf("nudge to the 450° end stop: %v", err)
	}
	if len(d.sets) != 2 {
		t.Fatalf("sets %v", d.sets)
	}
}

// A set_az or jog that waits for moveMu (a write in flight) checks the lock
// after it gets moveMu: a lock that arrives while it waits refuses it, so a
// stale target can never land after the park write.
func TestMoveRechecksLockAfterWaitingForWrite(t *testing.T) {
	g, d, _ := newGate(0)
	entered, release := make(chan struct{}), make(chan struct{})
	first := true
	d.onSet = func() {
		if first {
			first = false
			close(entered)
			<-release
		}
	}
	firstDone := make(chan error)
	go func() { firstDone <- g.SetAz(90) }() // unlocked: passes, write in flight
	<-entered
	setDone, jogDone := make(chan error), make(chan error)
	go func() { setDone <- g.SetAz(120) }()
	go func() { jogDone <- g.Jog("fwd") }()
	time.Sleep(50 * time.Millisecond) // both now wait for moveMu
	g.Apply([]byte(storm))
	close(release)
	if err := <-firstDone; err != nil {
		t.Fatal(err)
	}
	if err := <-setDone; !errors.Is(err, rotor.ErrLocked) {
		t.Errorf("set_az waiting across the lock: %v, want ErrLocked", err)
	}
	if err := <-jogDone; !errors.Is(err, rotor.ErrLocked) {
		t.Errorf("jog waiting across the lock: %v, want ErrLocked", err)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.sets) != 1 || len(d.jogs) != 0 {
		t.Fatalf("sets=%v jogs=%v, want only the first set_az", d.sets, d.jogs)
	}
}
