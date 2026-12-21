package rotor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// ErrLocked is returned by a Commander that refuses motion because the station
// antenna mode (hf/ant-mode) is storm or maintenance. Callers log nothing extra
// for it — the lock gate already logs one Warn per refusal streak.
var ErrLocked = errors.New("rotator locked by antenna mode")

// Commander is the rotator control surface the bridge drives from /cmd and the
// GS-232 server drives from its inbound connections. *Device implements it.
type Commander interface {
	SetAz(az float64) error // rotate to azimuth (degrees)
	Stop() error            // halt motion
	Jog(dir string) error   // "fwd" (CW) | "rev" (CCW)
}

// Logger is the minimal logging surface the device uses.
type Logger interface {
	Infof(format string, args ...any)
	Warnf(format string, args ...any)
	Errorf(format string, args ...any)
	Debugf(format string, args ...any)
}

// Device owns the WRC WebSocket connection. It runs a read loop that parses
// RotorStatus and forwards canonical State to a telemetry callback, and exposes
// a mutex-guarded write path for commands. The current State is kept under a
// separate read mutex so the GS-232 server can answer position queries without
// racing the read loop.
type Device struct {
	url   string
	debug bool
	log   Logger

	writeMu sync.Mutex // serializes WebSocket writes (commands)
	conn    *websocket.Conn

	stateMu sync.RWMutex
	state   State
	// azValid: the WebSocket is up and at least one status frame arrived on
	// it, so state.Az is a real readback (not the zero value before the first
	// frame, nor the last-known value kept across a disconnect).
	azValid bool
}

// New constructs a Device for the given WRC WebSocket URL.
func New(url string, debug bool, log Logger) *Device {
	return &Device{url: url, debug: debug, log: log}
}

// Snapshot returns a thread-safe copy of the current canonical state. The
// GS-232 server uses it to answer position queries.
func (d *Device) Snapshot() State {
	d.stateMu.RLock()
	defer d.stateMu.RUnlock()
	return d.state
}

// Readback returns the azimuth with a validity flag: ok only while the WRC
// WebSocket is connected and a status frame has arrived on it. Before the
// first frame and after the link drops, ok is false (GS-232 C then reports
// 000 and PstRotator AZ? gets no reply, per the shared servers' contract).
func (d *Device) Readback() (az float64, ok bool) {
	d.stateMu.RLock()
	defer d.stateMu.RUnlock()
	return d.state.Az, d.azValid
}

// Run dials the WRC, publishes the initial device-online state, and reads
// status messages until the connection closes or ctx is cancelled. onTelemetry
// is called for every parsed status (it publishes the /state snapshot). Returns
// the error that ended the run so the caller's reconnect loop can back off.
func (d *Device) Run(ctx context.Context, onTelemetry func(State)) error {
	dialer := websocket.Dialer{
		HandshakeTimeout: 10 * time.Second,
	}
	conn, _, err := dialer.DialContext(ctx, d.url, http.Header{})
	if err != nil {
		return fmt.Errorf("dial wrc: %w", err)
	}
	d.writeMu.Lock()
	d.conn = conn
	d.writeMu.Unlock()
	defer d.closeConn()
	defer d.invalidate()

	d.log.Infof("WRC WebSocket connected: %s", d.url)
	d.setOnline(true, "")

	// If ctx is cancelled while blocked in ReadMessage, nudge the conn closed
	// so the read unblocks. The defer above also closes on return. stop ends
	// the watcher when Run returns on its own (read error), so a reconnect
	// does not leave one parked goroutine behind per connection.
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		select {
		case <-ctx.Done():
			d.closeConn()
		case <-stop:
		}
	}()

	for {
		_, message, err := conn.ReadMessage()
		if err != nil {
			return fmt.Errorf("wrc read: %w", err)
		}
		if d.debug {
			d.log.Debugf("RX from WRC: %s", string(message))
		}
		var status RotorStatus
		if err := json.Unmarshal(message, &status); err != nil {
			// Malformed frame dropped: state was not updated from it.
			d.log.Errorf("wrc: parse status: %v", err)
			continue
		}
		st := FromStatus(status, true)
		d.stateMu.Lock()
		d.state = st
		d.azValid = true
		d.stateMu.Unlock()
		if onTelemetry != nil {
			onTelemetry(st)
		}
	}
}

// SetAz rotates to the given azimuth (degrees). The WRC accepts absolute
// azimuth commands only when the value is sent as a quoted string; numeric
// values are ignored by the controller firmware.
func (d *Device) SetAz(az float64) error {
	return d.send(RotorCommand{Az: strconv.FormatFloat(az, 'f', 0, 64)})
}

// Stop halts motion.
func (d *Device) Stop() error {
	return d.send(RotorCommand{Az: "stop"})
}

// Jog issues a continuous-rotation command: "fwd" (CW) or "rev" (CCW).
func (d *Device) Jog(dir string) error {
	return d.send(RotorCommand{Az: dir})
}

// writeTimeout bounds a single command write. A wedged TCP peer (half-open
// connection, controller power-pulled) must not hold writeMu forever — STOP
// rides this write path and /cmd, GS-232 and PSTRotator all serialize on it.
// 3 s is ~100x generous for a ~20-byte LAN control frame (fleet precedent:
// pelcobridge2's e-stop write deadline). A var so tests can shrink it.
var writeTimeout = 3 * time.Second

// send writes a command under the write mutex, bounded by a per-write
// deadline. A failed write tears the connection down (gorilla write errors
// are sticky) so the read loop unblocks and the restart loop redials —
// Safe to call from the /cmd worker and from GS-232 handler goroutines
// concurrently.
func (d *Device) send(cmd RotorCommand) error {
	d.writeMu.Lock()
	defer d.writeMu.Unlock()
	if d.conn == nil {
		return fmt.Errorf("wrc: websocket not connected")
	}
	conn := d.conn
	_ = conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	if err := conn.WriteJSON(cmd); err != nil {
		// We already hold writeMu, so nil + Close directly — closeConn()
		// would deadlock on its own Lock. Tearing down unblocks Run's read
		// loop; the wsLoop backoff redials from there.
		d.conn = nil
		_ = conn.Close()
		return fmt.Errorf("wrc write: %w", err)
	}
	_ = conn.SetWriteDeadline(time.Time{}) // the deadline is per-write
	if d.debug {
		d.log.Debugf("TX to WRC: %+v", cmd)
	}
	return nil
}

// setOnline updates the cached device-online/error fields without a status
// message (used on connect). The read loop's telemetry carries the live values
// afterwards; this just clears a stale "offline" between connect cycles.
func (d *Device) setOnline(online bool, errMsg string) {
	d.stateMu.Lock()
	prev := d.state
	d.state = State{
		Az:           prev.Az, // keep last-known azimuth across a reconnect
		DeviceOnline: online,
		Error:        errMsg,
	}
	d.azValid = false // the kept azimuth is not a readback until a frame arrives
	d.stateMu.Unlock()
}

// invalidate marks the azimuth readback invalid when the run ends (the
// last-known value stays in the snapshot for /state).
func (d *Device) invalidate() {
	d.stateMu.Lock()
	d.azValid = false
	d.stateMu.Unlock()
}

func (d *Device) closeConn() {
	d.writeMu.Lock()
	conn := d.conn
	d.conn = nil
	d.writeMu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
}
