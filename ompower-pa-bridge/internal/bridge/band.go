package bridge

// hfBands is the HF part of the canonical band table
// (../../../docs/conventions/band-mode-reference.md), in kHz, edges inclusive.
var hfBands = []struct {
	name      string
	low, high float64
}{
	{"160m", 1800, 2000},
	{"80m", 3500, 4000},
	{"60m", 5351.5, 5366.5},
	{"40m", 7000, 7300},
	{"30m", 10100, 10150},
	{"20m", 14000, 14350},
	{"17m", 18068, 18168},
	{"15m", 21000, 21450},
	{"12m", 24890, 24990},
	{"10m", 28000, 29700},
	{"6m", 50000, 54000},
}

// BandForKHz returns the canonical band label for a frequency in kHz: a band
// name, "gen" inside 1.8-30 MHz outside the allocations, "" for no frequency
// (0), and "unknown" otherwise.
func BandForKHz(khz int) string {
	if khz <= 0 {
		return ""
	}
	f := float64(khz)
	for _, b := range hfBands {
		if f >= b.low && f <= b.high {
			return b.name
		}
	}
	if f >= 1800 && f <= 30000 {
		return "gen"
	}
	return "unknown"
}
