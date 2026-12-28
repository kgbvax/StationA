package om

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeAmp is a scripted OM Power amplifier on a local TCP port.
type fakeAmp struct {
	t  *testing.T
	ln net.Listener

	mu       sync.Mutex
	got      []byte // every command byte received
	banner   string
	operate  bool
	ptt      bool
	silent   bool // stop answering after login
	noInfo   bool
	sessions int
}

func newFakeAmp(t *testing.T) *fakeAmp {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	a := &fakeAmp{t: t, ln: ln}
	go a.serve()
	t.Cleanup(func() { ln.Close() })
	return a
}

func (a *fakeAmp) addr() string { return a.ln.Addr().String() }

func (a *fakeAmp) serve() {
	for {
		c, err := a.ln.Accept()
		if err != nil {
			return
		}
		go a.handle(c)
	}
}

func (a *fakeAmp) handle(c net.Conn) {
	defer c.Close()
	a.mu.Lock()
	a.sessions++
	banner := a.banner
	a.mu.Unlock()
	if banner != "" {
		c.Write([]byte(banner))
	}
	buf := make([]byte, 64)
	for {
		n, err := c.Read(buf)
		if err != nil {
			return
		}
		for _, b := range buf[:n] {
			if reply := a.reply(b); reply != "" {
				c.Write([]byte(reply))
			}
		}
	}
}

func (a *fakeAmp) reply(cmd byte) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.got = append(a.got, cmd)
	if a.silent && cmd != 'C' {
		return ""
	}
	bit := func(b bool) string {
		if b {
			return "1"
		}
		return "0"
	}
	switch cmd {
	case 'C':
		return "CON;"
	case '?':
		return "ST31" + bit(a.operate) + bit(a.ptt) + "-Beam;"
	case '1':
		if a.noInfo {
			return ""
		}
		return "INFO:4711,OM2000A+,5.46,321;"
	case 'O':
		a.operate = !a.operate
		if a.operate {
			return "OPERATE;"
		}
		return "STBY;"
	case 'I':
		// 1200 W fwd, 20 W rfl, 14074 kHz, 700 mA plate.
		return string([]byte{'=', 0xB0, 0x04, 10, 50, 2, 0xFA, 0x36, 70, ';'})
	case 'T':
		return "TE90;"
	case 'F':
		return "FR14074;"
	}
	return ""
}

func (a *fakeAmp) commands() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return string(a.got)
}

func (a *fakeAmp) set(f func(*fakeAmp)) {
	a.mu.Lock()
	f(a)
	a.mu.Unlock()
}

type nopLog struct{}

func (nopLog) Infof(string, ...any)  {}
func (nopLog) Warnf(string, ...any)  {}
func (nopLog) Errorf(string, ...any) {}
func (nopLog) Debugf(string, ...any) {}

// fastTiming shortens the session timers for the test.
func fastTiming(t *testing.T) {
	t.Helper()
	old := []time.Duration{bannerWait, replyTimeout, statusInterval, meterInterval, silenceLimit, cmdGap}
	oldEvery := slowEvery
	bannerWait, replyTimeout = 20*time.Millisecond, 300*time.Millisecond
	statusInterval, meterInterval = 30*time.Millisecond, 20*time.Millisecond
	silenceLimit, cmdGap, slowEvery = 200*time.Millisecond, time.Millisecond, 2
	t.Cleanup(func() {
		bannerWait, replyTimeout, statusInterval, meterInterval, silenceLimit, cmdGap =
			old[0], old[1], old[2], old[3], old[4], old[5]
		slowEvery = oldEvery
	})
}

// statusSink collects the statuses a session reports.
type statusSink struct {
	mu   sync.Mutex
	last Status
	n    int
}

func (s *statusSink) put(st Status) {
	s.mu.Lock()
	s.last, s.n = st, s.n+1
	s.mu.Unlock()
}

func (s *statusSink) get() (Status, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.last, s.n
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func startDevice(t *testing.T, d *Device, sink *statusSink) (context.CancelFunc, <-chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	exited := make(chan struct{})
	go func() {
		done <- d.Run(ctx, sink.put)
		close(exited)
	}()
	// Wait for Run to exit, so it no longer reads the timing vars that the
	// fastTiming cleanup (registered earlier, so run later) restores.
	t.Cleanup(func() { cancel(); <-exited })
	return cancel, done
}

func TestDeviceLoginAndPoll(t *testing.T) {
	fastTiming(t)
	amp := newFakeAmp(t)
	d := New(amp.addr(), false, false, nopLog{})
	var sink statusSink
	cancel, done := startDevice(t, d, &sink)

	waitFor(t, "slow poll", func() bool { st, _ := sink.get(); return st.HasTemp && st.FreqKHz == 14074 })
	st, _ := sink.get()
	if !st.Known || !st.PowerOn || st.Operate || st.Model != "OM2000A+" || st.TempC != 45 {
		t.Fatalf("status = %+v", st)
	}
	if got := amp.commands(); !strings.HasPrefix(got, "C?1") {
		t.Fatalf("login sequence = %q, want prefix C?1", got)
	}
	if strings.Contains(amp.commands(), "I") {
		t.Fatal("meter polled while not transmitting")
	}

	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Run returned %v", err)
	}
	// The session is closed with "C", as the vendor program does.
	waitFor(t, "session close", func() bool { return strings.HasSuffix(amp.commands(), "C") })
}

func TestDeviceMeterWhileTransmitting(t *testing.T) {
	fastTiming(t)
	amp := newFakeAmp(t)
	amp.set(func(a *fakeAmp) { a.operate, a.ptt = true, true })
	d := New(amp.addr(), false, false, nopLog{})
	var sink statusSink
	startDevice(t, d, &sink)

	waitFor(t, "meter frame", func() bool { st, _ := sink.get(); return st.FwdW == 1200 })
	st, _ := sink.get()
	// The long frame (firmware known from INFO) carries the plate current.
	if st.RflW != 20 || st.DriveW != 50 || st.PlateMA != 700 || st.FreqKHz != 14074 || !st.PTT {
		t.Fatalf("status = %+v", st)
	}
}

func TestDeviceSetModeDisabled(t *testing.T) {
	fastTiming(t)
	amp := newFakeAmp(t)
	d := New(amp.addr(), false, false, nopLog{})
	var sink statusSink
	startDevice(t, d, &sink)
	waitFor(t, "login", func() bool { _, n := sink.get(); return n > 0 })

	if err := d.SetMode("operate"); !errors.Is(err, ErrControlDisabled) {
		t.Fatalf("SetMode = %v, want ErrControlDisabled", err)
	}
	if strings.Contains(amp.commands(), "O") {
		t.Fatal("operate command sent with control disabled")
	}
}

func TestDeviceSetModeToggleOnlyWhenNeeded(t *testing.T) {
	fastTiming(t)
	amp := newFakeAmp(t)
	d := New(amp.addr(), true, false, nopLog{})
	var sink statusSink
	startDevice(t, d, &sink)
	waitFor(t, "login", func() bool { _, n := sink.get(); return n > 0 })

	if err := d.SetMode("standby"); err != nil {
		t.Fatalf("SetMode standby: %v", err)
	}
	if strings.Contains(amp.commands(), "O") {
		t.Fatal("O sent although the amp is already in standby")
	}
	if err := d.SetMode("operate"); err != nil {
		t.Fatalf("SetMode operate: %v", err)
	}
	waitFor(t, "operate", func() bool { st, _ := sink.get(); return st.Operate })
	if n := strings.Count(amp.commands(), "O"); n != 1 {
		t.Fatalf("O sent %d times, want 1", n)
	}
	// "O" toggles: repeated presses must not switch back.
	for i := 0; i < 3; i++ {
		if err := d.SetMode("operate"); err != nil {
			t.Fatalf("repeated SetMode operate: %v", err)
		}
	}
	if err := d.SetMode("standby"); err == nil {
		t.Fatal("reversal accepted while the first change is in progress")
	}
	if n := strings.Count(amp.commands(), "O"); n != 1 {
		t.Fatalf("O sent %d times after repeated presses, want 1", n)
	}
	if err := d.SetMode("bypass"); err == nil {
		t.Fatal("unknown mode accepted")
	}
}

func TestDeviceSetModeRefusedWhileTransmitting(t *testing.T) {
	fastTiming(t)
	amp := newFakeAmp(t)
	amp.set(func(a *fakeAmp) { a.operate, a.ptt = true, true })
	d := New(amp.addr(), true, false, nopLog{})
	var sink statusSink
	startDevice(t, d, &sink)
	waitFor(t, "login", func() bool { _, n := sink.get(); return n > 0 })
	if err := d.SetMode("standby"); err == nil {
		t.Fatal("mode change accepted while transmitting")
	}
}

func TestDevicePasswordPrompt(t *testing.T) {
	fastTiming(t)
	amp := newFakeAmp(t)
	amp.set(func(a *fakeAmp) { a.banner = "\n\rPassword ? " })
	d := New(amp.addr(), false, false, nopLog{})
	var sink statusSink
	_, done := startDevice(t, d, &sink)
	if err := <-done; !errors.Is(err, ErrPassword) {
		t.Fatalf("Run = %v, want ErrPassword", err)
	}
}

func TestDeviceHardFaultBannerIsReportedNotReset(t *testing.T) {
	fastTiming(t)
	amp := newFakeAmp(t)
	amp.set(func(a *fakeAmp) { a.banner = "HF;" })
	d := New(amp.addr(), false, false, nopLog{})
	var sink statusSink
	startDevice(t, d, &sink)
	waitFor(t, "login", func() bool { _, n := sink.get(); return n > 0 })
	st, _ := sink.get()
	if !st.HardFault {
		t.Fatalf("hard fault not reported: %+v", st)
	}
	if strings.Contains(amp.commands(), "^") {
		t.Fatal("bridge sent the remote hard-fault reset")
	}
}

func TestDeviceSilenceEndsSession(t *testing.T) {
	fastTiming(t)
	amp := newFakeAmp(t)
	d := New(amp.addr(), false, false, nopLog{})
	var sink statusSink
	_, done := startDevice(t, d, &sink)
	waitFor(t, "login", func() bool { _, n := sink.get(); return n > 0 })
	amp.set(func(a *fakeAmp) { a.silent = true })
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "no data") {
			t.Fatalf("Run = %v, want silence error", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("silent amplifier did not end the session")
	}
}

func TestDeviceWithoutInfoUsesShortFrame(t *testing.T) {
	fastTiming(t)
	amp := newFakeAmp(t)
	amp.set(func(a *fakeAmp) { a.noInfo = true })
	d := New(amp.addr(), false, false, nopLog{})
	var sink statusSink
	startDevice(t, d, &sink)
	waitFor(t, "login", func() bool { _, n := sink.get(); return n > 0 })
	st, _ := sink.get()
	if st.HasInfo {
		t.Fatal("info reported without INFO reply")
	}
}

func TestDeviceDialFailure(t *testing.T) {
	fastTiming(t)
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln.Addr().String()
	ln.Close()
	d := New(addr, false, false, nopLog{})
	if err := d.Run(context.Background(), func(Status) {}); err == nil || !strings.Contains(err.Error(), "dial") {
		t.Fatalf("Run = %v, want dial error", err)
	}
}

func TestDeviceSetPower(t *testing.T) {
	d := New("unused", false, false, nopLog{})
	if err := d.SetPower("on"); !errors.Is(err, ErrPowerDisabled) {
		t.Fatalf("SetPower = %v, want ErrPowerDisabled", err)
	}
	for _, c := range []struct {
		name, power, sent string
		st                Status
		fail              bool
	}{
		{"on from off", "on", "Y", Status{Known: true}, false},
		{"on while on", "on", "", Status{Known: true, PowerOn: true}, false},
		{"on while warming up", "on", "", Status{Known: true, PowerOn: true, WarmupS: 9}, false},
		{"on during cool-down", "on", "Y", Status{Known: true, PowerOn: true, Cooling: true}, false},
		{"on with a hard fault", "on", "", Status{Known: true, HardFault: true}, true},
		{"off from standby", "off", "Z", Status{Known: true, PowerOn: true}, false},
		{"off from operate", "off", "Z", Status{Known: true, PowerOn: true, Operate: true}, false},
		{"off while warming up", "off", "Z", Status{Known: true, PowerOn: true, WarmupS: 9}, false},
		{"off during cool-down", "off", "", Status{Known: true, PowerOn: true, Cooling: true}, false},
		{"off while off", "off", "", Status{Known: true}, false},
		{"off while transmitting", "off", "", Status{Known: true, PowerOn: true, Operate: true, PTT: true}, true},
		{"state unknown", "on", "", Status{}, true},
		{"bad value", "toggle", "", Status{Known: true}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			local, remote := net.Pipe()
			defer remote.Close()
			got := make(chan string, 1)
			go func() {
				b, _ := io.ReadAll(remote)
				got <- string(b)
			}()
			d := New("unused", false, false, nopLog{})
			d.AllowPower, d.conn, d.st, d.session = true, local, c.st, true
			for i := 0; i < 2; i++ { // a repeated press sends nothing more
				if err := d.SetPower(c.power); (err != nil) != c.fail {
					t.Errorf("SetPower = %v, want failure %v", err, c.fail)
				}
			}
			local.Close()
			if s := <-got; s != c.sent {
				t.Errorf("sent %q, want %q", s, c.sent)
			}
		})
	}
}
