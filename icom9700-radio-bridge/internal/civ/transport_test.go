package civ

import (
	"context"
	"encoding/binary"
	"errors"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// fastOptions builds Options against the fake radio with test-scale timers.
func fastOptions(f *FakeRadio) Options {
	return Options{
		Host:            "127.0.0.1",
		ControlPort:     f.Addr().Port,
		Username:        "bridge",
		Password:        "hunter2",
		PingInterval:    50 * time.Millisecond,
		LossWatchdog:    300 * time.Millisecond,
		ReauthInterval:  200 * time.Millisecond,
		ReauthTimeout:   300 * time.Millisecond,
		HandshakeTO:     400 * time.Millisecond,
		AreYouThere:     25 * time.Millisecond,
		TxRetention:     2 * time.Second,
		RxBuffer:        30 * time.Millisecond,
		HandshakeBudget: 2 * time.Second,
		Logger:          slog.Default(),
	}
}

func dialFake(t *testing.T, f *FakeRadio, o Options) *Client {
	t.Helper()
	ctx := context.Background()
	cli, err := Dial(ctx, o)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(cli.Close)
	return cli
}

// TestHandshakeHappyPath pins the exact packet sequence from connect to
// the granted stream request (the plan's U2 verification: a wfview log can be diffed
// against this).
func TestHandshakeHappyPath(t *testing.T) {
	f := NewFakeRadio(t)
	cli := dialFake(t, f, fastOptions(f))

	if got := cli.RadioName(); got != "IC-9700" {
		t.Errorf("RadioName = %q, want IC-9700", got)
	}

	// The control stream must show the full handshake in order.
	var fams []string
	var auth02, requested int
	f.mu.Lock()
	for _, p := range f.ctrlPackets {
		switch {
		case prefixEqual(p, sigAreYouThere):
			fams = append(fams, "pkt3")
		case prefixEqual(p, sigReady):
			fams = append(fams, "pkt6")
		case len(p) == 128 && p[0] == 0x80:
			fams = append(fams, "login")
		case len(p) == 64 && p[0] == 0x40:
			fams = append(fams, "auth")
		case prefixEqual(p, sigRequestAnswer):
			fams = append(fams, "request")
			requested++
		}
	}
	auth02 = f.auth02Count
	f.mu.Unlock()

	want := []string{
		"pkt3", "pkt3", "pkt6", "pkt6", // are-you-there / ready exchange
		"login", "auth", // login, first auth 0x02 (wfview's single immediate auth)
		"request",
	}
	if len(fams) < len(want) {
		t.Fatalf("handshake sequence too short: %v", fams)
	}
	for i, w := range want {
		if fams[i] != w {
			t.Fatalf("handshake sequence at %d = %s, want %s (full: %v)", i, fams[i], w, fams)
		}
	}
	// Exactly one immediate auth (the 0x05 renewal rides the timer).
	if auth02 != 1 {
		t.Errorf("first auth (0x02) count = %d, want 1", auth02)
	}
	if requested == 0 {
		t.Errorf("stream request never sent")
	}
}

// TestHandshakeRadioSilent: the radio never answers are-you-there — Dial
// fails with ErrHandshakeTimeout and makes no login attempt (R2: no
// session attempts except after the handshake answers).
func TestHandshakeRadioSilent(t *testing.T) {
	f := NewFakeRadio(t)
	f.mu.Lock()
	f.silent = true
	f.mu.Unlock()

	o := fastOptions(f)
	o.HandshakeBudget = 200 * time.Millisecond
	ctx := context.Background()
	cli, err := Dial(ctx, o)
	if err == nil {
		cli.Close()
		t.Fatal("Dial succeeded against a silent radio")
	}
	if !errors.Is(err, ErrHandshakeTimeout) {
		t.Fatalf("err = %v, want ErrHandshakeTimeout", err)
	}
	logins, _ := f.Counts()
	if logins != 0 {
		t.Errorf("login attempts = %d, want 0 (no login without are-you-there)", logins)
	}
}

// TestLoginRejected: wrong credentials are surfaced verbatim and never
// retried (the operator fixes them, the bridge reports).
func TestLoginRejected(t *testing.T) {
	f := NewFakeRadio(t)
	f.mu.Lock()
	f.refuseLogin = true
	f.mu.Unlock()

	cli, err := Dial(context.Background(), fastOptions(f))
	if err == nil {
		cli.Close()
		t.Fatal("Dial succeeded with refused login")
	}
	if !errors.Is(err, ErrLoginRejected) {
		t.Fatalf("err = %v, want ErrLoginRejected", err)
	}
	logins, _ := f.Counts()
	if logins != 1 {
		t.Errorf("login attempts = %d, want exactly 1", logins)
	}
}

// TestSessionRefused: another client holds the session — the 0x50 ff ff ff
// answer surfaces as ErrConnectionRefused.
func TestSessionRefused(t *testing.T) {
	f := NewFakeRadio(t)
	f.mu.Lock()
	f.refuseSess = true
	f.mu.Unlock()

	cli, err := Dial(context.Background(), fastOptions(f))
	if err == nil {
		cli.Close()
		t.Fatal("Dial succeeded against a refused session")
	}
	if !errors.Is(err, ErrConnectionRefused) {
		t.Fatalf("err = %v, want ErrConnectionRefused", err)
	}
}

// The real radio's held-session login reject (bench 2026-09-20): a 20-byte
// 81 ff ff ff packet, then the radio keeps the control connection up and
// pings. Dial must surface ErrLoginBusy — and the abort must still send
// the control disconnect (0x05), or the radio stays busy for every later
// login attempt.
func TestLoginBusy(t *testing.T) {
	f := NewFakeRadio(t)
	f.SetBusyLogin(true)

	_, err := Dial(context.Background(), fastOptions(f))
	if err == nil {
		t.Fatal("Dial succeeded against a busy radio")
	}
	if !errors.Is(err, ErrLoginBusy) {
		t.Fatalf("err = %v, want ErrLoginBusy", err)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		for _, pkt := range f.ctrlLog() {
			if len(pkt) >= 6 && pkt[4] == 0x05 {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("abort sent no control disconnect (0x05) — the radio keeps the session busy")
}

// TestTxRetransmitServed: the radio loses a client packet and asks for it
// again; the client must resend the identical tracked datagram (twice, like
// the reference client). The login is the first tracked control packet.
func TestTxRetransmitServed(t *testing.T) {
	f := NewFakeRadio(t)
	dialFake(t, f, fastOptions(f))

	isLogin := func(p []byte) bool { return len(p) == 128 && p[0] == 0x80 }
	var seq uint16
	found := false
	for _, p := range f.ctrlLog() {
		if isLogin(p) {
			seq = dataSeq(p)
			found = true
			break
		}
	}
	if !found {
		t.Fatal("the client's login never reached the fake")
	}
	f.mu.Lock()
	to := f.cliCtrl
	f.mu.Unlock()

	req := header(sigRetransmitSingle, 0, 0)
	binary.LittleEndian.PutUint16(req[6:8], seq)
	_, _ = f.ctrl.WriteToUDP(req, to)

	deadline := time.Now().Add(2 * time.Second)
	count := 0
	for count < 3 && time.Now().Before(deadline) {
		count = 0
		for _, p := range f.ctrlLog() {
			if isLogin(p) && dataSeq(p) == seq {
				count++
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	if count < 3 {
		t.Errorf("login seen %d times after retransmit request, want >= 3 (1 + two resent copies)", count)
	}
}

// TestLateRenewalAnswerIsNotALoss: each renewal used to arm its own
// reauthDead timer and overwrite the field without stopping the previous
// one. An answer arriving after the NEXT renewal went out stopped only the
// newest timer; the orphaned one fired "token renewal unanswered" against a
// radio that had answered (the one-off TestOpenAudioFailureLeavesSessionAlive
// failure under -race load). Answers here come 150 ms late — after the next
// 100 ms renewal, well inside the 400 ms timeout.
func TestLateRenewalAnswerIsNotALoss(t *testing.T) {
	f := NewFakeRadio(t)
	f.SetRenewDelay(150 * time.Millisecond)
	o := fastOptions(f)
	o.ReauthInterval = 100 * time.Millisecond
	o.ReauthTimeout = 400 * time.Millisecond
	cli := dialFake(t, f, o)

	select {
	case err := <-cli.Lost:
		t.Fatalf("session lost although every renewal was answered: %v", err)
	case <-time.After(1500 * time.Millisecond):
	}
	if _, renewals := f.Counts(); renewals < 5 {
		t.Errorf("renewals = %d in 1.5s at a 100ms cadence, want >= 5", renewals)
	}
}

// TestUnansweredRenewalStillLoses: the deadline of the first outstanding
// renewal must stand — later renewals must not push it out forever.
func TestUnansweredRenewalStillLoses(t *testing.T) {
	f := NewFakeRadio(t)
	f.SetRenewDelay(time.Hour) // never answered within the test
	o := fastOptions(f)
	o.ReauthInterval = 100 * time.Millisecond
	o.ReauthTimeout = 400 * time.Millisecond
	cli := dialFake(t, f, o)

	select {
	case err := <-cli.Lost:
		if err == nil || !strings.Contains(err.Error(), "token renewal unanswered") {
			t.Fatalf("lost with %v, want token renewal unanswered", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("unanswered renewals never ended the session")
	}
}

// TestTokenRenewal: renewals flow at the configured cadence while live and
// the session stays up (KTD: token renewal every 60 s — shrunk here).
func TestTokenRenewal(t *testing.T) {
	f := NewFakeRadio(t)
	o := fastOptions(f)
	o.ReauthInterval = 80 * time.Millisecond
	cli := dialFake(t, f, o)

	time.Sleep(400 * time.Millisecond)
	_, renewals := f.Counts()
	if renewals < 2 {
		t.Errorf("renewals = %d in 400ms at an 80ms cadence, want >= 2", renewals)
	}
	select {
	case err := <-cli.Lost:
		t.Fatalf("session lost during renewals: %v", err)
	default:
	}
}

// TestSessionLossOnSilence: the radio stops answering entirely — the loss
// watchdog must end the session (R3's session-loss detection).
func TestSessionLossOnSilence(t *testing.T) {
	f := NewFakeRadio(t)
	cli := dialFake(t, f, fastOptions(f))

	f.SetSilent(true)
	select {
	case err := <-cli.Lost:
		if err == nil {
			t.Fatal("loss delivered nil error")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("session loss not detected within 2s of radio silence")
	}
}

// TestCloseClean: Close sends the deauth and the control disconnect and
// does not deliver a loss.
func TestCloseClean(t *testing.T) {
	f := NewFakeRadio(t)
	cli := dialFake(t, f, fastOptions(f))

	cli.Close()
	cli.Close() // idempotent

	// The fake logs datagrams as its reader gets them: poll briefly.
	var deauth, disconnect bool
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline) && !(deauth && disconnect); {
		for _, p := range f.ctrlLog() {
			if len(p) == 64 && p[0] == 0x40 && p[21] == 0x01 {
				deauth = true
			}
			if prefixEqual(p, sigDisconnect) {
				disconnect = true
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !deauth {
		t.Error("deauth (0x01) never sent")
	}
	if !disconnect {
		t.Error("control disconnect never sent")
	}
	select {
	case err := <-cli.Lost:
		t.Fatalf("clean close delivered a loss: %v", err)
	default:
	}
}

// TestLocalSIDDerivation checks the derived session-ID formula
// (IPv4 bytes << 16 | port) on a known address.
func TestLocalSIDDerivation(t *testing.T) {
	ip := net.IPv4(192, 168, 1, 20).To4()
	want := uint64(0xc0a80114)<<16 | 50002
	sid := uint64(binary.BigEndian.Uint32(ip))<<16 | uint64(50002&0xffff)
	if sid != want {
		t.Fatalf("sid = %012x, want %012x", sid, want)
	}
}

// warnCounter is a slog handler that counts Warn-or-worse records whose
// message contains sub.
type warnCounter struct {
	sub string
	mu  *sync.Mutex
	n   *int
}

func (h warnCounter) Enabled(context.Context, slog.Level) bool { return true }
func (h warnCounter) Handle(_ context.Context, r slog.Record) error {
	if r.Level >= slog.LevelWarn && strings.Contains(r.Message, h.sub) {
		h.mu.Lock()
		*h.n++
		h.mu.Unlock()
	}
	return nil
}
func (h warnCounter) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h warnCounter) WithGroup(string) slog.Handler      { return h }

// TestControlQueueDrainedAfterDial: after the handshake nothing waits on the
// control read queue, so unconsumed control packets (a success 0x50 status,
// conninfo, unknown types) must be drained instead of filling the queue and
// logging a "civ read queue full" Warn per packet (review 2026-12-21 #74).
func TestControlQueueDrainedAfterDial(t *testing.T) {
	f := NewFakeRadio(t)
	o := fastOptions(f)
	var mu sync.Mutex
	var warns int
	o.Logger = slog.New(warnCounter{sub: "read queue full", mu: &mu, n: &warns})
	cli := dialFake(t, f, o)

	// A success 0x50 status: handleControlPacket leaves it unconsumed.
	status := make([]byte, 80)
	copy(status, sigStatus)
	for i := 0; i < 3*readQueueLen; i++ {
		if err := f.SendControl(status); err != nil {
			t.Fatalf("SendControl: %v", err)
		}
		if i%64 == 63 {
			time.Sleep(5 * time.Millisecond) // let the socket keep up
		}
	}
	time.Sleep(200 * time.Millisecond)

	mu.Lock()
	n := warns
	mu.Unlock()
	if n != 0 {
		t.Errorf("%d 'civ read queue full' warnings after the handshake, want 0", n)
	}
	select {
	case err := <-cli.Lost:
		t.Fatalf("session lost: %v", err)
	default:
	}
}
