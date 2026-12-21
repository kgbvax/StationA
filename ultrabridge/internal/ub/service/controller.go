package service

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"ultrabridge/internal/ub/protocol"
	"ultrabridge/internal/ub/transport"
)

type Controller struct {
	dev transport.Client

	// log carries the component/slot attrs stamped by main (SetLogger); it
	// defaults to slog.Default() so package-level tests still log sanely.
	log *slog.Logger

	mu    sync.RWMutex
	state State

	// extendDue (guarded by mu) is set by every accepted retract and cleared
	// only by an accepted change-frequency: the elements may still be in, so
	// the SetFrequency deadband must not swallow the next re-tune. Unlike
	// state.Retracted it survives the RCU-06 back-online clear under the lock.
	extendDue bool
	// latchPath (guarded by mu) is where the retract latch is persisted
	// (PersistTo); "" keeps it in memory only. saveMu orders the writes.
	latchPath string
	saveMu    sync.Mutex

	// onChange, when set, is called after every command the RCU-06 accepted
	// (retract, change-frequency) with the refreshed state — whichever caller
	// issued it (MQTT /cmd, web UI). It lets the bridge publish /state at once
	// instead of at the next 2 s poll, so consumers see a move or a retract at
	// once.
	onChange func(State)

	// Antenna-mode lock (lock.go). lmu guards lk only and is never held across
	// a device exchange; kick wakes the poll loop after an ant-mode update.
	lmu  sync.Mutex
	lk   lockState
	now  func() time.Time
	kick chan struct{}
}

// SetOnChange installs the post-command hook. Call once at startup.
func (c *Controller) SetOnChange(fn func(State)) { c.onChange = fn }

func (c *Controller) notifyChange() {
	if c.onChange != nil {
		c.onChange(c.State())
	}
}

// freqDeadbandKHz is the minimum frequency delta that is actually sent to the RCU-06.
// Commands within this band of the current setting are suppressed: the antenna does not
// need to be told again when it is already tuned within 25 kHz, and re-driving the motors
// for a sub-25 kHz change just wears them and churns the serial bus. 25 kHz matches the
// UI nudge step, so a single nudge (exactly 25 kHz) still goes through.
const freqDeadbandKHz = 25

func NewController(dev transport.Client) *Controller {
	return &Controller{dev: dev, log: slog.Default(), now: time.Now, kick: make(chan struct{}, 1)}
}

// SetLogger installs the component/slot-stamped logger. Call once at startup,
// before any polling or command goroutine runs.
func (c *Controller) SetLogger(l *slog.Logger) { c.log = l }

// State returns the current snapshot, with Lock and RetractSeq filled from the
// antenna-mode lock (they are not part of the device state proper).
func (c *Controller) State() State {
	c.mu.RLock()
	s := c.state
	c.mu.RUnlock()
	s.Lock, s.RetractSeq = c.lockView()
	return s
}

// setState replaces the device snapshot. The retract latch is never taken
// from the argument: it is bridge-side knowledge owned by updateLatch, so a
// refresh racing a retract or a frequency change cannot undo the latch.
func (c *Controller) setState(state State) {
	c.mu.Lock()
	state.Retracted = c.state.Retracted
	c.state = state
	c.mu.Unlock()
}

func (c *Controller) Refresh(ctx context.Context) error {
	pkt, err := c.dev.Exchange(ctx, protocol.CmdStatusQuery, nil, 2*time.Second)
	if err != nil {
		c.setOffline(err)
		return err
	}
	if pkt.Com != protocol.ReplyOK {
		return fmt.Errorf("status query reply com=%d", pkt.Com)
	}
	gs, err := protocol.ParseGeneralStatus(pkt.Data)
	if err != nil {
		return err
	}
	prev := c.State()
	wasOffline := prev.Offline
	c.setState(State{
		FrequencyKHz: gs.FrequencyKHz,
		BandIndex:    gs.BandIndex,
		BandName:     bandName(gs.FrequencyKHz, gs.BandIndex),
		ModeName:     protocol.ModeName(gs.Orientation & 0x0F),
		MotorsMoving: gs.MotorBits != 0,
		MotorBits:    gs.MotorBits,
		UpdatedAt:    time.Now(),
		// Retracted is not in the status reply: setState keeps the latch.
	})
	if wasOffline {
		// Recovery from a device_offline=false stretch: edge-triggered so the
		// journal gets one line per outage, not one per poll tick.
		c.log.Info("device online")
		c.deviceBackOnline()
	}
	return nil
}

func (c *Controller) PollMotorStatus(ctx context.Context) error {
	pkt, err := c.dev.Exchange(ctx, protocol.CmdMovingStatus, nil, 2*time.Second)
	if err != nil {
		c.setOffline(err)
		return err
	}
	if pkt.Com != protocol.ReplyOK {
		return fmt.Errorf("moving status reply com=%d", pkt.Com)
	}
	ms, err := protocol.ParseMovingStatus(pkt.Data)
	if err != nil {
		return err
	}
	state := c.State()
	wasOffline := state.Offline
	state.MotorsMoving = ms.TotalDistanceMM != 0
	state.UpdatedAt = time.Now()
	state.Offline = false
	state.LastError = ""
	c.setState(state)
	if wasOffline {
		c.log.Info("device online")
		c.deviceBackOnline()
	}
	return nil
}

// Retract drives the elements in. Never refused by the antenna-mode lock.
func (c *Controller) Retract(ctx context.Context) error {
	pkt, err := c.dev.Exchange(ctx, protocol.CmdRetract, nil, 5*time.Second)
	if err != nil {
		c.setOffline(err)
		return err
	}
	if pkt.Com != protocol.ReplyOK {
		return fmt.Errorf("retract reply com=%d", pkt.Com)
	}
	c.updateLatch(func(retracted, extendDue *bool) { *retracted, *extendDue = true, true })
	defer c.notifyChange()
	return c.Refresh(ctx)
}

// SetFrequency tunes (and so extends) the elements. Refused with ErrLocked
// while the antenna-mode lock is active.
//
// mode "" means "keep the current direction": the change-frequency packet always
// carries a direction byte, so the controller must know the current one. Before
// the first successful Refresh (ModeName "") or when the device reported an
// unknown orientation, SetFrequency refreshes first and refuses the command if the
// direction is still unknown. An empty mode never falls through to forward: a
// retained frequency /cmd that runs right after a restart must not flip a reversed
// beam back.
func (c *Controller) SetFrequency(ctx context.Context, frequencyKHz uint16, mode string) error {
	if err := c.checkExtend("frequency", "khz", frequencyKHz); err != nil {
		return err
	}
	if mode == "" {
		cur, err := c.currentDirection(ctx)
		if err != nil {
			return err
		}
		mode = cur
	}
	modeByte, err := protocol.ParseMode(mode)
	if err != nil {
		return err
	}
	// Deadband: suppress the command when the antenna is already tuned within
	// freqDeadbandKHz of the requested frequency AND the direction is unchanged. A
	// direction change at the same frequency must still go through (handled by
	// SetMode, which bypasses this check); comparing modeByte guards against any
	// caller that happens to pass a different direction here. When the current
	// frequency is unknown (0 — before the first Refresh or while the device is
	// offline) the deadband is skipped so the command always reaches the controller.
	// It is also skipped while a retract has not been followed by an accepted
	// change-frequency (extendDue, persisted with the latch): the RCU-06 still
	// reports the pre-retract frequency, so a same-band re-tune after a
	// storm/maintenance unlock would be swallowed and the elements would stay
	// in forever.
	cur := c.State()
	c.mu.RLock()
	extendDue := c.extendDue
	c.mu.RUnlock()
	curModeByte, _ := protocol.ParseMode(cur.ModeName)
	if !cur.Retracted && !extendDue && cur.FrequencyKHz != 0 && absDiffU16(frequencyKHz, cur.FrequencyKHz) < freqDeadbandKHz && modeByte == curModeByte {
		return nil
	}
	return c.sendFrequency(ctx, frequencyKHz, modeByte)
}

// currentDirection returns the current element direction (forward, reverse or
// bidirectional). It refreshes from the device when the direction is not known yet
// and returns an error when it is still unknown after that.
func (c *Controller) currentDirection(ctx context.Context) (string, error) {
	known := func(name string) bool {
		return name == "forward" || name == "reverse" || name == "bidirectional"
	}
	if name := c.State().ModeName; known(name) {
		return name, nil
	}
	if err := c.Refresh(ctx); err != nil {
		return "", fmt.Errorf("current direction unknown: %w", err)
	}
	if name := c.State().ModeName; known(name) {
		return name, nil
	}
	return "", fmt.Errorf("current direction unknown (device reports %q)", c.State().ModeName)
}

// sendFrequency issues the raw RCU-06 change-frequency command (frequency + direction in
// one packet) and refreshes state. It is the unguarded primitive used by both SetFrequency
// (which applies the deadband) and SetMode (which must always reach the device to change
// direction at the current frequency).
func (c *Controller) sendFrequency(ctx context.Context, frequencyKHz uint16, modeByte byte) error {
	data := []byte{byte(frequencyKHz & 0xFF), byte(frequencyKHz >> 8), modeByte}
	pkt, err := c.dev.Exchange(ctx, protocol.CmdChangeFrequency, data, 5*time.Second)
	if err != nil {
		c.setOffline(err)
		return err
	}
	if pkt.Com != protocol.ReplyOK {
		if pkt.Com == protocol.ReplyBadParams {
			return fmt.Errorf("controller rejected params")
		}
		return fmt.Errorf("frequency reply com=%d", pkt.Com)
	}
	// The elements are driven back out to the new setting.
	c.updateLatch(func(retracted, extendDue *bool) { *retracted, *extendDue = false, false })
	defer c.notifyChange()
	return c.Refresh(ctx)
}

// SetMode changes the element direction at the current frequency (an extend).
// Refused with ErrLocked while the antenna-mode lock is active.
func (c *Controller) SetMode(ctx context.Context, mode string) error {
	if err := c.checkExtend("direction", "direction", mode); err != nil {
		return err
	}
	modeByte, err := protocol.ParseMode(mode)
	if err != nil {
		return err
	}
	state := c.State()
	if state.FrequencyKHz == 0 {
		if err := c.Refresh(ctx); err != nil {
			return err
		}
		state = c.State()
		if state.FrequencyKHz == 0 {
			return fmt.Errorf("current frequency unknown")
		}
	}
	// Direction change at the current frequency: bypass the SetFrequency deadband so
	// the direction byte always reaches the controller.
	return c.sendFrequency(ctx, state.FrequencyKHz, modeByte)
}

func (c *Controller) setOffline(err error) {
	state := c.State()
	wasOffline := state.Offline
	state.Offline = true
	state.LastError = err.Error()
	state.UpdatedAt = time.Now()
	c.setState(state)
	// Edge-triggered Warn: the poll loop calls this every 2 s while the RCU-06
	// is unreachable, but the operator needs one device_offline=false line per
	// outage, not one per tick (logging convention §3).
	if !wasOffline {
		c.log.Warn("device offline", "err", err)
	}
}

// absDiffU16 returns the absolute difference between two uint16 values without overflow.
func absDiffU16(a, b uint16) uint16 {
	if a > b {
		return a - b
	}
	return b - a
}

func bandName(freqKHz uint16, bandIndex byte) string {
	switch {
	case freqKHz >= 1800 && freqKHz < 2000:
		return "160m"
	case freqKHz >= 3500 && freqKHz < 4000:
		return "80m"
	case freqKHz >= 7000 && freqKHz < 7300:
		return "40m"
	case freqKHz >= 10100 && freqKHz < 10150:
		return "30m"
	case freqKHz >= 14000 && freqKHz < 14350:
		return "20m"
	case freqKHz >= 18068 && freqKHz < 18168:
		return "17m"
	case freqKHz >= 21000 && freqKHz < 21450:
		return "15m"
	case freqKHz >= 24890 && freqKHz < 24990:
		return "12m"
	case freqKHz >= 28000 && freqKHz < 29700:
		return "10m"
	case freqKHz >= 50000 && freqKHz < 54000:
		return "6m"
	default:
		return fmt.Sprintf("band-%d", bandIndex)
	}
}
