package aziloop

import (
	"context"
	"errors"
	"fmt"
	"net"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeAzi answers the API on a local UDP port as the app does.
type fakeAzi struct {
	pc net.PacketConn

	mu     sync.Mutex
	st     Status
	got    []string // the SET frames
	lose   int      // the next datagrams that get no answer
	silent bool
	split  bool        // the answer comes in two datagrams
	setAt  []time.Time // when each SET frame came
}

func newFake(t *testing.T) *fakeAzi {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeAzi{pc: pc, st: Status{Power: true, Mode: ModeK9AY, Az: 90, AttenDB: 6}}
	t.Cleanup(func() { pc.Close() })
	go f.serve()
	return f
}

func (f *fakeAzi) serve() {
	buf := make([]byte, 2048)
	for {
		n, from, err := f.pc.ReadFrom(buf)
		if err != nil {
			return
		}
		for _, fr := range parseFrames(buf[:n]) {
			r := f.answer(fr)
			if f.inHalves() && len(r) > 4 {
				_, _ = f.pc.WriteTo([]byte(r[:4]), from)
				time.Sleep(5 * time.Millisecond)
				r = r[4:]
			}
			if r != "" {
				_, _ = f.pc.WriteTo([]byte(r), from)
			}
		}
	}
}

func (f *fakeAzi) answer(fr frame) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.silent {
		return ""
	}
	if f.lose > 0 {
		f.lose--
		return ""
	}
	if fr[0] == "GET" {
		switch fr[1] {
		case "HEAD":
			return fmt.Sprintf("{%s,%03d}", f.st.Mode, f.st.Az)
		case "POWR":
			return "{POWR," + truOff(f.st.Power) + "}"
		case "PRMP":
			return "{PRMP," + truOff(f.st.Preamp) + "}"
		case "ATTN":
			if f.st.Isolated {
				return "{ATTN,INF}"
			}
			return fmt.Sprintf("{ATTN,%03d}", f.st.AttenDB)
		}
		return ""
	}
	noun, v := fr[1], fr[3]
	f.got = append(f.got, noun+"="+v)
	f.setAt = append(f.setAt, time.Now())
	switch noun {
	case ModeK9AY, ModeLoop:
		f.st.Mode = noun
		f.st.Az, _ = azimuth(v)
	case "PRMP":
		f.st.Preamp = v == "TRU"
	case "POWR":
		f.st.Power = v == "TRU"
	case "ATTN":
		f.st.AttenDB, f.st.Isolated, _ = atten(v)
	}
	return "{" + noun + "," + v + "}"
}

func (f *fakeAzi) set(g func())   { f.mu.Lock(); defer f.mu.Unlock(); g() }
func (f *fakeAzi) inHalves() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.split }
func (f *fakeAzi) sets() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.got, " ")
}

// start runs a Device against the fake and returns it with the last status.
func start(t *testing.T, f *fakeAzi) (d *Device, last func() Status, ended chan error) {
	t.Helper()
	d = New(f.pc.LocalAddr().String(), 20*time.Millisecond, nil)
	d.wait, d.gap = 50*time.Millisecond, 30*time.Millisecond
	var mu sync.Mutex
	var st Status
	first := make(chan struct{})
	var once sync.Once
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ended = make(chan error, 1)
	go func() {
		ended <- d.Run(ctx, func(s Status) { mu.Lock(); st = s; mu.Unlock(); once.Do(func() { close(first) }) })
	}()
	select {
	case <-first:
	case <-time.After(5 * time.Second):
		t.Fatal("no status")
	}
	return d, func() Status { mu.Lock(); defer mu.Unlock(); return st }, ended
}

func TestParseFrames(t *testing.T) {
	got := parseFrames([]byte("noise {k9ay, 270}TRU}{ST{ATTN,inf}\r\n{STAT,TRU"))
	want := []frame{{"K9AY", "270"}, {"ATTN", "INF"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestStatusReads(t *testing.T) {
	read := func(get, answer string, st *Status) error {
		for _, r := range statusReads {
			if r.get == get {
				return r.read(parseFrames([]byte(answer))[0], st)
			}
		}
		t.Fatalf("no request %s", get)
		return nil
	}
	var st Status
	for get, answer := range map[string]string{"HEAD": "{LOOP,185}", "POWR": "{POWR,TRU}", "PRMP": "{PRMP,OFF}", "ATTN": "{ATTN,INF}"} {
		if err := read(get, answer, &st); err != nil {
			t.Fatal(err)
		}
	}
	if want := (Status{Power: true, Mode: ModeLoop, Az: 185, Isolated: true}); st != want {
		t.Fatalf("got %+v, want %+v", st, want)
	}
	for get, answer := range map[string]string{"HEAD": "{K9AY,UNK}", "POWR": "{POWR,UNK}", "PRMP": "{PRMP,YES}", "ATTN": "{ATTN,007}"} {
		if err := read(get, answer, &st); err == nil {
			t.Errorf("%s gave no error", answer)
		}
	}
}

// A heading keeps the mode, and a mode keeps the heading.
func TestCommands(t *testing.T) {
	f := newFake(t)
	d, last, _ := start(t, f)
	for _, err := range []error{d.SetAzimuth(235), d.SetMode(ModeLoop), d.SetAzimuth(5), d.SetPreamp(true), d.SetAttenuator(18), d.SetPower(false)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	if got, want := f.sets(), "K9AY=235 LOOP=235 LOOP=005 PRMP=TRU ATTN=018 POWR=OFF"; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
	if want := (Status{Mode: ModeLoop, Az: 5, Preamp: true, AttenDB: 18}); last() != want {
		t.Fatalf("status %+v, want %+v", last(), want)
	}
}

func TestACommandTurnsThePowerOnFirst(t *testing.T) {
	f := newFake(t)
	f.set(func() { f.st.Power = false })
	d, _, _ := start(t, f)
	if err := d.SetAzimuth(40); err != nil {
		t.Fatal(err)
	}
	if got := f.sets(); got != "POWR=TRU K9AY=040" {
		t.Fatalf("got %s", got)
	}
}

func TestALostDatagramIsSentAgain(t *testing.T) {
	f := newFake(t)
	d, last, _ := start(t, f)
	f.set(func() { f.lose = 2 })
	if err := d.SetAzimuth(300); err != nil || last().Az != 300 {
		t.Fatalf("az %d, %v", last().Az, err)
	}
}

func TestAnAnswerInTwoDatagrams(t *testing.T) {
	f := newFake(t)
	f.set(func() { f.split = true })
	d, last, _ := start(t, f)
	if err := d.SetAzimuth(300); err != nil || last().Az != 300 {
		t.Fatalf("az %d, %v", last().Az, err)
	}
	if got := f.sets(); got != "K9AY=300" {
		t.Fatalf("got %s: the command went out more than once", got)
	}
}

// Each command to the loop unit leaves a gap, also after the power.
func TestCommandsLeaveAGap(t *testing.T) {
	f := newFake(t)
	f.set(func() { f.st.Power = false })
	d, _, _ := start(t, f)
	for _, az := range []int{5, 10} {
		if err := d.SetAzimuth(az); err != nil {
			t.Fatal(err)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.setAt) != 3 {
		t.Fatalf("%d commands, want POWR and two headings", len(f.setAt))
	}
	for i := 1; i < len(f.setAt); i++ {
		if g := f.setAt[i].Sub(f.setAt[i-1]); g < 25*time.Millisecond {
			t.Errorf("command %d came after %v", i, g)
		}
	}
}

// A change in the AziLoop app shows at the next poll.
func TestAChangeInTheAppShows(t *testing.T) {
	f := newFake(t)
	_, last, _ := start(t, f)
	f.set(func() { f.st.Az = 10 })
	for end := time.Now().Add(2 * time.Second); last().Az != 10; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the change does not show")
		}
	}
}

func TestRunEndsWhenNothingAnswers(t *testing.T) {
	f := newFake(t)
	d, _, ended := start(t, f)
	f.set(func() { f.silent = true })
	select {
	case err := <-ended:
		if !errors.Is(err, ErrOffline) {
			t.Fatalf("got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not end")
	}
	if err := d.SetAzimuth(5); !errors.Is(err, ErrOffline) {
		t.Fatalf("a command while offline gave %v", err)
	}
}
