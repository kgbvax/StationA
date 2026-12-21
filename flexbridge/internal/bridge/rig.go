// SPDX-License-Identifier: AGPL-3.0-or-later

package bridge

import (
	"errors"
	"strings"

	"flexbridge/internal/flexradio"
)

// Errors the rigctld server maps onto RPRT codes.
var (
	ErrRigOffline = errors.New("radio offline")
	ErrRigRange   = errors.New("value out of range")
	ErrRigMode    = errors.New("unsupported mode")
)

// rigModeWire maps the mode names the rigctld server accepts to SmartSDR
// slice modes. It is wider than sliceModeWire (the /cmd set_mode set) because
// CAT clients follow the operator into AM, FM and the digital modes.
var rigModeWire = map[string]string{
	"cw": "CW", "usb": "USB", "lsb": "LSB", "am": "AM", "fm": "FM",
	"digu": "DIGU", "digl": "DIGL",
}

// RigSnapshot is the radio state as a CAT client sees it. Frequency and mode
// both describe VFO A (the slice CAT clients call VFO A: the active slice, or
// slice A while split), so a client that sets a frequency and a mode changes
// one slice. TXHz, TXMode and TXWire describe the transmit slice (the same
// slice as VFO A unless split).
type RigSnapshot struct {
	Online bool
	VFOHz  int64
	TXHz   int64
	Mode   string // canonical (cw, usb, lsb, am, fm, data); "" unknown
	Wire   string // the slice's SmartSDR mode string upper-cased (DIGU, DIGL, ...)
	TXMode string // TX slice mode, canonical; "" unknown
	TXWire string // TX slice SmartSDR mode string upper-cased
	TX     bool
	Split  bool
}

// RigSnapshot returns the current CAT view of the radio.
func (b *Bridge) RigSnapshot() RigSnapshot {
	b.mu.RLock()
	defer b.mu.RUnlock()
	s := b.state
	snap := RigSnapshot{
		Online: s.deviceOnline,
		VFOHz:  s.freqHz,
		TXHz:   s.freqHz,
		Mode:   s.mode,
		TXMode: s.mode,
		TX:     s.txing,
		Split:  s.split,
	}
	if s.split && s.rxFreqHz > 0 {
		snap.VFOHz = s.rxFreqHz
	}
	if sl, ok := rxInputSlice(b.slices); ok && s.deviceOnline {
		snap.Wire = strings.ToUpper(sl.Mode)
		if m := flexradio.NormalizeMode(sl.Mode); m != "" {
			snap.Mode = m
		}
	}
	if sl, ok := resolveActiveSlice(b.slices); ok && s.deviceOnline {
		snap.TXWire = strings.ToUpper(sl.Mode)
		if m := flexradio.NormalizeMode(sl.Mode); m != "" {
			snap.TXMode = m
		}
	}
	return snap
}

// rigSlice returns the VFO A slice and the commander under one lock. The
// error is ErrRigOffline when the radio is down or no slice is tracked yet,
// so a rigctl client never gets success for a command that cannot be sent.
func (b *Bridge) rigSlice() (flexradio.SliceStatus, Commander, error) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.commander == nil {
		return flexradio.SliceStatus{}, nil, ErrRigOffline
	}
	sl, ok := rxInputSlice(b.slices)
	if !ok {
		return flexradio.SliceStatus{}, nil, ErrRigOffline
	}
	return sl, b.commander, nil
}

// RigSetFreq tunes VFO A, the same slice and radio command as the /cmd
// set_freq action. A nil result means the radio accepted the command for
// sending; the new frequency shows up in RigSnapshot.
func (b *Bridge) RigSetFreq(hz int64) error {
	if hz < setFreqMinHz || hz > setFreqMaxHz {
		return ErrRigRange
	}
	sl, cmd, err := b.rigSlice()
	if err != nil {
		return err
	}
	b.log.Infof("rigctld set_freq: freq_hz=%d slice=%d", hz, sl.Index)
	return cmd.TuneSlice(sl.Index, hz)
}

// RigSetMode sets the mode of VFO A. mode is one of cw, usb, lsb, am, fm,
// digu, digl. Asking for the mode the slice already has sends nothing.
func (b *Bridge) RigSetMode(mode string) error {
	wire, ok := rigModeWire[mode]
	if !ok {
		return ErrRigMode
	}
	sl, cmd, err := b.rigSlice()
	if err != nil {
		return err
	}
	if strings.EqualFold(sl.Mode, wire) {
		return nil
	}
	b.log.Infof("rigctld set_mode: mode=%s slice=%d", wire, sl.Index)
	return cmd.SetSliceMode(sl.Index, wire)
}
