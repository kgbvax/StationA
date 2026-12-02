package export

import (
	"bytes"
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"antcompare/internal/session"
)

// base is a slot start (divisible by 15).
const base = int64(1_796_000_400)

func at(sec int64) time.Time { return time.Unix(base+sec, 0) }

// fixture: blocks of 4 slots (60 s). A (port3) for slots 0-3, B (port6) for 4-7.
// Station transmits in even slots 0, 2, 4, 6 (0.3 .. 13.0 s into the slot).
// The port changes at 58.5 s (end of slot 3).
func fixture() Timeline {
	evs := []session.Event{
		{T: at(-5), Kind: session.KindStart, Band: "40m",
			A: &session.Antenna{Port: "port3", Label: "Vertical"}, B: &session.Antenna{Port: "port6", Label: "Fan dipole"}},
		{T: at(-5), Kind: session.KindPort, Port: "port3"},
		{T: at(-5), Kind: session.KindFreq, FreqHz: 7_074_000},
		{T: at(58).Add(500 * time.Millisecond), Kind: session.KindPort, Port: "port6"},
		{T: at(125), Kind: session.KindEnd},
	}
	for _, s := range []int64{0, 30, 60, 90} {
		evs = append(evs,
			session.Event{T: at(s).Add(300 * time.Millisecond), Kind: session.KindTX, TX: "tx"},
			session.Event{T: at(s + 13), Kind: session.KindTX, TX: "rx"})
	}
	return NewTimeline(evs)
}

func TestLabelSpotTX(t *testing.T) {
	tl := fixture()
	cases := []struct {
		t      int64
		want   string
		reason string
	}{
		{0, "Vertical", ""},        // slot start stamp
		{30, "Vertical", ""},       // slot 2
		{30 + 13, "Vertical", ""},  // early decoder, late in slot 2
		{45 + 3, "Vertical", ""},   // decode 3 s after slot 2 end
		{60, "Fan dipole", ""},     // slot 4, first B slot
		{75 + 2, "Fan dipole", ""}, // decode after slot 4 -> B
		{90, "Fan dipole", ""},     // slot 6
		{200, "", DropNoSlot},      // after the run
		{52, "", DropNoSlot},       // mid odd slot, no TX near
	}
	for _, c := range cases {
		got, r := tl.LabelSpot(DirTX, base+c.t)
		if got != c.want || r != c.reason {
			t.Errorf("TX t=+%d: got %q/%q, want %q/%q", c.t, got, r, c.want, c.reason)
		}
	}
}

func TestLabelSpotRX(t *testing.T) {
	tl := fixture()
	cases := []struct {
		t    int64
		want string
	}{
		{15, "Vertical"},   // slot 1, RX
		{45, "Vertical"},   // slot 3: port changes at 58.5 > 45+14 -> still stable
		{75, "Fan dipole"}, // slot 5
		{105, "Fan dipole"},
	}
	for _, c := range cases {
		if got, r := tl.LabelSpot(DirRX, base+c.t); got != c.want {
			t.Errorf("RX t=+%d: got %q (%s), want %q", c.t, got, r, c.want)
		}
	}
}

func TestLabelSpotSwitchInsideSlot(t *testing.T) {
	tl := fixture()
	// Move the switch into slot 3 (RX) at 50 s: slot 3 is no longer clean.
	tl.ports[1].t = at(50)
	if got, r := tl.LabelSpot(DirRX, base+45); got != "" || r != DropSwitching {
		t.Errorf("got %q/%q, want drop %q", got, r, DropSwitching)
	}
}

func TestCandidateSlots(t *testing.T) {
	for _, c := range []struct {
		t    int64
		want []int64
	}{
		{0, []int64{-15, 0}},
		{7, []int64{0}},
		{14, []int64{0, 15}},
		{-2, []int64{-15, 0}},
	} {
		got := candidateSlots(base + c.t)
		if len(got) != len(c.want) {
			t.Fatalf("t=+%d: got %v want %v", c.t, rel(got), c.want)
		}
		for i := range got {
			if got[i]-base != c.want[i] {
				t.Fatalf("t=+%d: got %v want %v", c.t, rel(got), c.want)
			}
		}
	}
}

func rel(s []int64) []int64 {
	out := make([]int64, len(s))
	for i, v := range s {
		out[i] = v - base
	}
	return out
}

func TestLocatorAndDistAz(t *testing.T) {
	lat, lon, ok := LocatorLatLon("JO32we")
	if !ok || math.Abs(lat-52.1875) > 1e-9 || math.Abs(lon-7.875) > 1e-9 {
		t.Fatalf("JO32WE = %v %v %v", lat, lon, ok)
	}
	if _, _, ok := LocatorLatLon("ZZ99"); ok {
		t.Fatal("ZZ99 accepted")
	}
	// JO32WE -> FN31 (New England): about 5.9e3 km, bearing about 293 deg.
	la2, lo2, _ := LocatorLatLon("FN31")
	km, az := DistAz(lat, lon, la2, lo2)
	if km < 5700 || km > 6100 || az < 285 || az > 300 {
		t.Fatalf("JO32WE->FN31 = %.0f km %.0f deg", km, az)
	}
}

func TestBuildAndHB9HITShape(t *testing.T) {
	tl := fixture()
	spots := []HorstSpot{
		{T: base, SNR: -10, Locator: "FN31pr", SourceType: "mqtt", Band: "40m", Sender: "DL9ET", Receiver: "W1AW"},
		{T: base + 60, SNR: -4, Locator: "FN31pr", SourceType: "mqtt", Band: "40m", Sender: "DL9ET", Receiver: "W1AW"},
		{T: base + 15, SNR: -12, Locator: "JO20", SourceType: "mqtt", Band: "40m", Sender: "ON4XX", Receiver: "DL9ET"},
		{T: base + 75, SNR: -15, Locator: "JO20", SourceType: "mqtt", Band: "40m", Sender: "ON4XX", Receiver: "DL9ET"},
		{T: base, SNR: 0, SourceType: "rbn", Band: "40m", Sender: "DL9ET", Receiver: "SKIMMER"},
		{T: base, SNR: 0, SourceType: "mqtt", Band: "20m", Sender: "DL9ET", Receiver: "K1ABC"},
	}
	f, st := Build(tl, spots, Options{Call: "dl9et", Loc: "JO32WE", Mode: "FT8"})
	if len(f.Spots) != 4 || st.Skipped != 2 {
		t.Fatalf("spots %d skipped %d, want 4/2: %+v", len(f.Spots), st.Skipped, st)
	}
	if d := Compare(f.Spots, DirTX, "Vertical", "Fan dipole", nil); d.Common != 1 || d.Mean != 6 {
		t.Errorf("TX delta %+v, want 1 common, +6", d)
	}
	if d := Compare(f.Spots, DirRX, "Vertical", "Fan dipole", nil); d.Common != 1 || d.Mean != -3 {
		t.Errorf("RX delta %+v, want 1 common, -3", d)
	}

	// The keys HB9HIT's mergeSession/rebuild reads.
	b, _ := json.Marshal(f)
	var raw map[string]any
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	if raw["app"] != "hb9hit-ft8-compare" || raw["version"].(float64) != 1 {
		t.Fatalf("header %v", raw)
	}
	sp := raw["spots"].([]any)[0].(map[string]any)
	for _, k := range []string{"antenna", "dir", "sender", "ts", "snr", "rx", "rxLoc", "dist", "azimuth", "mode", "freq", "band", "locator", "continent", "tsHuman"} {
		if _, ok := sp[k]; !ok {
			t.Errorf("spot key %q missing", k)
		}
	}
	if sp["sender"] != "W1AW" || sp["freq"] != "7.0740" || sp["dir"] != "tx" {
		t.Errorf("spot %v", sp)
	}
	rows := raw["form"].(map[string]any)["rows"].([]any)
	if len(rows) != 2 || rows[1].(map[string]any)["a"] != "Fan dipole" {
		t.Errorf("rows %v", rows)
	}

	var buf bytes.Buffer
	WriteSummary(&buf, tl, f, st)
	sum := buf.String()
	for _, want := range []string{
		"Antenna A: Vertical (port3), antenna B: Fan dipole (port6)",
		// TX: positive difference, B is stronger.
		"1 stations heard on both antennas: Fan dipole stronger by 6.0 dB on average (median 6.0 dB)",
		"NW              1 stations   +6.0 dB (median  +6.0)  Fan dipole stronger",
		// RX: negative difference, A is stronger.
		"1 stations heard on both antennas: Vertical stronger by 3.0 dB on average (median 3.0 dB)",
		"<500 km         1 stations   -3.0 dB (median  -3.0)  Vertical stronger",
		"positive = Fan dipole stronger, negative = Vertical stronger",
	} {
		if !strings.Contains(sum, want) {
			t.Errorf("summary misses %q:\n%s", want, sum)
		}
	}
	if strings.Contains(sum, " minus Vertical, ") || strings.Contains(sum, "better, ") {
		t.Errorf("summary still has the old wording:\n%s", sum)
	}
}
