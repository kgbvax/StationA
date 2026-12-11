package main

import (
	"errors"
	"log/slog"

	"codeberg.org/kgbvax/stationa/shared/pstrotator"

	"wrc-rotator-bridge/internal/rotor"
)

// controller is the rotator surface the legacy control paths drive: the
// antenna-mode lock gate in production, a fake in tests.
type controller interface {
	SetAz(az float64) error
	Stop() error
	CurrentAz() float64
}

// pstHandler adapts the lock gate to the shared PstRotator UDP listener.
// The HF rotator is azimuth-only: elevation is ignored, PARK is logged and
// ignored (the antenna-mode lock owns parking). A locked refusal is already
// logged by the gate (one Warn per streak), so it is not logged again here.
type pstHandler struct {
	ctrl controller
	log  *slog.Logger
}

func (h pstHandler) Goto(d pstrotator.Datagram) {
	if !d.HasAZ {
		return
	}
	if err := h.ctrl.SetAz(d.AZ); err != nil && !errors.Is(err, rotor.ErrLocked) {
		h.log.Warn("PSTRotator set_az failed", "err", err)
	}
}

func (h pstHandler) Stop() {
	if err := h.ctrl.Stop(); err != nil {
		h.log.Warn("PSTRotator stop failed", "err", err)
	}
}

func (h pstHandler) Park() { h.log.Info("PSTRotator PARK ignored (no park support)") }

func (h pstHandler) Readback(ax pstrotator.Axis) (float64, bool) {
	if ax != pstrotator.AZ {
		return 0, false
	}
	return h.ctrl.CurrentAz(), true
}
