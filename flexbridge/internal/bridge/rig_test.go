// SPDX-License-Identifier: AGPL-3.0-or-later

package bridge

import (
	"errors"
	"flexbridge/internal/flexradio"
	"testing"
)

func TestRigSnapshotSplit(t *testing.T) {
	b := &Bridge{}
	b.state = radioState{deviceOnline: true, freqHz: 14195000, mode: "usb", split: true, rxFreqHz: 14025000}
	s := b.RigSnapshot()
	if s.VFOHz != 14025000 || s.TXHz != 14195000 || !s.Split || !s.Online {
		t.Errorf("snapshot %+v", s)
	}
	b.state.split = false
	if s := b.RigSnapshot(); s.VFOHz != 14195000 {
		t.Errorf("non-split VFO %d", s.VFOHz)
	}
}

// In split the TX mode comes from the TX slice, not from VFO A.
func TestRigSnapshotSplitTXMode(t *testing.T) {
	b, _ := newTestBridge(t)
	b.mu.Lock()
	b.slices = map[int]flexradio.SliceStatus{
		0: {Index: 0, Letter: "A", FreqHz: 14025000, Mode: "CW", Active: true},
		1: {Index: 1, Letter: "B", FreqHz: 14195000, Mode: "DIGU", TX: true},
	}
	b.state.split = true
	b.mu.Unlock()
	s := b.RigSnapshot()
	if s.Mode != "cw" || s.Wire != "CW" {
		t.Errorf("VFO A mode = %q/%q, want cw/CW", s.Mode, s.Wire)
	}
	if s.TXMode != "data" || s.TXWire != "DIGU" {
		t.Errorf("TX mode = %q/%q, want data/DIGU", s.TXMode, s.TXWire)
	}
}

func TestRigSetGuards(t *testing.T) {
	b := &Bridge{}
	if err := b.RigSetFreq(100); !errors.Is(err, ErrRigRange) {
		t.Errorf("range: %v", err)
	}
	if err := b.RigSetFreq(14074000); !errors.Is(err, ErrRigOffline) {
		t.Errorf("offline: %v", err)
	}
	if err := b.RigSetMode("wfm"); !errors.Is(err, ErrRigMode) {
		t.Errorf("mode: %v", err)
	}
	if err := b.RigSetMode("usb"); !errors.Is(err, ErrRigOffline) {
		t.Errorf("mode offline: %v", err)
	}
}

func TestRigSplitTargetsSliceA(t *testing.T) {
	b, _ := newTestBridge(t)
	fc := &fakeCommander{}
	b.SetCommander(fc)
	b.mu.Lock()
	b.state.deviceOnline = true
	b.slices = map[int]flexradio.SliceStatus{
		0: {Index: 0, Letter: "A", FreqHz: 14025000, Mode: "USB", Active: true},
		1: {Index: 1, Letter: "B", FreqHz: 14195000, Mode: "CW", TX: true},
	}
	b.mu.Unlock()

	if err := b.RigSetFreq(14030000); err != nil {
		t.Fatal(err)
	}
	if got := fc.tuneCall; len(got) != 1 || got[0].Slice != 0 || got[0].FreqHz != 14030000 {
		t.Errorf("tune went to %+v, want slice 0", got)
	}
	if err := b.RigSetMode("digu"); err != nil {
		t.Fatal(err)
	}
	if got := fc.modeCall; len(got) != 1 || got[0].Slice != 0 {
		t.Errorf("mode went to %+v, want slice 0", got)
	}
	if err := b.RigSetMode("usb"); err != nil || len(fc.modeCall) != 1 {
		t.Errorf("same mode must send nothing: err=%v calls=%+v", err, fc.modeCall)
	}
}

func TestRigSetNoSliceIsOffline(t *testing.T) {
	b, _ := newTestBridge(t)
	b.SetCommander(&fakeCommander{})
	if err := b.RigSetFreq(14074000); !errors.Is(err, ErrRigOffline) {
		t.Errorf("no slice tracked: %v", err)
	}
}
