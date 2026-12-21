// SPDX-License-Identifier: AGPL-3.0-or-later

package rigctld

import (
	"strings"
	"testing"

	"flexbridge/internal/bridge"
)

type fakeRig struct {
	snap    bridge.RigSnapshot
	freq    int64
	mode    string
	freqErr error
	modeErr error
}

func (f *fakeRig) RigSnapshot() bridge.RigSnapshot { return f.snap }
func (f *fakeRig) RigSetFreq(hz int64) error       { f.freq = hz; return f.freqErr }
func (f *fakeRig) RigSetMode(m string) error {
	f.mode = m
	return f.modeErr
}

func newTest() (*Server, *fakeRig) {
	r := &fakeRig{snap: bridge.RigSnapshot{Online: true, VFOHz: 14074000, TXHz: 14074000, Mode: "usb", TXMode: "usb"}}
	return New(r, "test", nil), r
}

func TestHandle(t *testing.T) {
	s, r := newTest()
	cases := []struct{ in, want string }{
		{"f", "14074000\n"},
		{"+f", "get_freq:\nFrequency: 14074000\nRPRT 0\n"},
		{`\get_freq`, "14074000\n"},
		{"m", "USB\n2400\n"},
		{"+m", "get_mode:\nMode: USB\nPassband: 2400\nRPRT 0\n"},
		{"t", "0\n"},
		{"s", "0\nVFOA\n"},
		{"v", "VFOA\n"},
		{`\chk_vfo`, "0\n"},
		{`\get_lock_mode`, "0\nRPRT 0\n"},
		{"F 7074000", "RPRT 0\n"},
		{"+F 7074000.000000", "set_freq: 7074000.000000\nRPRT 0\n"},
		{"F currVFO 7074000", "RPRT 0\n"},
		{"M currVFO USB 0", "RPRT 0\n"},
		{"f VFOA", "14074000\n"},
		{"F abc", "RPRT -1\n"},
		{"F", "RPRT -1\n"},
		{"M PKTUSB 0", "RPRT 0\n"},
		{"M LSB 0", "RPRT 0\n"},
		{"M FM 0", "RPRT 0\n"},
		{"M WFM 0", "RPRT -1\n"},
		{"T 1", "RPRT -11\n"},
		{"T 0", "RPRT 0\n"},
		{"S 1 VFOB", "RPRT -11\n"},
		{"zzz", "RPRT -4\n"},
		{"", ""},
	}
	for _, c := range cases {
		got, closeConn := s.Handle(c.in)
		if got != c.want || closeConn {
			t.Errorf("Handle(%q) = %q, %v; want %q", c.in, got, closeConn, c.want)
		}
	}
	if r.freq != 7074000 || r.mode != "fm" {
		t.Errorf("rig got freq=%d mode=%q", r.freq, r.mode)
	}
	if got, c := s.Handle("q"); !c || got != "RPRT 0\n" {
		t.Errorf("q = %q, %v; want RPRT 0 and close", got, c)
	}
}

func TestOfflineAndSplit(t *testing.T) {
	s, r := newTest()
	r.snap = bridge.RigSnapshot{Online: false}
	for _, in := range []string{"f", "m", "i"} {
		if got, _ := s.Handle(in); got != "RPRT -9\n" {
			t.Errorf("offline %q = %q", in, got)
		}
	}
	r.snap = bridge.RigSnapshot{Online: true, VFOHz: 14025000, TXHz: 14195000, Mode: "cw", Wire: "CW",
		TXMode: "usb", TXWire: "USB", Split: true, TX: true}
	for in, want := range map[string]string{
		"f": "14025000\n", "i": "14195000\n", "s": "1\nVFOB\n", "t": "1\n", "m": "CW\n500\n",
		"x": "USB\n2400\n", // split TX mode is the TX slice's, not VFO A's
	} {
		if got, _ := s.Handle(in); got != want {
			t.Errorf("split %q = %q want %q", in, got, want)
		}
	}
	r.freqErr = bridge.ErrRigOffline
	if got, _ := s.Handle("F 7074000"); got != "RPRT -9\n" {
		t.Errorf("offline set = %q", got)
	}
	r.freqErr = bridge.ErrRigRange
	if got, _ := s.Handle("F 100"); got != "RPRT -1\n" {
		t.Errorf("range set = %q", got)
	}
}

func TestDumpStateShape(t *testing.T) {
	s, _ := newTest()
	got, _ := s.Handle(`\dump_state`)
	if !strings.HasPrefix(got, "1\n1\n0\n") || !strings.HasSuffix(got, "done\n") {
		t.Errorf("dump_state shape: %q", got)
	}
	// The advertised mode mask must cover every mode `M` accepts and `m`
	// reports, data modes included (RTTY 0x10, PKTLSB 0x400, PKTUSB 0x800).
	lines := strings.Split(got, "\n")
	if f := strings.Fields(lines[3]); len(f) < 3 || f[2] != "0xc3f" {
		t.Errorf("rx range modes = %q, want 0xc3f", lines[3])
	}
	if f := strings.Fields(lines[5]); len(f) < 3 || f[2] != "0xc3f" {
		t.Errorf("tx range modes = %q, want 0xc3f", lines[5])
	}
	if lines[7] != "0xc3f 1" {
		t.Errorf("tuning steps = %q, want 0xc3f 1", lines[7])
	}
	if lines[9] != "0xc1c 2400" {
		t.Errorf("filter = %q, want 0xc1c 2400 (SSB, RTTY, PKT)", lines[9])
	}
}

func TestModes(t *testing.T) {
	s, r := newTest()
	for in, want := range map[string]string{"M PKTUSB 0": "digu", "M PKTLSB 0": "digl", "M RTTY 0": "digu", "M CWR 0": "cw", "M AM 0": "am", "M USB 0": "usb"} {
		if got, _ := s.Handle(in); got != "RPRT 0\n" || r.mode != want {
			t.Errorf("%s -> %q mode=%q want %q", in, got, r.mode, want)
		}
	}
	for wire, want := range map[string]string{"DIGU": "PKTUSB\n2400\n", "DIGL": "PKTLSB\n2400\n"} {
		r.snap.Wire = wire
		r.snap.Mode = "data"
		if got, _ := s.Handle("m"); got != want {
			t.Errorf("m with %s = %q want %q", wire, got, want)
		}
	}
}

func TestSplitOffHonest(t *testing.T) {
	s, r := newTest()
	if got, _ := s.Handle("S 0 VFOA"); got != "RPRT 0\n" {
		t.Errorf("split off while not split = %q", got)
	}
	r.snap.Split = true
	if got, _ := s.Handle("S 0 VFOA"); got != "RPRT -11\n" {
		t.Errorf("split off while split = %q", got)
	}
}

func TestVFOInfo(t *testing.T) {
	s, _ := newTest()
	got, _ := s.Handle("get_vfo_info VFOA")
	if got != "14074000\nUSB\n2400\n0\n0\n" {
		t.Errorf("get_vfo_info = %q", got)
	}
}
