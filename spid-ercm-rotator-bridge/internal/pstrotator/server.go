// SPDX-License-Identifier: AGPL-3.0-or-later

// Package pstrotator adapts the mount façade to the shared PstRotator UDP
// listener (codeberg.org/kgbvax/stationa/shared/pstrotator, plan U7): the
// shared Server owns the grammar (Appendix C, KTD11), the precedence (query →
// STOP → PARK → motion), the manual-shape replies "AZ:xxx.x\r" / "EL:yy.y\r"
// at listen-port+1 and the no-reply-without-readback rule (KTD9). This
// package adds what is specific to the sat-ops mount:
//
//   - Dispatch is by axis (R8): only the axes PRESENT on the wire reach
//     mount.Goto — an azimuth-only datagram never constructs an el intent
//     (AE2). Elevation is honored, unlike the az-only HF rotator.
//   - PARK is one atomic façade call (mount.Park): its stop phase cancels
//     queues, then both configured park targets dispatch through the normal
//     paths — the façade guarantees no self-suppression (KTD8/KTD11).
//   - Refusals (R9 liveness, R10 limits) are LOGGED at Warn with the
//     axis/reason/target attrs — the PstRotator path has no reply contract
//     for refusals, so the log is the operator surface.
//   - Every façade call is bounded at 2 s (F12): the shared Server runs its
//     Handler on the single UDP read loop, so an unbounded call — a wedged
//     serial write — would freeze datagram processing, including subsequent
//     STOP datagrams. On expiry the timeout is Warn-logged, never swallowed
//     silently.
package pstrotator

import (
	"fmt"
	"io"
	"log/slog"
	"time"

	"codeberg.org/kgbvax/stationa/shared/pstrotator"

	"spid-ercm-rotator-bridge/internal/config"
	"spid-ercm-rotator-bridge/internal/mount"
)

// Mount is the slice of the mount façade (plan U4, KTD12) this adapter
// consumes. The adapter translates datagrams into façade calls only — every
// cross-axis semantic (stop epoch, refusal aggregation, park dispatch,
// deadband) lives in the façade and is never re-implemented here.
type Mount interface {
	Goto(mount.Target) []mount.Refusal
	Stop() []mount.AxisError
	Park() []mount.Refusal
	Readback(ax mount.Axis) (float64, bool)
}

// The real façade satisfies Mount as-is (KTD12).
var _ Mount = (*mount.Mount)(nil)

// New constructs the listener. cfg carries the bind address and listen port
// (query replies go to the source IP at listen-port+1); m is the mount
// façade; log is a child of the component root logger (the constant
// component attr comes from the caller, per docs/conventions/logging.md).
func New(cfg config.PstRotatorConfig, m Mount, log *slog.Logger) *pstrotator.Server {
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &pstrotator.Server{
		Bind:  cfg.Bind,
		Port:  cfg.Port,
		H:     handler{m: m, log: log},
		Reply: pstrotator.ReplyManual,
		Log:   log,
	}
}

// handler is the pstrotator.Handler over the mount façade.
type handler struct {
	m   Mount
	log *slog.Logger
}

func (h handler) Goto(d pstrotator.Datagram) {
	refs, _ := callBounded(h.log, "goto", func() []mount.Refusal {
		return h.m.Goto(mount.Target{AZ: d.AZ, EL: d.EL, HasAZ: d.HasAZ, HasEL: d.HasEL})
	})
	h.logRefusals("goto", refs)
}

// Stop halts both axes. A bound expiry Warns and leaves the operator's
// console /cmd e-stop as the fallback (F12).
func (h handler) Stop() {
	errs, _ := callBounded(h.log, "stop", h.m.Stop)
	for _, ae := range errs {
		h.log.Warn("pstrotator stop fault", "axis", string(ae.Axis), "err", ae.Err)
	}
}

func (h handler) Park() {
	refs, _ := callBounded(h.log, "park", h.m.Park)
	h.logRefusals("park", refs)
}

// Readback returns the axis's cached readback. A timed-out read is no usable
// readback either (the bound already Warn-logged the expiry), so the shared
// Server sends no reply.
func (h handler) Readback(ax pstrotator.Axis) (float64, bool) {
	a := mount.AZ
	if ax == pstrotator.EL {
		a = mount.EL
	}
	r, _ := callBounded(h.log, "readback", func() readbackPair {
		deg, valid := h.m.Readback(a)
		return readbackPair{deg: deg, valid: valid}
	})
	return r.deg, r.valid
}

// callTimeout is the per-call round-trip bound — rotctld parity (KTD10: 2 s,
// the pelcobridge2 convention). Tests shrink it.
var callTimeout = 2 * time.Second

// readbackPair lets Readback's two results ride the generic bound.
type readbackPair struct {
	deg   float64
	valid bool
}

// callBounded runs f on a fresh goroutine bounded by callTimeout — the same
// shape as rotctld's per-call bound, implemented locally so the packages
// stay independent (F12). The read loop always resumes within the bound, so
// a wedged serial section can never starve a subsequent STOP datagram. On
// expiry the timeout is Warn-logged (never swallowed silently); the abandoned
// call is drained by a waiter that Warn-logs its late completion, so a result
// that lands after the deadline is surfaced, not dropped (the F13 shape).
func callBounded[T any](log *slog.Logger, what string, f func() T) (v T, ok bool) {
	done := make(chan T, 1)
	go func() { done <- f() }()
	select {
	case v = <-done:
		return v, true
	case <-time.After(callTimeout):
		log.Warn("pstrotator facade call exceeded the per-call bound; datagram dropped",
			"call", what)
		go func() {
			late := <-done
			log.Warn("pstrotator timed-out call completed late; its result was already dropped",
				"call", what, "result", fmt.Sprintf("%+v", late))
		}()
		return v, false
	}
}

// logRefusals surfaces R9 (liveness) and R10 (limit) refusals on the
// PstRotator path: UDP motion datagrams carry no reply contract, so the log
// is the operator's only signal that a command was refused.
func (h handler) logRefusals(cmd string, refs []mount.Refusal) {
	for _, r := range refs {
		h.log.Warn("pstrotator motion refused", "cmd", cmd,
			"axis", string(r.Axis), "reason", r.Reason.String(),
			"target", r.Target, "detail", r.Detail)
	}
}
