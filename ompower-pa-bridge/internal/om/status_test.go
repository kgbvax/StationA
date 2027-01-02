package om

import (
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

func apply(t *testing.T, s *Status, toks ...string) {
	t.Helper()
	for _, tok := range toks {
		if !s.Apply(tok, t0) {
			t.Fatalf("token %q not recognized", tok)
		}
	}
}

func TestStatusSnapshot(t *testing.T) {
	var s Status
	apply(t, &s, "ST3110-Beam 20m")
	if !s.Known || !s.PowerOn || !s.Operate || s.PTT || s.Antenna != "3" {
		t.Fatalf("status = %+v", s)
	}
	apply(t, &s, "STF000-")
	if s.PowerOn || s.Operate || s.Antenna != "" {
		t.Fatalf("status = %+v", s)
	}
	// PTT without operate is not transmitting.
	apply(t, &s, "ST1101-")
	if s.PTT {
		t.Fatal("PTT set while in standby")
	}
	apply(t, &s, "STA111-")
	if s.Antenna != "10" || !s.PTT {
		t.Fatalf("status = %+v", s)
	}
}

func TestStatusInfo(t *testing.T) {
	var s Status
	apply(t, &s, "INFO:12345,OM2000A+,5.46,1234")
	if !s.HasInfo || s.Serial != "12345" || s.Model != "OM2000A+" || s.Firmware != "5.46" || s.Hours != 1234 {
		t.Fatalf("info = %+v", s)
	}
	var s2 Status
	apply(t, &s2, "INFO:7,OM4001A FCC,extra,6.10b,-5,ATU")
	if s2.Model != "OM4001A FCC" || s2.Firmware != "6.10" || s2.Hours != -5 {
		t.Fatalf("info = %+v", s2)
	}
	if !IsSmallModel("OM2000A+") || IsSmallModel("OM4001A") {
		t.Fatal("IsSmallModel")
	}
}

func TestStatusEvents(t *testing.T) {
	var s Status
	apply(t, &s, "WA120")
	if !s.PowerOn || s.WarmupS != 120 {
		t.Fatalf("warm-up: %+v", s)
	}
	apply(t, &s, "PAON", "OPERATE", "PTTON", "PO900,PR10,PI30.0", "IP650", "TE168")
	if s.WarmupS != 0 || !s.Operate || !s.PTT || s.FwdW != 900 || s.PlateMA != 650 || s.TempC != 84 {
		t.Fatalf("on air: %+v", s)
	}
	apply(t, &s, "PTTOFF")
	if s.PTT || s.FwdW != 0 || s.PlateMA != 0 {
		t.Fatalf("after PTTOFF: %+v", s)
	}
	apply(t, &s, "COON", "CO45")
	if !s.Cooling || s.CooldownS != 45 || s.Operate {
		t.Fatalf("cool-down: %+v", s)
	}
	apply(t, &s, "PAOFF")
	if s.PowerOn || s.Cooling {
		t.Fatalf("off: %+v", s)
	}
}

func TestStatusTemperatureRange(t *testing.T) {
	var s Status
	apply(t, &s, "TE300") // 150 °C: outside the plausible range, ignored
	if s.HasTemp {
		t.Fatalf("implausible temperature accepted: %+v", s)
	}
}

func TestStatusFaultVersusFrequency(t *testing.T) {
	var s Status
	apply(t, &s, "FA00014074000")
	if s.FreqKHz != 14074 || s.Fault != "" {
		t.Fatalf("FA frequency: %+v", s)
	}
	apply(t, &s, "FA7")
	if s.Fault != "screen voltage is low (FA7)" || s.HardFault {
		t.Fatalf("FA fault: %+v", s)
	}
	apply(t, &s, "FR:7074")
	if s.FreqKHz != 7074 {
		t.Fatalf("FR: %+v", s)
	}
}

func TestStatusCodeTexts(t *testing.T) {
	var s Status
	apply(t, &s, "FA6", "WG11")
	if s.Fault != "screen current is too high (FA6)" || s.Warning != "SWR is too high (WG11)" {
		t.Fatalf("code texts: fault %q, warning %q", s.Fault, s.Warning)
	}
	for code := 1; code <= 15; code++ {
		if codeTexts[code] == "" {
			t.Errorf("no text for code %d", code)
		}
	}
	apply(t, &s, "WG42")
	if s.Warning != "warning WG42" {
		t.Fatalf("unknown code: %q", s.Warning)
	}
}

func TestStatusFaultAging(t *testing.T) {
	var s Status
	apply(t, &s, "FA3", "WG12")
	s.Age(t0.Add(latchHold - time.Second))
	if s.Fault == "" || s.Warning == "" {
		t.Fatal("codes aged out too early")
	}
	s.Age(t0.Add(latchHold + time.Second))
	if s.Fault != "" || s.Warning != "" {
		t.Fatalf("codes did not age out: %+v", s)
	}
}

func TestStatusHardFaultLatches(t *testing.T) {
	var s Status
	apply(t, &s, "OPERATE", "HF")
	if !s.HardFault || s.Operate {
		t.Fatalf("HF: %+v", s)
	}
	s.Age(t0.Add(time.Hour))
	if s.Fault == "" {
		t.Fatal("hard fault aged out")
	}
	apply(t, &s, "OK")
	if s.Fault != "" || s.HardFault {
		t.Fatalf("OK did not clear: %+v", s)
	}
}

func TestStatusUnknownToken(t *testing.T) {
	var s Status
	if s.Apply("XYZZY", t0) {
		t.Fatal("unknown token accepted")
	}
}

func TestStatusApplyMeterKeepsFrequencyAndPlate(t *testing.T) {
	s := Status{FreqKHz: 14074, PlateMA: 500}
	s.ApplyMeter(&Meter{FwdW: 10})
	if s.FreqKHz != 14074 || s.PlateMA != 500 || s.FwdW != 10 {
		t.Fatalf("status = %+v", s)
	}
}

// Replies captured from the station's OM2000A+ (firmware 04.30, 2026-12-27).
func TestLiveCapture(t *testing.T) {
	var s Status
	p := NewParser()
	for _, chunk := range []string{"COFF;", "CON;", "ST0110", "- NO ANTENNA SWITCH;", "INFO:1808,2302012", ",0,04.30,522770;", "TE57;", "FR7150;"} {
		for _, m := range p.Feed([]byte(chunk)) {
			if !s.Apply(m.Token, time.Now()) {
				t.Errorf("unknown token %q", m.Token)
			}
		}
	}
	if !s.Known || !s.PowerOn || !s.Operate || s.PTT || s.TempC != 28.5 || s.FreqKHz != 7150 {
		t.Errorf("status = %+v", s)
	}
	if !s.HasInfo || s.Model != "" || s.Firmware != "04.30" {
		t.Errorf("a numeric type field must not become the model: %+v", s)
	}
}

// The live PA sends ST with power 0 between the WA tokens of the warm-up.
func TestWarmupKeepsPowerOn(t *testing.T) {
	var s Status
	now := time.Now()
	for _, tok := range []string{"WA180", "ST0000- NO ANTENNA SWITCH", "WA179", "ST0000- NO ANTENNA SWITCH"} {
		s.Apply(tok, now)
		if !s.PowerOn || s.WarmupS == 0 || s.Operate {
			t.Fatalf("after %s: %+v", tok, s)
		}
	}
	done := s
	done.Apply("ST0100- NO ANTENNA SWITCH", now)
	if !done.PowerOn || done.WarmupS != 0 {
		t.Errorf("warm-up finished: %+v", done)
	}
	s.Apply("ST0000- NO ANTENNA SWITCH", now.Add(warmupStale+time.Second))
	if s.PowerOn || s.WarmupS != 0 {
		t.Errorf("warm-up cancelled: %+v", s)
	}
}
