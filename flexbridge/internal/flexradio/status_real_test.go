package flexradio

import "testing"

// Tests for the real firmware formats observed on a FLEX-8400 (SmartSDR
// v4.2.20). These guard against the parser mismatches that initially broke
// the live deployment.

func TestParseSlice_RF_frequencyMHz(t *testing.T) {
	// Real firmware uses RF_frequency=<MHz float> and agc_mode=<mode>.
	body := "RF_frequency=3.800000 mode=LSB filter_lo=-2800 filter_hi=-100 agc_mode=med active=1 tx=1"
	s, err := ParseSlice("0", body)
	if err != nil {
		t.Fatal(err)
	}
	if s.FreqHz != 3_800_000 {
		t.Errorf("FreqHz = %d, want 3800000", s.FreqHz)
	}
	if s.Mode != "LSB" {
		t.Errorf("Mode = %q", s.Mode)
	}
	if s.AGCMode != "med" {
		t.Errorf("AGCMode = %q, want med", s.AGCMode)
	}
	if !s.Active || !s.TX {
		t.Errorf("Active=%v TX=%v, want true/true", s.Active, s.TX)
	}
	if s.FilterLow != -2800 || s.FilterHigh != -100 {
		t.Errorf("filter = [%d,%d], want [-2800,-100]", s.FilterLow, s.FilterHigh)
	}
}

func TestParseSlice_FrequencyPrecision(t *testing.T) {
	// 14.070.000 Hz expressed as MHz float.
	s, err := ParseSlice("0", "RF_frequency=14.070000 mode=USB")
	if err != nil {
		t.Fatal(err)
	}
	if s.FreqHz != 14_070_000 {
		t.Errorf("FreqHz = %d, want 14070000", s.FreqHz)
	}
}

func TestParseSlice_LegacyFreqStillWorks(t *testing.T) {
	// Older firmware used freq=<dotted Hz>. Still accepted.
	s, err := ParseSlice("0", "freq=14.100.000 mode=USB agc=FAST")
	if err != nil {
		t.Fatal(err)
	}
	if s.FreqHz != 14_100_000 {
		t.Errorf("FreqHz = %d, want 14100000", s.FreqHz)
	}
	if s.AGCMode != "FAST" {
		t.Errorf("AGCMode = %q, want FAST (legacy agc field)", s.AGCMode)
	}
}

func TestParseSlice_HFFrequency(t *testing.T) {
	cases := map[string]int64{
		"3.500000":   3_500_000,
		"7.074000":   7_074_000,
		"14.070000":  14_070_000,
		"50.150000":  50_150_000,
		"144.500000": 144_500_000,
	}
	for mhz, want := range cases {
		s, err := ParseSlice("0", "RF_frequency="+mhz+" mode=USB")
		if err != nil {
			t.Errorf("RF_frequency=%s: %v", mhz, err)
			continue
		}
		if s.FreqHz != want {
			t.Errorf("RF_frequency=%s -> %d, want %d", mhz, s.FreqHz, want)
		}
	}
}

func TestParseSlice_IndexLetter(t *testing.T) {
	// SmartSDR letters its slices (index_letter=A/B/…); CAT maps VFO A/B to
	// them, so the bridge's split detection keys on the letter, not the index.
	s, err := ParseSlice("1", "RF_frequency=14.105000 mode=USB active=0 tx=1 index_letter=B")
	if err != nil {
		t.Fatal(err)
	}
	if s.Letter != "B" {
		t.Errorf("Letter = %q, want B", s.Letter)
	}
	// Partial update without the field keeps the letter.
	cur, _ := ParseSlice("1", "RF_frequency=14.110000", s)
	if cur.Letter != "B" {
		t.Errorf("Letter after partial update = %q, want B", cur.Letter)
	}
	// Never reported: empty (the bridge falls back to the lowest index).
	n, _ := ParseSlice("0", "RF_frequency=14.100000 mode=USB active=1")
	if n.Letter != "" {
		t.Errorf("Letter = %q, want empty", n.Letter)
	}
}

func TestParseSlice_PartialUpdatePreservesActive(t *testing.T) {
	// SmartSDR sends partial updates: only changed fields are included.
	// A frequency-only update must not clobber Active=true from the previous state.
	prev, _ := ParseSlice("0", "RF_frequency=14.100000 mode=USB active=1 tx=0")
	if !prev.Active {
		t.Fatal("initial parse: Active should be true")
	}

	// Frequency-only update — no active= key in the payload.
	cur, err := ParseSlice("0", "RF_frequency=14.200000", prev)
	if err != nil {
		t.Fatal(err)
	}
	if cur.FreqHz != 14_200_000 {
		t.Errorf("FreqHz = %d, want 14200000", cur.FreqHz)
	}
	if !cur.Active {
		t.Error("Active dropped to false on partial frequency update; want true carried over from prev")
	}
	if cur.Mode != "USB" {
		t.Errorf("Mode = %q, want USB carried over from prev", cur.Mode)
	}
}

func TestParseSlice_RFFrequencyRounding(t *testing.T) {
	// int64(mhz*1e6) truncates toward zero and gives 1 Hz low for ~1.2% of
	// 10-Hz-step values, because the double product lands just below the
	// integer (e.g. RF_frequency=2.000040 -> 2.0000399999999998 * 1e6). The
	// conversion must use math.Round. These cases all truncate wrong without it.
	cases := map[string]int64{
		"2.000040":  2_000_040,
		"2.000050":  2_000_050,
		"2.000110":  2_000_110,
		"14.100000": 14_100_000, // baseline, already exact
		"3.800000":  3_800_000,
		"7.074000":  7_074_000,
	}
	for mhz, want := range cases {
		s, err := ParseSlice("0", "RF_frequency="+mhz+" mode=USB")
		if err != nil {
			t.Fatalf("RF_frequency=%s: %v", mhz, err)
		}
		if s.FreqHz != want {
			t.Errorf("RF_frequency=%s -> %d, want %d", mhz, s.FreqHz, want)
		}
	}
}

func TestParseSlice_MalformedFreqKeepsOtherFields(t *testing.T) {
	// A malformed RF_frequency must be skipped (prev freq retained) and the
	// rest of the incremental frame still applied. The parser must NOT return an
	// error that would make the bridge drop the whole frame.
	prev, err := ParseSlice("0", "RF_frequency=14.100000 mode=CW active=1 tx=0")
	if err != nil {
		t.Fatal(err)
	}

	// Empty RF_frequency value, plus mode/tx/active changes.
	cur, err := ParseSlice("0", "RF_frequency= mode=USB tx=1 active=1", prev)
	if err != nil {
		t.Fatalf("malformed RF_frequency must not be fatal: %v", err)
	}
	if cur.FreqHz != 14_100_000 {
		t.Errorf("FreqHz = %d, want retained 14100000", cur.FreqHz)
	}
	if cur.Mode != "USB" {
		t.Errorf("Mode = %q, want USB (applied despite bad freq)", cur.Mode)
	}
	if !cur.TX {
		t.Error("TX = false, want true (applied despite bad freq)")
	}
	if !cur.Active {
		t.Error("Active = false, want true (applied despite bad freq)")
	}

	// A non-numeric RF_frequency is handled the same way.
	cur2, err := ParseSlice("0", "RF_frequency=garbage mode=FM", prev)
	if err != nil {
		t.Fatalf("garbage RF_frequency must not be fatal: %v", err)
	}
	if cur2.FreqHz != 14_100_000 {
		t.Errorf("FreqHz = %d, want retained 14100000", cur2.FreqHz)
	}
	if cur2.Mode != "FM" {
		t.Errorf("Mode = %q, want FM (applied despite bad freq)", cur2.Mode)
	}
}

func TestParseSlice_RealInterlock(t *testing.T) {
	// Confirm the interlock parser copes with the real READY state.
	is := ParseInterlock("state=READY reason= source= tx_allowed=1 amplifier=")
	if is.State != InterlockReady {
		t.Errorf("State = %q, want READY", is.State)
	}
	if is.Transmitting {
		t.Error("READY should not be Transmitting")
	}
}

func TestParseProfile_RealMicList(t *testing.T) {
	// Captured live on a FLEX-8400 (SmartSDR v4.2.20) as the reply to the
	// one-shot `profile mic info` command. The radio emits an authoritative
	// full-snapshot list frame: caret-delimited names (which contain spaces),
	// terminated by a trailing caret. This guards the raw-body parser against
	// any future drift back to space-splitting (which would mangle names like
	// "Default FHM-1" and "Default PR781 ESSB 3_2k").
	const raw = "mic list=Default^Default FHM-1^Default FHM-1 DX^Default FHM-2^" +
		"Default FHM-2 DX^Default FHM-2 ESSB^Default FHM-3^Default FHM-3 DX^" +
		"Default FHM-3 ESSB^Default HDST Condenser^Default HDST Dynamic^" +
		"Default HM-Pro^Default PR781^Default PR781 ESSB 3_2k^Default ProSet HC6^" +
		"Inrad M629^Inrad M650^iOS_default_Profile^macOS_default_Profile^" +
		"radiosport DX M20^radiosport DX M207^radiosport DX M208^radiosport DX M350-ADJ^" +
		"radiosport WIDE M20^radiosport WIDE M207^radiosport WIDE M208^radiosport WIDE M350-ADJ^" +
		"RTTYDefault^"
	p := ParseProfile(raw)
	if p.Type != "mic" || !p.IsList {
		t.Fatalf("Type=%q IsList=%v, want mic/true", p.Type, p.IsList)
	}
	// Spot-check names that contain spaces and a trailing-caret survivor.
	wantContains := []string{
		"Default", "Default FHM-1", "Default PR781 ESSB 3_2k",
		"Default ProSet HC6", "RTTYDefault",
	}
	have := map[string]bool{}
	for _, n := range p.Names {
		have[n] = true
	}
	for _, w := range wantContains {
		if !have[w] {
			t.Errorf("missing name %q in parsed list (%d names)", w, len(p.Names))
		}
	}
	// The trailing caret must NOT produce an empty trailing entry.
	for _, n := range p.Names {
		if n == "" {
			t.Error("parsed an empty name from the trailing caret")
		}
	}
	if p.IsCurrent {
		t.Error("IsCurrent = true for a list frame, want false")
	}
}

// TestParseTransmit_RealFirmware guards the `transmit` status frames the
// FLEX-8400 (fw v4.2.20) sends after `sub tx all`, captured verbatim on shari
// 2026-10-06. The power fields arrive split across two frames, so ParseTransmit
// must report per-field presence (the bridge merges them).
func TestParseTransmit_RealFirmware(t *testing.T) {
	lines := []string{
		"S5E719E98|transmit tx_rf_power_changes_allowed=1 tune=0 tune_mode=single_tone mon_available=1 max_power_level=100",
		"S5E719E98|transmit freq=14.213000 rfpower=37 tunepower=10 tx_slice_mode=USB hwalc_enabled=0 inhibit=0 dax=1 sb_monitor=1 mon_gain_sb=48 mon_pan_sb=50 met_in_rx=1 am_carrier_level=83 mic_selection=ACC mic_level=85 mic_boost=0 mic_bias=1 mic_acc=1 compander=0 compander_level=60 vox_enable=0 vox_level=39 vox_delay=12 speech_processor_enable=1 speech_processor_level=2 lo=350 hi=2950 tx_filter_changes_allowed=1 tx_antenna=ANT1 pitch=600 speed=30 iambic=1 iambic_mode=1 swap_paddles=0 break_in=1 break_in_delay=5 cwl_enabled=0 sidetone=1 mon_gain_cw=80 mon_pan_cw=50 synccwx=1",
	}
	var got []TransmitStatus
	for _, l := range lines {
		f, err := ParseFrame(l)
		if err != nil {
			t.Fatalf("ParseFrame(%q): %v", l, err)
		}
		if f.Kind != FrameStatus || f.Topic != "transmit" || f.TopicArgs != "" {
			t.Fatalf("frame = kind %v topic %q args %q, want status/transmit/no args", f.Kind, f.Topic, f.TopicArgs)
		}
		got = append(got, ParseTransmit(f.RawBody))
	}
	if g := got[0]; !g.HasMax || g.MaxPowerLevel != 100 || g.HasRF || g.HasTune {
		t.Errorf("frame 1 = %+v, want only max_power_level=100", g)
	}
	if g := got[1]; !g.HasRF || g.RFPower != 37 || !g.HasTune || g.TunePower != 10 || g.HasMax {
		t.Errorf("frame 2 = %+v, want rfpower=37 tunepower=10", g)
	}
	// tune= is the TUNE carrier flag (frame 1 carries tune=0, frame 2 none).
	if g := got[0]; !g.HasTuneOn || g.TuneOn {
		t.Errorf("frame 1 tune flag = %+v, want present and off", g)
	}
	if g := got[1]; g.HasTuneOn {
		t.Errorf("frame 2 tune flag = %+v, want absent", g)
	}
}

// SmartSDR client ownership (sub client all). Frame shapes follow FlexLib's
// parser for SmartSDR v3/v4 (client status, display pan and slice status all
// carry the owning GUI client's handle). Station names encode spaces as 0x7f.

func TestParseClient_ConnectedAndDisconnected(t *testing.T) {
	f, err := ParseFrame("S0|client 0x5a1c3f2b connected local_ptt=1 client_id=0B7C6C65-5E1A-4F0E-9D4C-1A2B3C4D5E6F program=SmartSDR-Win station=BWPC\x7fShack")
	if err != nil {
		t.Fatal(err)
	}
	c, ok := ParseClient(f.TopicArgs, f.RawBody)
	if !ok {
		t.Fatal("ParseClient ok=false")
	}
	if c.Handle != "0x5A1C3F2B" || !c.Connected || c.Program != "SmartSDR-Win" || c.Station != "BWPC Shack" || !c.LocalPTT {
		t.Errorf("connected = %+v", c)
	}

	f, _ = ParseFrame("S0|client 0x5A1C3F2B disconnected forced=0 wan_validation_failed=0 duplicate_client_id=0")
	d, ok := ParseClient(f.TopicArgs, f.RawBody, c)
	if !ok || d.Connected || d.Station != "BWPC Shack" {
		t.Errorf("disconnected = %+v ok=%v, want Connected=false with station carried over", d, ok)
	}
}

func TestParsePanSlice_ClientHandle(t *testing.T) {
	f, _ := ParseFrame("S0|display pan 0x40000001 client_handle=0x2B3C4D5E wnb=0 wnb_level=50 band_zoom=0 segment_zoom=0 x_pixels=1024 y_pixels=700 center=24.940000 bandwidth=0.200000 min_dbm=-135.00 max_dbm=-40.00 fps=25 average=50 weighted_average=0 rfgain=0 rxant=ANT1 wide=0 loopa=0 loopb=0 band=12 daxiq_channel=0 waterfall=0x42000001 min_bw=0.004920 max_bw=14.745601 xvtr= pre=")
	p := ParsePan(f.TopicArgs, f.RawBody)
	if p.Handle != "0x40000001" || p.ClientHandle != "0x2B3C4D5E" || p.Band != 12 {
		t.Errorf("pan = %+v", p)
	}
	// Incremental update without client_handle keeps the owner.
	f, _ = ParseFrame("S0|display pan 0x40000001 center=24.950000")
	p = ParsePan(f.TopicArgs, f.RawBody, p)
	if p.ClientHandle != "0x2B3C4D5E" || p.Band != 12 || p.CenterHz != 24_950_000 {
		t.Errorf("pan after incremental = %+v", p)
	}

	f, _ = ParseFrame("S0|slice 1 in_use=1 sample_rate=24000 RF_frequency=24.940000 client_handle=0x2B3C4D5E index_letter=B rit_on=0 pan=0x40000001 mode=USB filter_lo=100 filter_hi=2900 agc_mode=med active=1 tx=0")
	s, _ := ParseSlice(f.TopicArgs, f.RawBody)
	if s.ClientHandle != "0x2B3C4D5E" || s.PanHandle != "0x40000001" {
		t.Errorf("slice = %+v", s)
	}
}

func TestNormalizeClientHandle(t *testing.T) {
	for in, want := range map[string]string{
		"0x5a1c3f2b": "0x5A1C3F2B",
		"0X0000ABCD": "0x0000ABCD",
		"ABCD":       "0x0000ABCD",
		"":           "",
		"bogus":      "bogus",
	} {
		if got := NormalizeClientHandle(in); got != want {
			t.Errorf("NormalizeClientHandle(%q) = %q, want %q", in, got, want)
		}
	}
}
