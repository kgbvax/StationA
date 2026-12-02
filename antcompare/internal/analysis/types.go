// Package analysis compares two antennas from labelled FT8 reception reports: paired
// adjacent-block SNR differences per station, cluster-bootstrap confidence intervals,
// Holm-corrected verdicts per stratum, coverage counts and sun/path classes.
//
// The package is pure: it takes Runs (built by package export from a session and the
// fetched spots) and returns a Result. No I/O, no wall clock, no global randomness.
package analysis

import "time"

// Direction of an observation relative to the station under test.
const (
	DirTX = "tx" // another station heard me
	DirRX = "rx" // I heard another station
)

// Antenna sides.
const (
	SideA = "A"
	SideB = "B"
)

// Antenna is one side of the comparison.
type Antenna struct {
	Port  string `json:"port"`
	Label string `json:"label"`
}

// Block is a maximal run of FT8 slots with one stable antenna (switching slots
// excluded). Index counts from 0 in time order within a run.
type Block struct {
	Index   int       `json:"index"`
	Side    string    `json:"side"`           // SideA or SideB
	Call    string    `json:"call,omitempty"` // callsign sent in this block ("" = unknown/one-call run)
	Start   time.Time `json:"start"`          // first slot start
	End     time.Time `json:"end"`            // end of the last slot
	TXSlots int       `json:"tx_slots"`       // own TX slots in the block
	RXSlots int       `json:"rx_slots"`       // slots without own TX
}

// Obs is one labelled reception report (a PSKReporter spot or an own decode).
type Obs struct {
	Dir         string    `json:"dir"`         // DirTX or DirRX
	Counterpart string    `json:"counterpart"` // the other station (reporter for TX, heard station for RX), upper case
	Side        string    `json:"side"`        // SideA or SideB
	Call        string    `json:"call,omitempty"`
	Block       int       `json:"block"` // Block.Index
	Slot        time.Time `json:"slot"`  // FT8 slot start the report belongs to
	SNR         int       `json:"snr"`
	Locator     string    `json:"locator,omitempty"`
	HasLoc      bool      `json:"has_loc"`
	Lat         float64   `json:"lat,omitempty"`
	Lon         float64   `json:"lon,omitempty"`
	DistKm      float64   `json:"dist_km,omitempty"`
	AzDeg       float64   `json:"az_deg,omitempty"`
	Offset      float64   `json:"offset_s"` // report time stamp minus Slot, seconds (timing check)
	// Source is SourceDecode for an own decode (exact slot, no report time stamp,
	// Offset unused), "" for a PSK Reporter spot.
	Source string `json:"source,omitempty"`
}

// SourceDecode marks an Obs made from an own WSJT-X decode.
const SourceDecode = "decode"

// RX sources of a run (Run.RXSource, Result.RXSource).
const (
	RXDecodes = "decodes"     // WSJT-X decodes from the 75auto recording
	RXPSK     = "pskreporter" // PSK Reporter reports of the own call
	RXMixed   = "mixed"       // pooled runs with both sources
)

// Run is the input of one test run.
type Run struct {
	ID       string  `json:"id"`
	Band     string  `json:"band"`
	Loc      string  `json:"loc"` // own locator
	Lat, Lon float64 `json:"-"`   // own position (centre of Loc)
	A        Antenna `json:"a"`
	B        Antenna `json:"b"`
	CallA    string  `json:"call_a,omitempty"` // the call on side A
	CallB    string  `json:"call_b,omitempty"` // the call on side B ("" = one-call run)
	// Control is "calls" for a control run: both calls on antenna A, so B minus A is
	// the effect of the callsign itself.
	Control string    `json:"control,omitempty"`
	Start   time.Time `json:"start"`
	End     time.Time `json:"end"`
	Blocks  []Block   `json:"blocks"`
	Obs     []Obs     `json:"-"`
	// Dropped counts reports that could not be labelled, per direction and reason.
	Dropped map[string]map[string]int `json:"dropped,omitempty"`
	// Quality notes recorded during the run (deferred call changes, halts, parity, ...).
	Notes []string `json:"notes,omitempty"`
	// RXSource is where the RX observations come from: RXDecodes or RXPSK
	// ("" = unknown, older callers). RXDecodes counts the decode observations.
	RXSource  string `json:"rx_source,omitempty"`
	RXDecodes int    `json:"rx_decodes,omitempty"`
}

// Options controls Analyze. Zero values pick the documented defaults.
type Options struct {
	Bootstrap    int // resamples for the overall estimate (default 2000)
	BootstrapStr int // resamples per stratum (default 1000)
	MaxGapTX     int // max |k-k'| blocks for TX pairs (default 3)
	// MaxGapTXTime is the maximum time between the block mid-times of a TX pair
	// (default 6 minutes, = 3 blocks of 8 slots). Both limits apply.
	MaxGapTXTime  time.Duration
	MaxGapRX      int     // max |k-k'| blocks for RX pairs (default 1)
	MinStations   int     // overall minimum (default 15)
	MinStratumSta int     // per-stratum minimum stations (default 8)
	MinStratumPrs int     // per-stratum minimum pairs (default 12)
	Practical     float64 // dB: minimum |theta| for a "better" verdict (default 0.5)
	Equivalence   float64 // dB: CI inside +-this = "equal" (default 1.0)
	StrongSNR     int     // sensitivity row: both SNRs >= this (default -20)
	SeedKey       string  // seeds the PCG streams (default: joined run IDs)
	// DipoleWireAz is the azimuth of the B antenna's wire, for the polar plot
	// (NaN or 0 with HasWire false = not drawn).
	DipoleWireAz float64
	HasWire      bool
}

// Verdicts.
const (
	VerdictBBetter = "B better"
	VerdictABetter = "A better"
	VerdictEqual   = "equal within ±1 dB"
	VerdictUnclear = "no clear difference"
	VerdictTooFew  = "too few data"
)

// Estimate is B minus A in dB for one set of pairs.
type Estimate struct {
	Stations int     `json:"stations"`
	Pairs    int     `json:"pairs"`
	Theta    float64 `json:"theta"` // station-mean of per-station mean delta
	PairMean float64 `json:"pair_mean"`
	Median   float64 `json:"median"` // median of per-station mean delta
	CILo     float64 `json:"ci_lo"`
	CIHi     float64 `json:"ci_hi"`
	P        float64 `json:"p"`
	PHolm    float64 `json:"p_holm"`
	Better   int     `json:"better"` // stations with B better by > 0.5 dB
	Worse    int     `json:"worse"`
	Verdict  string  `json:"verdict"`
	Nominal  bool    `json:"nominal,omitempty"` // significant before Holm only
}

// Stratum is an Estimate for one subset (sector, distance band, path class, hour).
type Stratum struct {
	Key   string   `json:"key"`
	Label string   `json:"label"`
	Est   Estimate `json:"est"`
}

// Pair is one paired comparison, kept for plots.
type Pair struct {
	Run       string    `json:"run"`
	Dir       string    `json:"dir"`
	Station   string    `json:"station"`
	Delta     float64   `json:"delta"` // y_B - y_A
	YA, YB    float64   `json:"-"`
	Gap       int       `json:"gap"`
	AFirst    bool      `json:"a_first"`
	X         int       `json:"x"` // +1 B carried the secondary call, -1 A did, 0 one call / RX
	Mid       time.Time `json:"mid"`
	HasLoc    bool      `json:"has_loc"`
	DistKm    float64   `json:"dist_km"`
	AzDeg     float64   `json:"az_deg"`
	PathClass string    `json:"path_class"`
}

// Coverage counts distinct stations per antenna.
type Coverage struct {
	Windows   []CoverageWindow `json:"windows"`
	RateA     float64          `json:"rate_a"` // distinct counterparts per own slot (TX: per TX slot, RX: per RX slot), pooled over windows
	RateB     float64          `json:"rate_b"`
	RatioCILo float64          `json:"ratio_ci_lo"`
	RatioCIHi float64          `json:"ratio_ci_hi"`
	Ratio     float64          `json:"ratio"`  // RateB / RateA
	OnlyA     int              `json:"only_a"` // counterparts heard on one antenna only within a window
	OnlyB     int              `json:"only_b"`
	SignP     float64          `json:"sign_p"`
	BestDist  []SectorDist     `json:"best_dist"`
}

// CoverageWindow is one 30-minute window.
type CoverageWindow struct {
	Start     time.Time `json:"start"`
	DistinctA int       `json:"distinct_a"`
	DistinctB int       `json:"distinct_b"`
	SlotsA    int       `json:"slots_a"`
	SlotsB    int       `json:"slots_b"`
}

// SectorDist is the best distance per 45-degree sector and antenna.
type SectorDist struct {
	Sector string  `json:"sector"`
	MaxA   float64 `json:"max_a"`
	MaxB   float64 `json:"max_b"`
	P90A   float64 `json:"p90_a"`
	P90B   float64 `json:"p90_b"`
	CountA int     `json:"count_a"`
	CountB int     `json:"count_b"`
}

// BlockPoint summarises one block for the time series.
type BlockPoint struct {
	Run      string    `json:"run"`
	Index    int       `json:"index"`
	Side     string    `json:"side"`
	Mid      time.Time `json:"mid"`
	Reports  int       `json:"reports"`
	Stations int       `json:"stations"`
	MeanSNR  float64   `json:"mean_snr"`
	// MeanDelta is the mean delta of the pairs whose later block is this one (NaN-free: 0 with HasDelta false).
	MeanDelta float64 `json:"mean_delta"`
	HasDelta  bool    `json:"has_delta"`
	SunElev   float64 `json:"sun_elev"` // sun elevation at the own station at Mid
}

// DirResult is the whole comparison for one direction.
type DirResult struct {
	Dir       string         `json:"dir"`
	Reports   map[string]int `json:"reports"` // per side
	Overall   Estimate       `json:"overall"`
	Alpha     *Estimate      `json:"alpha,omitempty"`    // antenna effect (needs both call mappings)
	Gamma     *Estimate      `json:"gamma,omitempty"`    // call effect
	Balanced  *Estimate      `json:"balanced,omitempty"` // order-balanced, gap-1 pairs (drift check)
	DriftFlag bool           `json:"drift_flag,omitempty"`
	Strong    *Estimate      `json:"strong,omitempty"`     // both SNRs >= StrongSNR
	CallMixed bool           `json:"call_mixed,omitempty"` // Overall includes the call effect (one mapping only)
	Control   bool           `json:"control,omitempty"`    // every run is a control run: Overall is the call effect
	Sectors   []Stratum      `json:"sectors"`
	Distance  []Stratum      `json:"distance"`
	PathClass []Stratum      `json:"path_class"`
	Hours     []Stratum      `json:"hours"`
	Coverage  Coverage       `json:"coverage"`
	Pairs     []Pair         `json:"pairs"`
	GapHist   map[int]int    `json:"gap_hist"`
	// Stations lists every located counterpart with its mean SNR per side over
	// all its reports (paired or not), for the per-antenna maps.
	Stations []StationPoint `json:"stations"`
}

// StationPoint is one located counterpart with its reports per side.
type StationPoint struct {
	Station string  `json:"station"`
	DistKm  float64 `json:"dist_km"`
	AzDeg   float64 `json:"az_deg"`
	NA      int     `json:"n_a"` // reports on side A
	NB      int     `json:"n_b"`
	SNRA    float64 `json:"snr_a"` // mean SNR on side A (0 when NA == 0)
	SNRB    float64 `json:"snr_b"`
}

// RunSummary is a per-run row for the pooled forest plot.
type RunSummary struct {
	ID      string    `json:"id"`
	Start   time.Time `json:"start"`
	TX      Estimate  `json:"tx"`
	RX      Estimate  `json:"rx"`
	Mapping int       `json:"mapping"` // +1 B carried the secondary call, -1 A did, 0 mixed/one call
}

// Result is the output of Analyze.
type Result struct {
	Runs   []RunSummary `json:"runs"`
	Band   string       `json:"band"`
	A      Antenna      `json:"a"`
	B      Antenna      `json:"b"`
	Start  time.Time    `json:"start"`
	End    time.Time    `json:"end"`
	TX     DirResult    `json:"tx"`
	RX     DirResult    `json:"rx"`
	Blocks []BlockPoint `json:"blocks"`
	// OffsetHist counts report time stamps by whole seconds after the slot start
	// (-2 .. 20), per direction: the evidence that the timing labels hold.
	OffsetHist map[string]map[int]int    `json:"offset_hist"`
	Dropped    map[string]map[string]int `json:"dropped"`
	Notes      []string                  `json:"notes,omitempty"`
	// RXSource is the RX source of all runs (RXMixed when they differ, "" when
	// unknown); RXDecodes is the number of decode observations.
	RXSource  string  `json:"rx_source,omitempty"`
	RXDecodes int     `json:"rx_decodes,omitempty"`
	Options   Options `json:"options"`
}
