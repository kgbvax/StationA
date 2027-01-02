package aziloop

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"sync"
	"time"
)

// Timing of one request. UDP can lose a datagram, and every command of the
// API sets an absolute value, so the bridge can send it again.
const (
	replyWait = 500 * time.Millisecond
	attempts  = 3
	// cmdGap is the time between two SET commands that QuietRadio recommends.
	// The control box passes them on to the loop unit.
	cmdGap = 200 * time.Millisecond
)

// ErrOffline is the error of a command while the AziLoop does not answer.
var ErrOffline = errors.New("the AziLoop does not answer")

// Device is the link to the AziLoop API. Only one request is on the wire at
// a time.
type Device struct {
	addr  string
	poll  time.Duration
	debug func(format string, args ...any)
	wait  time.Duration
	gap   time.Duration

	mu      sync.Mutex // guards the fields below and the wire
	conn    net.Conn
	lastSet time.Time // when the last SET went out
	last    Status
	on      func(Status)
}

// New makes a Device for host:port. debug gets each frame, nil for none.
func New(addr string, poll time.Duration, debug func(string, ...any)) *Device {
	if debug == nil {
		debug = func(string, ...any) {}
	}
	return &Device{addr: addr, poll: poll, debug: debug, wait: replyWait, gap: cmdGap}
}

// Run connects and reads the status until the AziLoop does not answer or
// ctx ends. on hears each status. Each Run looks up the host name again,
// so a new IP address of the PC needs no restart.
func (d *Device) Run(ctx context.Context, on func(Status)) error {
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "udp", d.addr)
	if err != nil {
		return err
	}
	defer conn.Close()
	// A read must not outlive ctx.
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	d.mu.Lock()
	d.conn, d.on = conn, on
	err = d.refreshLocked()
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		d.conn = nil
		d.mu.Unlock()
	}()
	tick := time.NewTicker(d.poll)
	defer tick.Stop()
	for err == nil {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
			d.mu.Lock()
			err = d.refreshLocked()
			d.mu.Unlock()
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// refreshLocked reads the status and reports it.
func (d *Device) refreshLocked() error {
	var st Status
	for _, r := range statusReads {
		f, err := d.askLocked(getFrame(r.get), r.nouns...)
		if err != nil {
			return err
		}
		if err := r.read(f, &st); err != nil {
			return fmt.Errorf("%s: %w", r.get, err)
		}
	}
	d.last = st
	d.on(st)
	return nil
}

// askLocked sends a frame and waits for an answer with one of the nouns. It
// passes over other frames, for example a late answer. An answer can come in
// several datagrams, because a slow serial line can be behind the UDP port.
func (d *Device) askLocked(msg string, nouns ...string) (frame, error) {
	err := ErrOffline
	buf := make([]byte, 2048)
	for range attempts {
		// An earlier answer that came too late must not count for this frame.
		d.drainLocked(buf)
		d.debug("tx %s", msg)
		if _, werr := d.conn.Write([]byte(msg)); werr != nil {
			return nil, werr
		}
		var got []byte
		deadline := time.Now().Add(d.wait)
		for {
			_ = d.conn.SetReadDeadline(deadline)
			n, rerr := d.conn.Read(buf)
			if rerr != nil {
				var ne net.Error
				if !errors.As(rerr, &ne) || !ne.Timeout() {
					// For example "connection refused": the app is closed.
					return nil, fmt.Errorf("%w: %v", ErrOffline, rerr)
				}
				break
			}
			d.debug("rx %s", buf[:n])
			got = append(got, buf[:n]...)
			for _, f := range parseFrames(got) {
				if len(f) > 1 && slices.Contains(nouns, f.noun()) {
					return f, nil
				}
			}
		}
	}
	return nil, err
}

// setLocked sends a SET command, at least gap after the one before, and waits
// for its echo.
func (d *Device) setLocked(noun, value string) error {
	time.Sleep(time.Until(d.lastSet.Add(d.gap)))
	_, err := d.askLocked(setFrame(noun, value), noun)
	d.lastSet = time.Now()
	return err
}

// drainLocked throws away datagrams that wait in the socket.
func (d *Device) drainLocked(buf []byte) {
	for {
		_ = d.conn.SetReadDeadline(time.Now().Add(time.Millisecond))
		if _, err := d.conn.Read(buf); err != nil {
			return
		}
	}
}

// do runs a command against the current status and reads the status again.
// A loop unit without power does not act, so every command but the power
// switch turns the power on first.
func (d *Device) do(power bool, cmd func(st Status) (noun, value string)) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.conn == nil {
		return ErrOffline
	}
	if power && !d.last.Power {
		if err := d.setLocked("POWR", truOff(true)); err != nil {
			return err
		}
	}
	noun, value := cmd(d.last)
	if err := d.setLocked(noun, value); err != nil {
		return err
	}
	return d.refreshLocked()
}

// SetAzimuth turns the antenna to az and keeps its mode.
func (d *Device) SetAzimuth(az int) error {
	return d.do(true, func(st Status) (string, string) { return st.Mode, fmt.Sprintf("%03d", az) })
}

// SetMode changes the mode and keeps the heading.
func (d *Device) SetMode(mode string) error {
	return d.do(true, func(st Status) (string, string) { return mode, fmt.Sprintf("%03d", st.Az) })
}

// SetPreamp switches the preamp of the loop unit.
func (d *Device) SetPreamp(on bool) error {
	return d.do(true, func(Status) (string, string) { return "PRMP", truOff(on) })
}

// SetAttenuator sets the attenuator of the control box in dB.
func (d *Device) SetAttenuator(db int) error {
	return d.do(true, func(Status) (string, string) { return "ATTN", fmt.Sprintf("%03d", db) })
}

// SetPower switches the power of the loop unit.
func (d *Device) SetPower(on bool) error {
	return d.do(false, func(Status) (string, string) { return "POWR", truOff(on) })
}
