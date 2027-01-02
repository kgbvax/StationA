package om

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Status is the amplifier state assembled from the protocol tokens.
type Status struct {
	Known     bool // a status snapshot (ST) arrived on this session
	PowerOn   bool // PA on (HV on or warming up)
	Operate   bool
	PTT       bool
	WarmupS   int // >0 while warming up: seconds left
	Cooling   bool
	CooldownS int

	FwdW, RflW, DriveW int
	PlateMA, ScreenMA  int
	FreqKHz            int
	TempC              float64
	HasTemp            bool
	Antenna            string // "1".."10", "" = none or unknown

	// Fault is the latched fault text ("" = none). HardFault is set for
	// HF/HVF/FERROR: those stop the amplifier until a local reset.
	Fault     string
	HardFault bool
	Warning   string

	Model    string
	Serial   string
	Firmware string
	Hours    int // raw counter from INFO; firmware 04.30 counts minutes (inferred)
	HasInfo  bool

	faultAt   time.Time
	warningAt time.Time
	warmupAt  time.Time // last WA token
}

// latchHold is how long a fault or warning code stays latched after its
// last repetition. The protocol has no "fault cleared" token (as far as the
// vendor program shows), so a code that stops repeating ages out.
const latchHold = 30 * time.Second

// warmupStale is how long a warm-up counts as running after the last WA token.
const warmupStale = 5 * time.Second

var (
	rePower   = regexp.MustCompile(`^PO(\d+),PR(\d+),PI(\d+(?:\.\d+)?)$`)
	reNum     = regexp.MustCompile(`^(IP|IS|TE|CO|CT|WA|WG|LO|TU|OT|UP|UM|US|UG|IG)(-?\d+)$`)
	reFreq    = regexp.MustCompile(`^FR:?(\d+)$`)
	reFreqHz  = regexp.MustCompile(`^FA(\d{8,12})$`)
	reFault   = regexp.MustCompile(`^FA([1-9]|1[0-5])$`)
	reStatus  = regexp.MustCompile(`^ST(.)(\d)(\d)(\d)([01-])(.{0,51})$`)
	reAntenna = regexp.MustCompile(`^AN([0-9AF]{1,2})(.{0,51})$`)
	reInfo    = regexp.MustCompile(`^INFO:(\d+),([^,]+),(?:([^,]+),)?(\d+\.\d+)[a-zA-Z]*,(-?\d+)(?:,([A-Z0-9 +]+))?$`)
)

// smallModels use a plate-current scale of 10 mA (vendor DisplaySet.smallPATypes).
var smallModels = map[string]bool{"OM2000A+": true, "OM1700A+": true, "OM2000+": true, "OM1700+": true}

// IsSmallModel reports whether model uses the 10 mA plate-current scale.
func IsSmallModel(model string) bool { return smallModels[strings.TrimSpace(model)] }

// Apply updates s from one text token. It returns false for tokens it does
// not know (the caller may log them).
func (s *Status) Apply(tok string, now time.Time) bool {
	switch tok {
	case "OPERATE":
		s.Operate, s.PTT = true, false
		return true
	case "STBY":
		s.Operate, s.PTT = false, false
		return true
	case "PTTON":
		s.PTT = true
		return true
	case "PTTOFF":
		s.PTT = false
		s.FwdW, s.RflW, s.DriveW, s.PlateMA = 0, 0, 0, 0
		return true
	case "PAON":
		s.PowerOn, s.WarmupS, s.Cooling, s.CooldownS = true, 0, false, 0
		s.clearHard()
		return true
	case "PAOFF":
		s.PowerOn, s.Operate, s.PTT, s.WarmupS, s.Cooling, s.CooldownS = false, false, false, 0, false, 0
		return true
	case "COON":
		s.Cooling, s.Operate, s.PTT = true, false, false
		return true
	case "HF":
		s.setHard("hard fault", now)
		return true
	case "HVF":
		s.setHard("high voltage fault (residual high voltage on the anode)", now)
		return true
	case "FERROR":
		s.setHard("soft start error after power up", now)
		return true
	case "OK":
		s.clearHard()
		return true
	case "CON", "COFF", "MAN", "AUTO", "SAVE", "SAVE USER", "SAVE DEFAULT", "ESC", "AUTOESC", "STOP", "AGAIN", "BADPSW":
		return true
	}

	if m := rePower.FindStringSubmatch(tok); m != nil {
		s.FwdW, _ = strconv.Atoi(m[1])
		s.RflW, _ = strconv.Atoi(m[2])
		d, _ := strconv.ParseFloat(m[3], 64)
		s.DriveW = int(d)
		return true
	}
	if m := reFault.FindStringSubmatch(tok); m != nil {
		code, _ := strconv.Atoi(m[1])
		s.Fault = codeText("fault", "FA", code)
		s.faultAt = now
		return true
	}
	if m := reFreqHz.FindStringSubmatch(tok); m != nil {
		hz, _ := strconv.Atoi(m[1])
		s.FreqKHz = hz / 1000
		return true
	}
	if m := reFreq.FindStringSubmatch(tok); m != nil {
		s.FreqKHz, _ = strconv.Atoi(m[1])
		return true
	}
	if m := reStatus.FindStringSubmatch(tok); m != nil {
		s.Known = true
		s.Antenna = antennaLabel(m[1])
		// During the warm-up ST reports power 0 between the WA countdown
		// tokens (one per second). Power 1, or no WA for warmupStale, ends it.
		on := m[2] == "1"
		if on || now.Sub(s.warmupAt) > warmupStale {
			s.WarmupS = 0
		}
		s.PowerOn = on || s.WarmupS > 0
		s.Operate = on && m[3] == "1"
		s.PTT = s.Operate && m[4] == "1"
		return true
	}
	if m := reAntenna.FindStringSubmatch(tok); m != nil {
		s.Antenna = antennaLabel(m[1])
		return true
	}
	if m := reInfo.FindStringSubmatch(tok); m != nil {
		s.Serial = m[1]
		s.Model = strings.TrimSpace(m[2])
		// Firmware 04.30 sends a number instead of the type name. That is
		// no model: leave it empty, the configured model stays in use.
		if _, err := strconv.Atoi(s.Model); err == nil {
			s.Model = ""
		}
		s.Firmware = m[4]
		s.Hours, _ = strconv.Atoi(m[5])
		s.HasInfo = true
		return true
	}
	if strings.HasPrefix(tok, "AUTO:") {
		return true
	}
	if m := reNum.FindStringSubmatch(tok); m != nil {
		v, _ := strconv.Atoi(m[2])
		switch m[1] {
		case "IP":
			s.PlateMA = v
		case "IS":
			s.ScreenMA = v
		case "TE":
			// Raw half degrees Celsius; the vendor program drops values
			// outside 0..127.5 °C.
			if c := float64(v) / 2; c >= 0 && c < 128 {
				s.TempC, s.HasTemp = c, true
			}
		case "WA":
			s.WarmupS, s.warmupAt = v, now
			s.PowerOn = true
		case "CO":
			s.Cooling, s.CooldownS = true, v
			s.Operate, s.PTT = false, false
		case "WG":
			s.Warning = codeText("warning", "WG", v)
			s.warningAt = now
		}
		return true
	}
	return false
}

// Age clears fault and warning codes that stopped repeating.
func (s *Status) Age(now time.Time) {
	if s.Fault != "" && !s.HardFault && now.Sub(s.faultAt) > latchHold {
		s.Fault = ""
	}
	if s.Warning != "" && now.Sub(s.warningAt) > latchHold {
		s.Warning = ""
	}
}

// ApplyMeter updates s from a fast meter frame.
func (s *Status) ApplyMeter(m *Meter) {
	s.FwdW, s.RflW, s.DriveW, s.ScreenMA = m.FwdW, m.RflW, m.DriveW, m.ScreenMA
	if m.FreqKHz > 0 {
		s.FreqKHz = m.FreqKHz
	}
	if m.HasPlate {
		s.PlateMA = m.PlateMA
	}
}

func (s *Status) setHard(msg string, now time.Time) {
	s.Fault, s.HardFault, s.faultAt = msg, true, now
	s.Operate, s.PTT = false, false
}

func (s *Status) clearHard() {
	if s.HardFault {
		s.Fault, s.HardFault = "", false
	}
}

// antennaLabel maps the protocol antenna character to a label. The
// character is a hex digit (A = 10, the amplifier has up to 10 antenna
// outputs); F means no antenna. Reading 0 as "none" is an inference.
func antennaLabel(c string) string {
	n, err := strconv.ParseInt(c, 16, 32)
	if err != nil || n == 0 || n > 10 {
		return ""
	}
	return strconv.Itoa(int(n))
}
