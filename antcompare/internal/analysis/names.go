package analysis

import (
	"fmt"
	"math"
	"strings"
)

// Names are the names shown to the reader for side A and side B: normally the
// antennas, in a control run the two calls. Every difference is B minus A, so a
// positive value means B is stronger.
type Names struct{ A, B string }

// NamesOf names the antennas a and b: the label, else "port <port>", else "A" or
// "B".
func NamesOf(a, b Antenna) Names {
	return Names{A: antennaName(a), B: antennaName(b)}.orDefault()
}

func antennaName(a Antenna) string {
	if l := strings.TrimSpace(a.Label); l != "" {
		return l
	}
	if p := strings.TrimSpace(a.Port); p != "" {
		return "port " + p
	}
	return ""
}

// CallNames names the sides of a control run by their calls: "call DL9ET" and
// "call DL9ET/P", else "call A" and "call B".
func CallNames(callA, callB string) Names {
	n := Names{A: "call A", B: "call B"}
	if c := strings.TrimSpace(callA); c != "" {
		n.A = "call " + c
	}
	if c := strings.TrimSpace(callB); c != "" {
		n.B = "call " + c
	}
	return n
}

// GammaNames names the two sides of the call effect (secondary call minus primary
// call): "call DL9ET" for the primary call (A) and "call DL9ET/P" for the
// secondary call (B), else "primary call" and "secondary call".
func GammaNames(primary, secondary string) Names {
	n := Names{A: "primary call", B: "secondary call"}
	if c := strings.TrimSpace(primary); c != "" {
		n.A = "call " + c
	}
	if c := strings.TrimSpace(secondary); c != "" {
		n.B = "call " + c
	}
	return n
}

func (n Names) orDefault() Names {
	if strings.TrimSpace(n.A) == "" {
		n.A = "A"
	}
	if strings.TrimSpace(n.B) == "" {
		n.B = "B"
	}
	return n
}

// Verdict maps a verdict constant to display text that names the sides:
// VerdictBBetter becomes "<B> better", VerdictABetter "<A> better". The other
// verdicts do not name a side and stay as they are; "" becomes VerdictTooFew.
func (n Names) Verdict(v string) string {
	n = n.orDefault()
	switch v {
	case VerdictBBetter:
		return n.B + " better"
	case VerdictABetter:
		return n.A + " better"
	case "":
		return VerdictTooFew
	}
	return v
}

// Stronger is the name of the side that a difference d (B minus A, dB) favours,
// or "" when d rounds to 0.0 dB.
func (n Names) Stronger(d float64) string {
	n = n.orDefault()
	switch {
	case math.IsNaN(d) || math.Abs(d) < 0.05:
		return ""
	case d > 0:
		return n.B
	}
	return n.A
}

// Diff says a difference d (B minus A, dB) in words: "<B> stronger by 3.4 dB",
// "<A> stronger by 2.0 dB" or "no difference".
func (n Names) Diff(d float64) string {
	s := n.Stronger(d)
	if s == "" {
		return "no difference"
	}
	return fmt.Sprintf("%s stronger by %.1f dB", s, math.Abs(d))
}

// CI says the 95 % interval [lo, hi] of a difference d (B minus A, dB), with to
// between the limits (" to ", " .. "). With a stronger side the interval is
// turned to that side: "1.0 to 4.0 dB" goes with "<A> stronger by 2.5 dB". With
// no difference it stays B minus A and says so: "-1.0 to +0.9 dB, positive = <B>
// stronger".
func (n Names) CI(d, lo, hi float64, to string) string {
	n = n.orDefault()
	if n.Stronger(d) == "" {
		return Signed1(lo) + to + Signed1(hi) + " dB, positive = " + n.B + " stronger"
	}
	if d < 0 {
		lo, hi = -hi, -lo
	}
	return plain1(lo) + to + plain1(hi) + " dB"
}

// Round1 rounds v to one decimal and turns -0 into 0, so that "%.1f" never prints
// "-0.0".
func Round1(v float64) float64 {
	v = math.Round(v*10) / 10
	if v == 0 {
		return 0
	}
	return v
}

// plain1 is v with one decimal; "–" for a missing value.
func plain1(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return "–"
	}
	return fmt.Sprintf("%.1f", Round1(v))
}

// Signed1 is v with one decimal and an explicit sign; 0 is "0.0", a missing value
// "–".
func Signed1(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return "–"
	}
	v = Round1(v)
	if v == 0 {
		return "0.0"
	}
	return fmt.Sprintf("%+.1f", v)
}
