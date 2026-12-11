// SPDX-License-Identifier: AGPL-3.0-or-later

// Package gs232 adapts the mount façade to the shared GS-232B TCP server
// (codeberg.org/kgbvax/stationa/shared/gs232), so legacy rotator-control
// software (PSTRotator, N1MM, …) can drive the sat-ops az/el mount directly.
// It consumes only the façade, so the resulting motion surfaces in /state
// exactly like bus-driven motion (R4). The shared server owns the grammar
// and the replies; this adapter maps them onto the mount:
//
//	Waaa eee        goto azimuth aaa AND elevation eee (both axes)
//	Maaa            goto azimuth aaa only — no el intent (R8)
//	S | SA | SE     stop: the façade halts both axes
//	C | C2          both axes' cached readbacks (an invalid one reports 000)
//
// Refusals have no wire contract (the client still gets its ack), so they
// are logged at Warn — the operator surface, same as the PstRotator path.
package gs232

import (
	"io"
	"log/slog"

	sharedgs232 "codeberg.org/kgbvax/stationa/shared/gs232"

	"spid-ercm-rotator-bridge/internal/config"
	"spid-ercm-rotator-bridge/internal/mount"
)

// Mount is the slice of the mount façade the GS-232 server drives — the same
// pipeline /cmd and the other protocol servers feed (KTD12).
type Mount interface {
	Goto(mount.Target) []mount.Refusal
	Stop() []mount.AxisError
	Readback(ax mount.Axis) (float64, bool)
}

// New constructs the server from its endpoint config and the mount façade.
func New(cfg config.GS232Config, m Mount, log *slog.Logger) *sharedgs232.Server {
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &sharedgs232.Server{Bind: cfg.Bind, Port: cfg.Port, H: handler{m: m, log: log}, Log: log}
}

type handler struct {
	m   Mount
	log *slog.Logger
}

func (h handler) Goto(az, el float64, hasEL bool) {
	t := mount.Target{AZ: az, HasAZ: true}
	if hasEL {
		t.EL, t.HasEL = el, true
	}
	for _, r := range h.m.Goto(t) {
		h.log.Warn("gs232 goto refused", "axis", r.Axis, "reason", r.Reason, "target", r.Target)
	}
}

// Stop halts both axes: a legacy client's stop must never leave the other
// axis running.
func (h handler) Stop() {
	for _, ae := range h.m.Stop() {
		h.log.Warn("gs232 stop refused", "axis", ae.Axis, "err", ae.Err)
	}
}

func (h handler) Readback() (az, el float64, azOK, elOK bool) {
	az, azOK = h.m.Readback(mount.AZ)
	el, elOK = h.m.Readback(mount.EL)
	return az, el, azOK, elOK
}
