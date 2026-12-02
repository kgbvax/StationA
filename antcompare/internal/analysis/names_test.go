package analysis

import "testing"

func TestNamesVerdict(t *testing.T) {
	nm := NamesOf(Antenna{Port: "port3", Label: "Vertical"}, Antenna{Port: "port6", Label: "Fan dipole"})
	for v, want := range map[string]string{
		VerdictBBetter: "Fan dipole better",
		VerdictABetter: "Vertical better",
		VerdictEqual:   VerdictEqual,
		VerdictUnclear: VerdictUnclear,
		VerdictTooFew:  VerdictTooFew,
		"":             VerdictTooFew,
	} {
		if got := nm.Verdict(v); got != want {
			t.Errorf("Verdict(%q) = %q, want %q", v, got, want)
		}
	}
	if got := (Names{}).Verdict(VerdictBBetter); got != "B better" {
		t.Errorf("empty labels: %q", got)
	}
}

func TestNamesDiff(t *testing.T) {
	nm := Names{A: "Vertical", B: "Fan dipole"}
	for d, want := range map[float64]string{
		3.42:  "Fan dipole stronger by 3.4 dB",
		-2.0:  "Vertical stronger by 2.0 dB",
		0.01:  "no difference",
		-0.04: "no difference",
	} {
		if got := nm.Diff(d); got != want {
			t.Errorf("Diff(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestNamesOfFallback(t *testing.T) {
	for _, c := range []struct {
		a, b Antenna
		want Names
	}{
		{Antenna{Port: "port3", Label: "Vertical"}, Antenna{Port: "port6", Label: "Fan dipole"}, Names{"Vertical", "Fan dipole"}},
		{Antenna{Port: "3"}, Antenna{Port: "6", Label: " "}, Names{"port 3", "port 6"}},
		{Antenna{}, Antenna{}, Names{"A", "B"}},
	} {
		if got := NamesOf(c.a, c.b); got != c.want {
			t.Errorf("NamesOf(%v, %v) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

func TestCallAndGammaNames(t *testing.T) {
	if got := CallNames("DL9ET", "DL9ET/P"); got != (Names{"call DL9ET", "call DL9ET/P"}) {
		t.Errorf("CallNames = %v", got)
	}
	if got := CallNames("", ""); got != (Names{"call A", "call B"}) {
		t.Errorf("CallNames empty = %v", got)
	}
	if got := GammaNames("DL9ET", "DL9ET/P").Verdict(VerdictBBetter); got != "call DL9ET/P better" {
		t.Errorf("GammaNames verdict = %q", got)
	}
	if got := GammaNames("", ""); got != (Names{"primary call", "secondary call"}) {
		t.Errorf("GammaNames empty = %v", got)
	}
}

func TestNamesCI(t *testing.T) {
	nm := Names{A: "Vertical", B: "Fan dipole"}
	for _, c := range []struct {
		d, lo, hi float64
		want      string
	}{
		{2.5, 1.0, 4.0, "1.0 .. 4.0 dB"},
		{-2.5, -4.0, -1.0, "1.0 .. 4.0 dB"},
		{0.01, -1.0, 0.94, "-1.0 .. +0.9 dB, positive = Fan dipole stronger"},
		{-0.02, -0.04, 0.6, "0.0 .. +0.6 dB, positive = Fan dipole stronger"},
		{1.0, -0.04, 2.0, "0.0 .. 2.0 dB"},
	} {
		if got := nm.CI(c.d, c.lo, c.hi, " .. "); got != c.want {
			t.Errorf("CI(%v, %v, %v) = %q, want %q", c.d, c.lo, c.hi, got, c.want)
		}
	}
	if Signed1(-0.04) != "0.0" || Round1(-0.04) != 0 || Signed1(-0.06) != "-0.1" {
		t.Errorf("Signed1/Round1 print a negative zero")
	}
}
