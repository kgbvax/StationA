package om

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"
)

// Logger is the minimal logging surface the device uses.
type Logger interface {
	Infof(format string, args ...any)
	Warnf(format string, args ...any)
	Errorf(format string, args ...any)
	Debugf(format string, args ...any)
}

// ErrPassword means the XPort asks for a telnet password. The vendor
// program gives up in this case too; the bridge cannot log in.
var ErrPassword = errors.New("XPort asks for a password; remove the XPort telnet password")

// ErrControlDisabled is returned by SetMode while [control] allow_mode is off.
var ErrControlDisabled = errors.New("mode control disabled ([control] allow_mode = false)")

// ErrPowerDisabled is returned by SetPower while [control] allow_power is off.
var ErrPowerDisabled = errors.New("power control disabled ([control] allow_power = false)")

// Timing. Vars, not consts, so tests can shorten them.
var (
	dialTimeout    = 5 * time.Second
	bannerWait     = 500 * time.Millisecond // vendor: wait 500 ms, then read
	replyTimeout   = 2 * time.Second
	statusInterval = time.Second            // "?" poll
	slowEvery      = 5                      // "T" and "F" every 5th status poll
	meterInterval  = 250 * time.Millisecond // "I" poll while transmitting (vendor: 250 ms)
	silenceLimit   = 10 * time.Second       // no data for this long ends the session
	writeTimeout   = 2 * time.Second
	modeHold       = time.Second           // after "O": no second toggle for this long
	cmdGap         = 20 * time.Millisecond // gap between back-to-back commands (vendor: 20 ms)
)

// Device is one OM Power amplifier reached over its XPort data tunnel.
type Device struct {
	addr      string
	allowMode bool
	// AllowPower enables SetPower. Set it before Run.
	AllowPower bool
	debug      bool
	log        Logger

	wmu  sync.Mutex // guards conn and every write
	conn net.Conn

	smu     sync.Mutex // guards st and session
	st      Status
	session bool

	mmu         sync.Mutex // serializes SetMode and SetPower; guards the fields below
	modeSent    string
	modeSentAt  time.Time
	powerSent   string
	powerSentAt time.Time
}

// New returns a Device for addr ("host:port").
func New(addr string, allowMode, debug bool, log Logger) *Device {
	return &Device{addr: addr, allowMode: allowMode, debug: debug, log: log}
}

// Addr returns the amplifier address.
func (d *Device) Addr() string { return d.addr }

// Run connects, logs in and polls the amplifier until the link breaks or ctx
// ends. onStatus receives a Status copy after the login and after every
// change. Run always returns a non-nil error.
func (d *Device) Run(ctx context.Context, onStatus func(Status)) error {
	var dialer net.Dialer
	dctx, cancel := context.WithTimeout(ctx, dialTimeout)
	conn, err := dialer.DialContext(dctx, "tcp", d.addr)
	cancel()
	if err != nil {
		return fmt.Errorf("dial %s: %w", d.addr, err)
	}
	d.wmu.Lock()
	d.conn = conn
	d.wmu.Unlock()
	d.smu.Lock()
	d.st, d.session = Status{}, false
	d.smu.Unlock()

	sctx, stop := context.WithCancel(ctx)
	defer stop()
	data := make(chan []byte, 64)
	rerr := make(chan error, 1)
	done := make(chan struct{})
	defer close(done)
	go d.readLoop(conn, data, rerr, done)

	s := &session{d: d, ctx: sctx, data: data, rerr: rerr, p: NewParser(), onStatus: onStatus, lastRx: time.Now()}
	err = s.run()

	if ctx.Err() != nil && d.isSession() {
		d.write("C") // end the remote session, as the vendor program does
	}
	d.smu.Lock()
	d.session = false
	d.smu.Unlock()
	d.wmu.Lock()
	d.conn = nil
	d.wmu.Unlock()
	_ = conn.Close()
	return err
}

// readLoop forwards conn data until a read fails. done ends it when the
// session is over and nobody drains data any more.
func (d *Device) readLoop(conn net.Conn, data chan<- []byte, rerr chan<- error, done <-chan struct{}) {
	buf := make([]byte, 4096)
	for {
		n, err := conn.Read(buf)
		if n > 0 {
			b := append([]byte(nil), buf[:n]...)
			if d.debug {
				d.log.Debugf("amp <- %q", b)
			}
			select {
			case data <- b:
			case <-done:
				return
			}
		}
		if err != nil {
			rerr <- err // buffered: never blocks
			return
		}
	}
}

func (d *Device) isSession() bool {
	d.smu.Lock()
	defer d.smu.Unlock()
	return d.session
}

// write sends one command.
func (d *Device) write(cmd string) error {
	d.wmu.Lock()
	defer d.wmu.Unlock()
	if d.conn == nil {
		return errors.New("not connected")
	}
	if d.debug {
		d.log.Debugf("amp -> %q", cmd)
	}
	_ = d.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	_, err := d.conn.Write([]byte(cmd))
	return err
}

// SetMode switches between "operate" and "standby". The protocol has one
// operate key ("O"), which the vendor program uses as a toggle; SetMode sends
// it only when the current mode differs from the target. "O" toggles, so for
// modeHold after a send no second one follows: a repeated press before the
// new status arrives must not undo the first.
func (d *Device) SetMode(mode string) error {
	if mode != "operate" && mode != "standby" {
		return fmt.Errorf("unknown mode %q", mode)
	}
	if !d.allowMode {
		return ErrControlDisabled
	}
	d.mmu.Lock()
	defer d.mmu.Unlock()
	if time.Since(d.modeSentAt) < modeHold {
		if mode == d.modeSent {
			return nil
		}
		return fmt.Errorf("change to %s still in progress", d.modeSent)
	}
	d.smu.Lock()
	st, ok := d.st, d.session && d.st.Known
	d.smu.Unlock()
	switch {
	case !ok:
		return errors.New("amplifier state not known yet")
	case !st.PowerOn || st.WarmupS > 0 || st.Cooling:
		return errors.New("PA is not powered up")
	case st.HardFault:
		return fmt.Errorf("PA in %s", st.Fault)
	case st.PTT:
		return errors.New("PA is transmitting")
	case st.Operate == (mode == "operate"):
		return nil
	}
	if err := d.write("O"); err != nil {
		return err
	}
	d.modeSent, d.modeSentAt = mode, time.Now()
	return nil
}

// SetPower switches the amplifier softly "on" or "off", with the commands of
// the vendor program's power button: "Y" starts the warm-up (and restarts from
// a cool-down), "Z" switches off (the amplifier cools down by itself first)
// or cancels the warm-up.
func (d *Device) SetPower(power string) error {
	if power != "on" && power != "off" {
		return fmt.Errorf("unknown power state %q", power)
	}
	if !d.AllowPower {
		return ErrPowerDisabled
	}
	d.mmu.Lock()
	defer d.mmu.Unlock()
	if time.Since(d.powerSentAt) < modeHold {
		if power == d.powerSent {
			return nil
		}
		return fmt.Errorf("power %s still in progress", d.powerSent)
	}
	d.smu.Lock()
	st, ok := d.st, d.session && d.st.Known
	d.smu.Unlock()
	if !ok {
		return errors.New("amplifier state not known yet")
	}
	running := (st.PowerOn || st.WarmupS > 0) && !st.Cooling
	if running == (power == "on") {
		return nil
	}
	cmd := "Y"
	if power == "off" {
		cmd = "Z"
	}
	switch {
	case power == "off" && st.PTT:
		return errors.New("PA is transmitting")
	case power == "on" && st.HardFault:
		return fmt.Errorf("PA in %s", st.Fault)
	}
	if err := d.write(cmd); err != nil {
		return err
	}
	d.powerSent, d.powerSentAt = power, time.Now()
	return nil
}

// session is the state of one connection.
type session struct {
	d        *Device
	ctx      context.Context
	data     <-chan []byte
	rerr     <-chan error
	p        *Parser
	onStatus func(Status)
	lastRx   time.Time
}

func (s *session) run() error {
	if err := s.login(); err != nil {
		return err
	}
	status := time.NewTicker(statusInterval)
	defer status.Stop()
	meter := time.NewTicker(meterInterval)
	defer meter.Stop()
	polls := 0
	for {
		select {
		case <-s.ctx.Done():
			return s.ctx.Err()
		case err := <-s.rerr:
			return fmt.Errorf("read: %w", err)
		case b := <-s.data:
			s.feed(b, nil)
		case <-meter.C:
			if s.snapshot().PTT {
				if err := s.d.write("I"); err != nil {
					return fmt.Errorf("write: %w", err)
				}
			}
		case now := <-status.C:
			if now.Sub(s.lastRx) > silenceLimit {
				return fmt.Errorf("no data from the amplifier for %s", silenceLimit)
			}
			s.age(now)
			polls++
			cmds := []string{"?"}
			if polls%slowEvery == 0 {
				cmds = append(cmds, "T", "F")
			}
			for i, c := range cmds {
				if i > 0 {
					time.Sleep(cmdGap)
				}
				if err := s.d.write(c); err != nil {
					return fmt.Errorf("write: %w", err)
				}
			}
		}
	}
}

// login runs the vendor connect sequence (protocol doc, "Connect sequence"),
// without the remote hard-fault reset: a hard fault is reported, not cleared.
func (s *session) login() error {
	// 1. Banner: whatever the amplifier says in the first 500 ms.
	if err := s.collect(bannerWait); err != nil {
		return err
	}
	if strings.Contains(string(s.p.Pending()), "Password ?") {
		return ErrPassword
	}
	// 2. Open the remote session. "C" appears to toggle the session, so a
	// session left open by an earlier client takes a second "C".
	var ok bool
	for i := 0; i < 3 && !ok; i++ {
		if err := s.d.write("C"); err != nil {
			return fmt.Errorf("write: %w", err)
		}
		var err error
		if ok, err = s.await("CON", replyTimeout); err != nil {
			return err
		}
	}
	if !ok {
		return s.withFault("no CON; reply to the session request")
	}
	s.d.smu.Lock()
	s.d.session = true
	s.d.smu.Unlock()
	// 3. Status snapshot.
	if err := s.d.write("?"); err != nil {
		return fmt.Errorf("write: %w", err)
	}
	ok, err := s.await("ST", replyTimeout)
	if err != nil {
		return err
	}
	if !ok {
		return s.withFault("no ST status reply")
	}
	// 4. Amplifier info (optional: older firmware may not answer).
	time.Sleep(cmdGap)
	if err := s.d.write("1"); err != nil {
		return fmt.Errorf("write: %w", err)
	}
	if ok, err := s.await("INFO:", replyTimeout); err != nil {
		return err
	} else if !ok {
		s.d.log.Warnf("no INFO reply; using the short meter frame and the configured model")
	}
	st := s.snapshot()
	if st.HasInfo {
		s.p.LongFrame = true
		if st.Model != "" && !IsSmallModel(st.Model) {
			s.p.PlateScale = 20
		}
		s.d.log.Infof("amplifier model %q serial %s firmware %s, operating counter %d", st.Model, st.Serial, st.Firmware, st.Hours)
		if st.Hours < 0 {
			s.d.log.Warnf("amplifier reports a negative operating counter: EEPROM problem")
		}
	}
	s.onStatus(st)
	return nil
}

// withFault builds a login error that carries a reported fault.
func (s *session) withFault(msg string) error {
	if f := s.snapshot().Fault; f != "" {
		return fmt.Errorf("%s (amplifier reports %s)", msg, f)
	}
	return errors.New(msg)
}

// collect processes incoming data for d.
func (s *session) collect(d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return s.ctx.Err()
		case err := <-s.rerr:
			return fmt.Errorf("read: %w", err)
		case b := <-s.data:
			s.feed(b, nil)
		case <-t.C:
			return nil
		}
	}
}

// await processes incoming data until a token with the given prefix arrives
// (true) or the timeout ends (false).
func (s *session) await(prefix string, d time.Duration) (bool, error) {
	t := time.NewTimer(d)
	defer t.Stop()
	var hit bool
	match := func(m Msg) {
		if strings.HasPrefix(m.Token, prefix) {
			hit = true
		}
	}
	for {
		select {
		case <-s.ctx.Done():
			return false, s.ctx.Err()
		case err := <-s.rerr:
			return false, fmt.Errorf("read: %w", err)
		case b := <-s.data:
			s.feed(b, match)
			if hit {
				return true, nil
			}
		case <-t.C:
			return false, nil
		}
	}
}

// feed parses data, applies it to the status and reports changes.
func (s *session) feed(b []byte, each func(Msg)) {
	now := time.Now()
	s.lastRx = now
	msgs := s.p.Feed(b)
	if len(msgs) == 0 {
		return
	}
	s.d.smu.Lock()
	for _, m := range msgs {
		if m.Meter != nil {
			s.d.st.ApplyMeter(m.Meter)
		} else if !s.d.st.Apply(m.Token, now) {
			s.d.log.Debugf("unknown token %q", m.Token)
		}
	}
	st, live := s.d.st, s.d.session
	s.d.smu.Unlock()
	if each != nil {
		for _, m := range msgs {
			each(m)
		}
	}
	if live && st.Known {
		s.onStatus(st)
	}
}

func (s *session) age(now time.Time) {
	s.d.smu.Lock()
	before := s.d.st
	s.d.st.Age(now)
	st, changed := s.d.st, before.Fault != s.d.st.Fault || before.Warning != s.d.st.Warning
	s.d.smu.Unlock()
	if changed {
		s.onStatus(st)
	}
}

func (s *session) snapshot() Status {
	s.d.smu.Lock()
	defer s.d.smu.Unlock()
	return s.d.st
}
