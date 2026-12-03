package report

import (
	"fmt"
	"html"
	"html/template"
	"math"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"antcompare/internal/analysis"
	"antcompare/internal/export"
)

// Report languages (Meta.Lang). An empty Lang is English.
const (
	LangEN = "en"
	LangDE = "de"
)

// Langs are the languages of every report, the default first.
var Langs = []string{LangEN, LangDE}

// LangPath is the file of the report in language lang next to the English report
// path p: p itself for English, "report.de.html" for "report.html" in German.
func LangPath(p, lang string) string {
	if lang == "" || lang == LangEN {
		return p
	}
	ext := filepath.Ext(p)
	return strings.TrimSuffix(p, ext) + "." + lang + ext
}

// RunTitle is the title of the report of one run.
func RunTitle(lang, id string) string { return fmt.Sprintf(newLoc(lang).m.runTitle, id) }

// PooledTitle is the title of a pooled report of n runs.
func PooledTitle(lang string, n int) string {
	l := newLoc(lang)
	if n == 1 {
		return l.m.pooledTitle1
	}
	return fmt.Sprintf(l.m.pooledTitleN, n)
}

// msgs holds every visible text of the report in one language. Fields that start
// with an upper-case letter are used by the template; format strings take their
// arguments in the order the comment names. In rich texts (see rich) the tokens
// [A], [B], [night] and [tw] become colour swatches.
type msgs struct {
	Lang, OtherLang, OtherLink string

	// header
	Generated, Callsigns, Locator, Band, RunSpan, Antenna, Sides, Antennas, Pooled string
	PooledYes, PooledNo                                                            string
	ControlAnt                                                                     string // antenna

	// headings
	Verdict, Maps, DirDist, ByHour, Strata, Coverage, PairGaps, Timing, Blocks, Quality, Notes, NoNotes, Methods string
	Footer                                                                                                       string // generated

	title, runTitle, pooledTitle1, pooledTitleN string
	noData, noDataPrefix, span                  string

	// names
	port, callName, callA, callB string

	// verdict texts
	stronger, noDiff, ciTo, ciPos, ciWord, better, equal, unclear, tooFew, nominal, against string

	// verdict box
	reports, countsOnly, counts, alpha, gamma, strongOnly, controlWarn, callMixed, drift string
	rxDecodes, rxPSK, rxMixed, decodesNotUsed                                            string

	// directions
	dirTX, dirRX string

	// tables
	estCaption, stations, pairs, ci95, pHolm, betterCounts, verdictCol, stratum        string
	rowOverall, rowAlpha, rowGamma, rowBalanced, rowStrong                             string
	sectors, distBands, pathClass, utcHours                                            string
	perTX, perRX, covCaption, measure, value, rate, ratio, onlyOn, signTest, windows30 string
	winCaption, winStart, distinct, slots, noWindows, moreWindows                      string
	bestCaption, sector, maxOf, p90Of, nOf                                             string
	runsCaption, run, start, txStations, rxStations, callMapping, noRuns               string
	mapControl, mapB, mapA, mapMixed                                                   string
	droppedCaption, direction, reason, reportsCol, nothingDropped                      string
	pathLabels, compassLabels                                                          map[string]string
	dropReasons                                                                        map[string]string
	callChanges, halts, txPeriods                                                      string // quality notes of the export package
	antLabels                                                                          map[string]string
	timeLayout, seriesDay                                                              string
	lonW, lonE, latS, latN                                                             string
	cardinals                                                                          [4]string

	// charts
	mapTip, polarTip, mapSNR, ownStation, mapLabelA, mapLabelB, mapLabelD, noLocated string
	noSector, wireAxis, broadside, outward, inward, sectorTip                        string
	polarLabel, scatterLabel, hoursLabel                                             string
	distAxis, diffAxis, scatterTip, bandTip, hintUp, hintDown, noStratum             string
	nothingCounted, gapAxis, gapLabel, noPairs, offsetAxis, offsetLabel              string
	offsetDecodes                                                                    string
	noBlocks, sunTip, meanSNRAxis, timeAxis, blockTip, blockDeltaTip                 string
	seriesLabel                                                                      string

	// captions and prose (rich)
	intro, introControl, introDiff                                     string
	capMapA, capMapB, capMapD, capPolar, capWire, capScatter, capHours string
	capGap, capOffsets, capSeries                                      string
	methods                                                            []methodText
}

// methodText is one paragraph of the methods section: a heading and a rich
// format string. The arguments are named by key in methodArgs.
type methodText struct {
	Head, Body string
}

var msgEN = msgs{
	Lang: "en", OtherLang: "de", OtherLink: "Deutsche Fassung",

	Generated: "created", Callsigns: "callsigns", Locator: "locator", Band: "band", RunSpan: "test time",
	Antenna: "antenna", Sides: "sides", Antennas: "antennas", Pooled: "pooled",
	PooledYes: "yes, more than one run", PooledNo: "no, one run",
	ControlAnt: "%s for the two callsigns (control run)",

	Verdict: "Verdict", Maps: "Maps", DirDist: "Direction and distance", ByHour: "By UTC hour", Strata: "Groups",
	Coverage: "Coverage", PairGaps: "Pair gaps", Timing: "Timing check", Blocks: "Blocks over time",
	Quality: "Data quality", Notes: "Notes", NoNotes: "no notes", Methods: "Methods",
	Footer: "antcompare report, created %s. Land outline: Natural Earth, public domain.",

	title: "Antenna comparison", runTitle: "Antenna comparison %s",
	pooledTitle1: "Antenna comparison, 1 run pooled", pooledTitleN: "Antenna comparison, %d runs pooled",
	noData: "no data", noDataPrefix: "no data: ", span: "%s to %s",

	port: "port", callName: "callsign %s", callA: "callsign A", callB: "callsign B",

	stronger: "%s stronger by %s dB", noDiff: "no difference", ciTo: " to ", ciPos: " dB, positive = %s stronger",
	ciWord: "95 % CI", better: "%s better", equal: "equal within ±1 dB", unclear: "no clear difference",
	tooFew: "not enough data", nominal: " (nominal)", against: "%s compared with %s",

	reports:    "reports: %s %d, %s %d",
	countsOnly: "%d stations, %d pairs",
	counts:     "%d stations, %d pairs. Median of the station means: %s. %s is stronger at %d stations, %s at %d stations (by more than %s dB).",
	alpha:      "Antenna effect (alpha, without the callsign effect): ",
	gamma:      "Callsign effect (gamma, callsign B minus callsign A): ",
	strongOnly: "Strong signals only (SNR at or above %d dB on the two antennas): %s, %d stations",
	controlWarn: "Control run: the two callsigns used antenna A (%s). Thus this compares %s with %s on the same antenna. " +
		"The difference shows the effect of the callsign, not of an antenna.",
	callMixed: "%s always used %s and %s always used %s. Thus the overall result also includes the effect of the callsign. " +
		"A control run (-control calls) measures this effect.",
	drift: "Drift: the order-balanced estimate is more than half the width of the 95 % CI away from the overall result. Thus the conditions probably changed between adjacent blocks. " +
		"Use this result with care.",
	rxDecodes:      "RX: WSJT-X decodes from the 75auto recording (%d decodes in RX slots)",
	rxPSK:          "RX: PSKReporter spots (each station about once in 20 minutes, thus few or no pairs)",
	rxMixed:        "RX: mixed sources. WSJT-X decodes in some runs (%d decodes in RX slots), PSKReporter spots in the other runs",
	decodesNotUsed: "75auto decodes not used: ",

	dirTX: "TX: stations that heard me", dirRX: "RX: stations that I heard",

	estCaption: "Estimates (%s − %s, positive = %s stronger)", stations: "stations", pairs: "pairs",
	ci95: "95 % CI", pHolm: "p Holm", betterCounts: "stations: %s better / %s better", verdictCol: "verdict", stratum: "group",
	rowOverall: "overall", rowAlpha: "antenna effect (alpha)", rowGamma: "callsign effect (gamma, callsign B − callsign A)",
	rowBalanced: "order-balanced, gap 1 (drift check)", rowStrong: "strong signals (both at or above %d dB)",
	sectors: "Sectors (azimuth from my station)", distBands: "Distance bands", pathClass: "Path class (sun at the two ends of the path)",
	utcHours: "UTC hours",
	perTX:    "per TX slot", perRX: "per RX slot", covCaption: "Coverage (different stations %s)", measure: "measure", value: "value",
	rate: "rate %s", ratio: "ratio %s / %s (above 1 = more stations for %s)", onlyOn: "stations only on %s (in the same window)",
	signTest: "sign test p", windows30: "30-minute windows",
	winCaption: "Coverage windows", winStart: "window start", distinct: "stations %s", slots: "slots %s", noWindows: "no windows",
	moreWindows: "… %d more windows",
	bestCaption: "Best distance per sector (km)", sector: "sector", maxOf: "max %s", p90Of: "90th percentile %s", nOf: "n %s",
	runsCaption: "Pooled runs (positive = %s stronger)", run: "run", start: "start", txStations: "TX stations", rxStations: "RX stations",
	callMapping: "callsign mapping", noRuns: "no runs",
	mapControl: "control run, the two callsigns on %s", mapB: "second callsign on %s", mapA: "second callsign on %s (swapped)", mapMixed: "one callsign or mixed",
	droppedCaption: "Dropped reports", direction: "direction", reason: "reason", reportsCol: "reports", nothingDropped: "the tool dropped no reports",
	dropReasons: map[string]string{
		export.DropCallNotActive: "callsign not active in the slot",
		export.DropCallPort:      "callsign and port do not agree",
		export.DropNoCallTX:      "no transmission of the callsign before the report",
		export.DropAfterEnd:      "report came more than 20 s after the end of the test",
		export.DropLowConf:       "decode with low confidence",
	},
	callChanges: "call changes: %s confirmed, %s deferred, %s failed", halts: "75auto halts: ", txPeriods: "transmitted periods: %s, in odd periods: %s",
	pathLabels: map[string]string{analysis.PathGreyline: "gray line"},
	timeLayout: "2006-01-02 15:04 UTC",
	seriesDay:  "01-02 15:04",
	lonW:       "°W", lonE: "°E", latS: "°S", latN: "°N",
	cardinals: [4]string{"N", "E", "S", "W"},

	mapTip: "%s, %s km, az %s°", polarTip: "%s, az %s°, %s", mapSNR: ", SNR %s dB", ownStation: "my station",
	mapLabelA: "Map of the stations, colored by SNR on antenna A (%s), %s",
	mapLabelB: "Map of the stations, colored by SNR on antenna B (%s), %s",
	mapLabelD: "Map of the stations, colored by the stronger antenna, %s or %s, %s",
	noLocated: "no stations with a known location",
	noSector:  "no sector has data", wireAxis: "wire axis %s°/%s°", broadside: "broadside",
	outward: "outward: %s better", inward: "inward: %s better", sectorTip: "%s: %s, %d stations, %d pairs, %s",
	polarLabel: "Polar plot of %s by sector, %s", scatterLabel: "%s by distance, %s", hoursLabel: "%s by UTC hour, %s",
	distAxis: "distance (km, log scale)", diffAxis: "difference (dB)", scatterTip: "%s, %s km, %s", bandTip: "%s: %s, %d stations",
	hintUp: "▲ %s better", hintDown: "▼ %s better", noStratum: "no group has data",
	nothingCounted: "nothing counted", gapAxis: "blocks between the %s and the %s observation", gapLabel: "Pair gap histogram, %s",
	noPairs: "no pairs", offsetAxis: "report time, full seconds after the slot start", offsetLabel: "Timing offset histogram, %s",
	offsetDecodes: "RX uses my WSJT-X decodes. Each decode has its exact period. Thus the timing check does not apply to RX.",
	noBlocks:      "no blocks", sunTip: "block %d: sun %s°", meanSNRAxis: "mean SNR (dB)", timeAxis: "time (UTC)",
	blockTip: "block %d, %s: mean SNR %s dB, %d reports, %d stations", blockDeltaTip: "block %d: mean of the pairs: %s",
	seriesLabel: "Mean SNR per block on %s and %s, and the mean difference %s − %s over time",

	intro:        "Antenna A is [A]%[1]s. Antenna B is [B]%[2]s.",
	introControl: "This is a control run. The two callsigns used antenna A (%[3]s). Side A is [A]%[1]s. Side B is [B]%[2]s. Thus each difference shows the effect of the callsign only.",
	introDiff: " Each difference is B minus A in decibels (dB), that is %[2]s minus %[1]s. A positive number means that %[2]s is stronger. " +
		"A negative number means that %[1]s is stronger. All charts use these two colors for the two antennas. " +
		"TX (transmit) shows how well other stations receive my signal. RX (receive) shows how well I receive other stations. " +
		"RX is the signal-to-noise ratio (SNR) at my receiver. It is not antenna gain. " +
		"The 95 %% confidence interval (CI) shows the uncertainty of each result. " +
		"A pair is two observations of the same station, one on each antenna, close together in time. " +
		"The Methods section at the end defines the other terms.",
	capMapA: "[A]Antenna A, %[1]s: all %[3]d stations with a known location, with or without a pair. " +
		"The opacity of each dot shows the mean SNR of the station (−26 dB pale to +4 dB solid). The diamond is my station.",
	capMapB: "[B]Antenna B, %[2]s: all %[3]d stations with a known location, same scale as %[1]s.",
	capMapD: "[B]%[2]s stronger, [A]%[1]s stronger: the %[3]d stations with pairs. The opacity increases with the difference, up to 10 dB. " +
		"The positions come from the stored distance and azimuth. The map is a flat grid of latitude and longitude.",
	capPolar: "The chart shows %[2]s compared with %[1]s in sectors of 45 degrees. The bars start at the zero ring. A bar outward ([B]) means that %[2]s is better. " +
		"A bar inward ([A]) means that %[1]s is better. The thin lines (whiskers) show the 95 %% CI. Small dots are single stations. " +
		"Each dot has the color of the antenna that is stronger for that station.",
	capWire: " The dashed line is the dipole wire axis (%[3]s° and the opposite end). The dotted line is broadside (90° to the wire).",
	capScatter: "The chart shows %[2]s minus %[1]s for each station, by distance. A dot above the zero line ([B]) means that %[2]s is stronger. " +
		"A dot below the zero line ([A]) means that %[1]s is stronger. Large dots with bars are the means of the distance bands, with their 95 %% CI.",
	capHours: "The chart shows %[2]s minus %[1]s as the mean per hour, with the 95 %% CI. A bar up ([B]) means that %[2]s is stronger. " +
		"A bar down ([A]) means that %[1]s is stronger. Pale bars do not have enough data for a verdict.",
	capGap: "The number of blocks between the %[1]s observation and the %[2]s observation of a pair. " +
		"With a small gap, the conditions on the two antennas were probably similar.",
	capOffsets: "The seconds between the slot start and the report time. Two narrow peaks are normal. " +
		"Some PSKReporter feeds use the slot start (0 s). Other feeds use the decode time (about 12 to 16 s). " +
		"Narrow peaks at these positions are a sign that the slot and antenna labels are correct. A wide or shifted peak is a sign that the labels are not reliable.",
	capSeries: "Upper panel: mean SNR per block. [A]Circles are antenna A (%[1]s). [B]Squares are antenna B (%[2]s). " +
		"Lower panel: mean of %[2]s minus %[1]s for the pairs that end in the block. A point above zero ([B]) means that %[2]s is stronger. " +
		"A point below zero ([A]) means that %[1]s is stronger. Shading: [night]sun below −12° at my station (night), " +
		"[tw]sun between −12° and +6° (twilight), no shading: day.",
	methods: []methodText{
		{"Observations", "A slot is one 15-second FT8 period. A block is a series of slots on the same antenna. " +
			"The test switches between antenna A and antenna B after each block. " +
			"A PSKReporter spot is a report from another station (a reporter) that received my signal. " +
			"For TX, the reports are PSKReporter spots. For RX, the reports are my own decodes. " +
			"Each report belongs to the block that was active in its slot. " +
			"RX uses the WSJT-X decodes that 75auto records. Each decode has its exact period. " +
			"Older runs do not have these decodes. For these runs, RX uses the PSKReporter spots of my callsign. " +
			"In a test with two callsigns, the callsign of a TX report identifies the antenna (callsign A on antenna A, callsign B on antenna B). " +
			"The report time only puts the report in a block. The mean SNR of one station in one block is one observation. " +
			"The test does not use the slots near an antenna switch."},
		{"Pairs", "A pair is two observations of the same station, one on each antenna, close together in time. " +
			"For TX, the two blocks are at most {gapTX} blocks and {gapMin} minutes apart (between the block centers). " +
			"For RX, they are at most {gapRX} block apart. The pairing starts with the nearest blocks and uses each block one time only. " +
			"A pair gives one paired difference: B minus A ({B} minus {A}). A pair always comes from one run."},
		{"Estimate", "First, the tool calculates the mean difference of each station. The main result is the mean of these station means. " +
			"Thus a station with many reports has the same weight as a station with few reports. " +
			"The Verdict section also shows the median of the station means and the number of stations that are better or worse by more than {practical} dB. " +
			"Callsign A always uses antenna A and callsign B always uses antenna B. Thus the difference also includes the effect of the callsign. " +
			"A control run (-control calls) keeps antenna A for the two callsigns and measures this effect. " +
			"The order-balanced estimate uses pairs from adjacent blocks, with the same weight for the A-first and the B-first order. " +
			"A difference between this estimate and the overall result is a sign of drift, that is a change of the conditions over time. " +
			"The strong-signal row uses only pairs with an SNR at or above {strong} dB on the two antennas. These signals are far above the lowest SNR that a decoder can decode."},
		{"Confidence intervals", "The 95 % CI shows the uncertainty of an estimate. A bootstrap repeats the calculation on random resamples of the stations. " +
			"The tool calculates the CI with a bootstrap that resamples whole stations (cluster bootstrap). " +
			"The tool uses {boot} resamples for the overall result and {bootStr} for each group. " +
			"The CI is the range of the middle 95 % of these results (percentile interval). " +
			"The start value of the random numbers (seed) comes from the run identifiers. Thus the same data always gives the same results."},
		{"Verdicts", "A verdict needs at least {minSta} stations overall. A group (stratum) is a subset of the pairs, for example one sector. " +
			"A group needs at least {minStrSta} stations and {minStrPrs} pairs. With fewer stations or pairs, the verdict is “not enough data”. " +
			"A group, the strong-signal row and the drift check use subsets of the overall pairs. " +
			"Thus, if the overall result does not have enough stations, they get no verdict. " +
			"The p-value is the probability of a difference this large or larger when the antennas are equal. " +
			"The Holm correction adjusts the p-values when the tool does many tests at the same time. " +
			"The tool applies it in each family of groups (sectors, distance bands, path classes, hours). " +
			"“{B} better” or “{A} better” needs a p-value below 0.05 after the Holm correction (a significant result). The difference must also be at least {practical} dB. " +
			"“equal within ±{equiv} dB” needs the full CI in the range ±{equiv} dB. All other results are “no clear difference”. " +
			"“nominal” shows a result with a p-value below 0.05 only before the Holm correction."},
		{"Why two callsigns", "PSKReporter shows a spot of the same callsign from the same reporter only about once in 20 minutes. " +
			"With one callsign, a reporter that receives the two antennas gives two spots far apart in time. " +
			"With one callsign on each antenna, each reporter can give a spot for each antenna in the same period. " +
			"The disadvantage is that the callsign is a possible second cause. A control run measures it."},
		{"Coverage", "TX coverage counts the different reporters for each antenna in 30-minute windows. " +
			"The tool divides this count by the TX slots of that antenna in the window. " +
			"A sign test compares the number of stations that occur on antenna A only with the number that occur on antenna B only (in the same window). " +
			"For RX, the tool compares the stations decoded per RX slot between adjacent blocks. " +
			"The best distance per sector is the maximum and the 90th percentile of the station distances."},
		{"Path class", "The tool calculates the sun elevation at the two ends of each path. Day is +6° or higher. Night is −12° or lower. " +
			"All values between these limits are twilight. Two night ends make a night path. Two day ends make a day path. " +
			"At least one twilight end makes a gray line path. All other paths are mixed."},
		{"RX is SNR", "The RX numbers are differences in the SNR that my receiver reports. " +
			"They include the noise, the receiver and the band conditions, and also the antenna."},
	},
}

var msgDE = msgs{
	Lang: "de", OtherLang: "en", OtherLink: "English version",

	Generated: "Erstellt", Callsigns: "Rufzeichen", Locator: "Locator", Band: "Band", RunSpan: "Testzeitraum",
	Antenna: "Antenne", Sides: "Seiten", Antennas: "Antennen", Pooled: "Zusammengefasst",
	PooledYes: "ja, mehrere Läufe", PooledNo: "nein, ein Lauf",
	ControlAnt: "%s für beide Rufzeichen (Kontrolllauf)",

	Verdict: "Bewertung", Maps: "Karten", DirDist: "Richtung und Entfernung", ByHour: "Nach UTC-Stunde", Strata: "Gruppen",
	Coverage: "Abdeckung", PairGaps: "Paarabstände", Timing: "Zeitprüfung", Blocks: "Blöcke im Zeitverlauf",
	Quality: "Datenqualität", Notes: "Hinweise", NoNotes: "keine Hinweise", Methods: "Methoden",
	Footer: "antcompare-Bericht, erstellt am %s. Landumrisse: Natural Earth, gemeinfrei.",

	title: "Antennenvergleich", runTitle: "Antennenvergleich %s",
	pooledTitle1: "Antennenvergleich, 1 Lauf zusammengefasst", pooledTitleN: "Antennenvergleich, %d Läufe zusammengefasst",
	noData: "keine Daten", noDataPrefix: "keine Daten: ", span: "%s bis %s",

	port: "Port", callName: "Rufzeichen %s", callA: "Rufzeichen A", callB: "Rufzeichen B",

	stronger: "%s um %s dB stärker", noDiff: "kein Unterschied", ciTo: " bis ", ciPos: " dB, positiv = %s stärker",
	ciWord: "95-%-Vertrauensbereich", better: "%s besser", equal: "gleich innerhalb ±1 dB", unclear: "kein klarer Unterschied",
	tooFew: "zu wenige Daten", nominal: " (nominell)", against: "%s gegen %s",

	reports:    "Berichte: %s %d, %s %d",
	countsOnly: "%d Stationen, %d Paare",
	counts:     "%d Stationen, %d Paare. Median der Stationsmittel: %s. %s ist bei %d Stationen stärker, %s bei %d Stationen (um mehr als %s dB).",
	alpha:      "Antenneneffekt (alpha, ohne Rufzeicheneffekt): ",
	gamma:      "Rufzeicheneffekt (gamma, Rufzeichen B minus Rufzeichen A): ",
	strongOnly: "Nur starke Signale (SNR auf beiden Antennen mindestens %d dB): %s, %d Stationen",
	controlWarn: "Kontrolllauf: Beide Rufzeichen liefen auf Antenne A (%s). Der Vergleich %s gegen %s läuft also auf derselben Antenne. " +
		"Die Differenz zeigt die Wirkung des Rufzeichens, nicht die einer Antenne.",
	callMixed: "%s lief immer auf %s, %s immer auf %s. Das Gesamtergebnis enthält also auch die Wirkung des Rufzeichens. " +
		"Ein Kontrolllauf (-control calls) misst diese Wirkung.",
	drift: "Drift: Die reihenfolgeausgeglichene Schätzung weicht um mehr als die halbe Breite des 95-%-Vertrauensbereichs vom Gesamtergebnis ab. Die Bedingungen änderten sich also wahrscheinlich zwischen benachbarten Blöcken. " +
		"Dieses Ergebnis nur mit Vorsicht verwenden.",
	rxDecodes:      "RX: WSJT-X-Dekodierungen aus der 75auto-Aufzeichnung (%d Dekodierungen in RX-Slots)",
	rxPSK:          "RX: PSKReporter-Spots (jede Station etwa einmal in 20 Minuten, daher wenige oder keine Paare)",
	rxMixed:        "RX: gemischte Quellen. WSJT-X-Dekodierungen in einigen Läufen (%d Dekodierungen in RX-Slots), PSKReporter-Spots in den anderen Läufen",
	decodesNotUsed: "75auto-Dekodierungen nicht genutzt: ",

	dirTX: "Senden (TX): Stationen, die mich hörten", dirRX: "Empfang (RX): Stationen, die ich hörte",

	estCaption: "Schätzungen (%s − %s, positiv = %s stärker)", stations: "Stationen", pairs: "Paare",
	ci95: "95-%-Vertrauensbereich", pHolm: "p Holm", betterCounts: "Stationen: %s besser / %s besser", verdictCol: "Bewertung", stratum: "Gruppe",
	rowOverall: "gesamt", rowAlpha: "Antenneneffekt (alpha)", rowGamma: "Rufzeicheneffekt (gamma, Rufzeichen B − Rufzeichen A)",
	rowBalanced: "reihenfolgeausgeglichen, Abstand 1 (Driftprüfung)", rowStrong: "starke Signale (beide mindestens %d dB)",
	sectors: "Sektoren (Azimut von meiner Station)", distBands: "Entfernungsbereiche", pathClass: "Pfadklasse (Sonne an beiden Enden des Pfads)",
	utcHours: "UTC-Stunden",
	perTX:    "je TX-Slot", perRX: "je RX-Slot", covCaption: "Abdeckung (verschiedene Stationen %s)", measure: "Kennzahl", value: "Wert",
	rate: "Rate %s", ratio: "Verhältnis %s / %s (über 1 = mehr Stationen für %s)", onlyOn: "Stationen nur auf %s (im selben Fenster)",
	signTest: "Vorzeichentest p", windows30: "30-Minuten-Fenster",
	winCaption: "Abdeckungsfenster", winStart: "Fensterbeginn", distinct: "Stationen %s", slots: "Slots %s", noWindows: "keine Fenster",
	moreWindows: "… %d weitere Fenster",
	bestCaption: "Größte Entfernung je Sektor (km)", sector: "Sektor", maxOf: "max. %s", p90Of: "90. Perzentil %s", nOf: "n %s",
	runsCaption: "Zusammengefasste Läufe (positiv = %s stärker)", run: "Lauf", start: "Beginn", txStations: "TX-Stationen", rxStations: "RX-Stationen",
	callMapping: "Rufzeichenzuordnung", noRuns: "keine Läufe",
	mapControl: "Kontrolllauf, beide Rufzeichen auf %s", mapB: "zweites Rufzeichen auf %s", mapA: "zweites Rufzeichen auf %s (vertauscht)", mapMixed: "ein Rufzeichen oder gemischt",
	droppedCaption: "Verworfene Berichte", direction: "Richtung", reason: "Grund", reportsCol: "Berichte", nothingDropped: "keine Berichte verworfen",
	callChanges: "Rufzeichenwechsel: %s bestätigt, %s verschoben, %s fehlgeschlagen", halts: "Halte von 75auto: ", txPeriods: "Sendeperioden: %s, davon in ungeraden Perioden: %s",
	pathLabels:    map[string]string{analysis.PathDay: "Tag", analysis.PathNight: "Nacht", analysis.PathGreyline: "Graulinie", analysis.PathMixed: "gemischt"},
	compassLabels: map[string]string{"N": "N", "NE": "NO", "E": "O", "SE": "SO", "S": "S", "SW": "SW", "W": "W", "NW": "NW"},
	dropReasons: map[string]string{
		export.DropNoSlot:        "kein passender eigener Slot",
		export.DropAmbiguous:     "Slots auf verschiedenen Antennen",
		export.DropSwitching:     "Antennenwechsel im Slot",
		export.DropOther:         "Port ist weder A noch B",
		export.DropCallNotActive: "Rufzeichen im Slot nicht aktiv",
		export.DropCallPort:      "Rufzeichen und Port passen nicht zusammen",
		export.DropNoCallTX:      "keine Aussendung des Rufzeichens vor dem Bericht",
		export.DropAfterEnd:      "mehr als 20 s nach Testende gemeldet",
		export.DropOutside:       "Periode außerhalb des Laufs",
		export.DropTXSlot:        "eigene Aussendung in der Periode",
		export.DropOtherBand:     "auf einem anderen Band dekodiert",
		export.DropNoBlock:       "Periode in keinem Block ihrer Antenne",
		export.DropRepeat:        "dieselbe Station zweimal in der Periode",
		export.DropLowConf:       "unsichere Dekodierung",
	},
	antLabels:  map[string]string{"vertical": "Vertikal", "fan dipole": "Fächerdipol"},
	timeLayout: "2.1.2006 15:04 UTC",
	seriesDay:  "2.1. 15:04",
	lonW:       "°W", lonE: "°O", latS: "°S", latN: "°N",
	cardinals: [4]string{"N", "O", "S", "W"},

	mapTip: "%s, %s km, Azimut %s°", polarTip: "%s, Azimut %s°, %s", mapSNR: ", SNR %s dB", ownStation: "meine Station",
	mapLabelA: "Karte der Stationen, eingefärbt nach SNR auf Antenne A (%s), %s",
	mapLabelB: "Karte der Stationen, eingefärbt nach SNR auf Antenne B (%s), %s",
	mapLabelD: "Karte der Stationen, eingefärbt nach der stärkeren Antenne, %s oder %s, %s",
	noLocated: "keine Stationen mit bekanntem Standort",
	noSector:  "kein Sektor hat Daten", wireAxis: "Drahtachse %s°/%s°", broadside: "Breitseite",
	outward: "nach außen: %s besser", inward: "nach innen: %s besser", sectorTip: "%s: %s, %d Stationen, %d Paare, %s",
	polarLabel: "Polardiagramm: %s nach Sektor, %s", scatterLabel: "%s nach Entfernung, %s", hoursLabel: "%s nach UTC-Stunde, %s",
	distAxis: "Entfernung (km, logarithmisch)", diffAxis: "Differenz (dB)", scatterTip: "%s, %s km, %s", bandTip: "%s: %s, %d Stationen",
	hintUp: "▲ %s besser", hintDown: "▼ %s besser", noStratum: "keine Gruppe hat Daten",
	nothingCounted: "nichts gezählt", gapAxis: "Blöcke zwischen der Beobachtung auf %s und auf %s", gapLabel: "Histogramm der Paarabstände, %s",
	noPairs: "keine Paare", offsetAxis: "Berichtszeit, volle Sekunden nach Slotbeginn", offsetLabel: "Histogramm der Zeitversätze, %s",
	offsetDecodes: "RX nutzt meine WSJT-X-Dekodierungen. Jede Dekodierung hat ihre genaue Periode. Die Zeitprüfung gilt also nicht für RX.",
	noBlocks:      "keine Blöcke", sunTip: "Block %d: Sonnenhöhe %s°", meanSNRAxis: "mittlerer SNR (dB)", timeAxis: "Zeit (UTC)",
	blockTip: "Block %d, %s: mittlerer SNR %s dB, %d Berichte, %d Stationen", blockDeltaTip: "Block %d: Mittel der Paare: %s",
	seriesLabel: "Mittlerer SNR je Block auf %s und %s und die mittlere Differenz %s − %s im Zeitverlauf",

	intro:        "Antenne A ist [A]%[1]s. Antenne B ist [B]%[2]s.",
	introControl: "Dies ist ein Kontrolllauf. Beide Rufzeichen liefen auf Antenne A (%[3]s). Seite A ist [A]%[1]s. Seite B ist [B]%[2]s. Jede Differenz zeigt also nur die Wirkung des Rufzeichens.",
	introDiff: " Jede Differenz ist B minus A in Dezibel (dB), also %[2]s minus %[1]s. Eine positive Zahl bedeutet, dass %[2]s stärker ist. " +
		"Eine negative Zahl bedeutet, dass %[1]s stärker ist. Alle Diagramme zeigen die beiden Antennen in diesen zwei Farben. " +
		"Senden (TX) zeigt, wie gut andere Stationen mein Signal empfangen. Empfang (RX) zeigt, wie gut ich andere Stationen empfange. " +
		"RX ist der Störabstand (SNR) an meinem Empfänger. Er ist kein Antennengewinn. " +
		"Der 95-%%-Vertrauensbereich zeigt die Unsicherheit jedes Ergebnisses. " +
		"Ein Paar besteht aus zwei Beobachtungen derselben Station, je eine auf jeder Antenne, zeitlich nah beieinander. " +
		"Der Abschnitt Methoden am Ende erklärt die übrigen Begriffe.",
	capMapA: "[A]Antenne A, %[1]s: alle %[3]d Stationen mit bekanntem Standort, mit oder ohne Paar. " +
		"Die Deckkraft eines Punkts zeigt den mittleren SNR der Station (−26 dB blass bis +4 dB voll). Die Raute ist meine Station.",
	capMapB: "[B]Antenne B, %[2]s: alle %[3]d Stationen mit bekanntem Standort, gleiche Skala wie %[1]s.",
	capMapD: "[B]%[2]s stärker, [A]%[1]s stärker: die %[3]d Stationen mit Paaren. Die Deckkraft steigt mit der Differenz bis 10 dB. " +
		"Die Positionen kommen aus der gespeicherten Entfernung und dem Azimut. Die Karte ist ein flaches Gitter aus Breite und Länge.",
	capPolar: "Das Diagramm zeigt %[2]s gegen %[1]s in Sektoren von 45 Grad. Die Balken beginnen am Nullring. Ein Balken nach außen ([B]) bedeutet, dass %[2]s besser ist. " +
		"Ein Balken nach innen ([A]) bedeutet, dass %[1]s besser ist. Die dünnen Linien (Fehlerbalken) zeigen den 95-%%-Vertrauensbereich. Kleine Punkte sind einzelne Stationen. " +
		"Jeder Punkt hat die Farbe der Antenne, die für diese Station stärker ist.",
	capWire: " Die gestrichelte Linie ist die Drahtachse des Dipols (%[3]s° und die Gegenrichtung). Die gepunktete Linie ist die Breitseite (90° zum Draht).",
	capScatter: "Das Diagramm zeigt %[2]s minus %[1]s für jede Station, nach Entfernung. Ein Punkt über der Nulllinie ([B]) bedeutet, dass %[2]s stärker ist. " +
		"Ein Punkt unter der Nulllinie ([A]) bedeutet, dass %[1]s stärker ist. Große Punkte mit Balken sind die Mittelwerte der Entfernungsbereiche mit ihrem 95-%%-Vertrauensbereich.",
	capHours: "Das Diagramm zeigt %[2]s minus %[1]s als Mittel je Stunde, mit dem 95-%%-Vertrauensbereich. Ein Balken nach oben ([B]) bedeutet, dass %[2]s stärker ist. " +
		"Ein Balken nach unten ([A]) bedeutet, dass %[1]s stärker ist. Blasse Balken haben zu wenige Daten für eine Bewertung.",
	capGap: "Die Zahl der Blöcke zwischen der Beobachtung auf %[1]s und der Beobachtung auf %[2]s eines Paars. " +
		"Bei einem kleinen Abstand waren die Bedingungen auf beiden Antennen wahrscheinlich ähnlich.",
	capOffsets: "Die Sekunden zwischen Slotbeginn und Berichtszeit. Zwei schmale Spitzen sind normal. " +
		"Einige PSKReporter-Quellen nutzen den Slotbeginn (0 s). Andere nutzen die Dekodierzeit (etwa 12 bis 16 s). " +
		"Schmale Spitzen an diesen Stellen sind ein Hinweis, dass die Slot- und Antennenzuordnung stimmt. Eine breite oder verschobene Spitze ist ein Hinweis, dass die Zuordnung nicht zuverlässig ist.",
	capSeries: "Oberes Feld: mittlerer SNR je Block. [A]Kreise sind Antenne A (%[1]s). [B]Quadrate sind Antenne B (%[2]s). " +
		"Unteres Feld: Mittel von %[2]s minus %[1]s über die Paare, die im Block enden. Ein Punkt über null ([B]) bedeutet, dass %[2]s stärker ist. " +
		"Ein Punkt unter null ([A]) bedeutet, dass %[1]s stärker ist. Schattierung: [night]Sonne unter −12° an meiner Station (Nacht), " +
		"[tw]Sonne zwischen −12° und +6° (Dämmerung), ohne Schattierung: Tag.",
	methods: []methodText{
		{"Beobachtungen", "Ein Slot ist eine FT8-Periode von 15 Sekunden. Ein Block ist eine Folge von Slots auf derselben Antenne. " +
			"Der Test wechselt nach jedem Block zwischen Antenne A und Antenne B. " +
			"Ein PSKReporter-Spot ist ein Bericht einer anderen Station (Empfangsstation), die mein Signal empfing. " +
			"Für Senden (TX) sind die Berichte PSKReporter-Spots. Für Empfang (RX) sind die Berichte meine eigenen Dekodierungen. " +
			"Jeder Bericht gehört zu dem Block, der in seinem Slot aktiv war. " +
			"RX nutzt die WSJT-X-Dekodierungen, die 75auto aufzeichnet. Jede Dekodierung hat ihre genaue Periode. " +
			"Ältere Läufe haben diese Dekodierungen nicht. Für diese Läufe nutzt RX die PSKReporter-Spots meines Rufzeichens. " +
			"In einem Test mit zwei Rufzeichen bestimmt das Rufzeichen eines TX-Berichts die Antenne (Rufzeichen A auf Antenne A, Rufzeichen B auf Antenne B). " +
			"Die Berichtszeit ordnet den Bericht nur einem Block zu. Der mittlere SNR einer Station in einem Block ist eine Beobachtung. " +
			"Der Test nutzt die Slots nahe einem Antennenwechsel nicht."},
		{"Paare", "Ein Paar besteht aus zwei Beobachtungen derselben Station, je eine auf jeder Antenne, zeitlich nah beieinander. " +
			"Für TX liegen die beiden Blöcke höchstens {gapTX} Blöcke und {gapMin} Minuten auseinander (zwischen den Blockmitten). " +
			"Für RX liegen sie höchstens {gapRX} Block auseinander. Die Paarbildung beginnt bei den nächstgelegenen Blöcken und nutzt jeden Block nur einmal. " +
			"Ein Paar ergibt eine gepaarte Differenz: B minus A ({B} minus {A}). Ein Paar stammt immer aus einem Lauf."},
		{"Schätzung", "Zuerst berechnet das Programm die mittlere Differenz jeder Station. Das Hauptergebnis ist das Mittel dieser Stationsmittel. " +
			"Eine Station mit vielen Berichten zählt also genauso viel wie eine Station mit wenigen Berichten. " +
			"Der Abschnitt „Bewertung“ zeigt außerdem den Median der Stationsmittel und die Zahl der Stationen, die um mehr als {practical} dB besser oder schlechter sind. " +
			"Rufzeichen A läuft immer auf Antenne A, Rufzeichen B immer auf Antenne B. Die Differenz enthält also auch die Wirkung des Rufzeichens. " +
			"Ein Kontrolllauf (-control calls) behält Antenne A für beide Rufzeichen und misst diese Wirkung. " +
			"Die reihenfolgeausgeglichene Schätzung nutzt Paare aus benachbarten Blöcken und gewichtet die Reihenfolge A zuerst und B zuerst gleich. " +
			"Ein Unterschied zwischen dieser Schätzung und dem Gesamtergebnis ist ein Hinweis auf Drift, also eine Änderung der Bedingungen im Zeitverlauf. " +
			"Die Zeile für starke Signale nutzt nur Paare mit einem SNR von mindestens {strong} dB auf beiden Antennen. Diese Signale liegen weit über der Dekodiergrenze."},
		{"Vertrauensbereiche", "Der 95-%-Vertrauensbereich zeigt die Unsicherheit einer Schätzung. Ein Bootstrap wiederholt die Rechnung mit zufälligen Stichproben der Stationen. " +
			"Das Programm berechnet den Vertrauensbereich mit einem Bootstrap, der ganze Stationen neu zieht (Cluster-Bootstrap). " +
			"Das Programm nutzt {boot} Stichproben für das Gesamtergebnis und {bootStr} für jede Gruppe. " +
			"Der Vertrauensbereich umfasst die mittleren 95 % dieser Ergebnisse (Perzentilintervall). " +
			"Der Zufallsstartwert kommt aus den Laufkennungen. Dieselben Daten ergeben also immer dieselben Ergebnisse."},
		{"Bewertungen", "Eine Bewertung braucht insgesamt mindestens {minSta} Stationen. Eine Gruppe (Stratum) ist eine Teilmenge der Paare, zum Beispiel ein Sektor. " +
			"Eine Gruppe braucht mindestens {minStrSta} Stationen und {minStrPrs} Paare. Mit weniger Stationen oder Paaren lautet die Bewertung „zu wenige Daten“. " +
			"Eine Gruppe, die Zeile für starke Signale und die Driftprüfung nutzen Teilmengen aller Paare. " +
			"Wenn das Gesamtergebnis zu wenige Stationen hat, erhalten sie daher keine Bewertung. " +
			"Der p-Wert ist die Wahrscheinlichkeit für eine so große oder größere Differenz, wenn beide Antennen gleich gut sind. " +
			"Die Holm-Korrektur passt die p-Werte an, wenn viele Tests gleichzeitig laufen. " +
			"Das Programm wendet sie in jeder Familie von Gruppen an (Sektoren, Entfernungsbereiche, Pfadklassen, Stunden). " +
			"„{B} besser“ oder „{A} besser“ braucht einen p-Wert unter 0,05 nach der Holm-Korrektur (ein signifikantes Ergebnis). Außerdem muss die Differenz mindestens {practical} dB betragen. " +
			"„gleich innerhalb ±{equiv} dB“ braucht den ganzen Vertrauensbereich innerhalb ±{equiv} dB. Alle anderen Ergebnisse sind „kein klarer Unterschied“. " +
			"„nominell“ kennzeichnet ein Ergebnis mit einem p-Wert unter 0,05 nur vor der Holm-Korrektur."},
		{"Warum zwei Rufzeichen", "PSKReporter zeigt einen Spot desselben Rufzeichens von derselben Empfangsstation nur etwa einmal in 20 Minuten. " +
			"Mit einem Rufzeichen liefert eine Station, die beide Antennen hört, zwei Spots mit großem zeitlichem Abstand. " +
			"Mit einem eigenen Rufzeichen je Antenne kann jede Station in derselben Zeit einen Spot für jede Antenne liefern. " +
			"Der Nachteil ist, dass das Rufzeichen eine mögliche zweite Ursache ist. Ein Kontrolllauf misst sie."},
		{"Abdeckung", "Die TX-Abdeckung zählt die verschiedenen Empfangsstationen je Antenne in 30-Minuten-Fenstern. " +
			"Das Programm teilt diese Zahl durch die TX-Slots dieser Antenne im Fenster. " +
			"Ein Vorzeichentest vergleicht die Zahl der Stationen, die nur auf Antenne A vorkommen, mit der Zahl der Stationen, die nur auf Antenne B vorkommen (im selben Fenster). " +
			"Für RX vergleicht das Programm die dekodierten Stationen je RX-Slot zwischen benachbarten Blöcken. " +
			"Die größte Entfernung je Sektor ist das Maximum und das 90. Perzentil der Stationsentfernungen."},
		{"Pfadklasse", "Das Programm berechnet die Sonnenhöhe an beiden Enden jedes Pfads. Tag ist +6° oder höher. Nacht ist −12° oder tiefer. " +
			"Alles dazwischen ist Dämmerung. Zwei Nachtenden ergeben einen Nachtpfad. Zwei Tagenden ergeben einen Tagpfad. " +
			"Mindestens ein Dämmerungsende ergibt einen Graulinienpfad. Alle anderen Pfade sind gemischt."},
		{"RX ist SNR", "Die RX-Zahlen sind Differenzen des SNR, den mein Empfänger meldet. " +
			"Sie hängen vom Rauschen, vom Empfänger und von den Bandbedingungen ab, nicht nur von der Antenne."},
	},
}

// loc formats numbers, times and texts for one language.
type loc struct {
	de bool
	m  *msgs
}

func newLoc(lang string) loc {
	if lang == LangDE {
		return loc{de: true, m: &msgDE}
	}
	return loc{m: &msgEN}
}

// dec turns the decimal point of a formatted number into a comma in German.
func (l loc) dec(s string) string {
	if l.de {
		return strings.ReplaceAll(s, ".", ",")
	}
	return s
}

func (l loc) num(v float64, d int) string    { return l.dec(fnum(v, d)) }
func (l loc) signed(v float64, d int) string { return l.dec(fsigned(v, d)) }
func (l loc) p(v float64) string             { return l.dec(fp(v)) }
func (l loc) tick(v float64) string          { return l.dec(tickLabel(v)) }

// short formats v with as few decimals as needed ("0.5", "1").
func (l loc) short(v float64) string { return l.dec(strconv.FormatFloat(v, 'f', -1, 64)) }

// interval is "[lo, hi]"; German "[lo; hi]" because the comma is the decimal sign.
func (l loc) interval(lo, hi string) string {
	if l.de {
		return "[" + lo + "; " + hi + "]"
	}
	return "[" + lo + ", " + hi + "]"
}

func (l loc) ciText(e analysis.Estimate) string {
	return l.interval(l.signed(e.CILo, 1), l.signed(e.CIHi, 1))
}

func (l loc) time(tm time.Time) string {
	if tm.IsZero() {
		return "–"
	}
	return tm.UTC().Format(l.m.timeLayout)
}

func (l loc) noData(what string) template.HTML { return noData(l.m.noDataPrefix + what) }

// diff says a difference d (B minus A, dB) in words: "<B> stronger by 3.4 dB" or
// "no difference" (analysis.Names.Diff in the report language).
func (l loc) diff(nm analysis.Names, d float64) string {
	s := nm.Stronger(d)
	if s == "" {
		return l.m.noDiff
	}
	return fmt.Sprintf(l.m.stronger, s, l.num(math.Abs(d), 1))
}

// ci says the 95 % interval of a difference d, turned to the stronger side
// (analysis.Names.CI in the report language).
func (l loc) ci(nm analysis.Names, d, lo, hi float64) string {
	if nm.Stronger(d) == "" {
		return l.dec(analysis.Signed1(lo)) + l.m.ciTo + l.dec(analysis.Signed1(hi)) + fmt.Sprintf(l.m.ciPos, nm.B)
	}
	if d < 0 {
		lo, hi = -hi, -lo
	}
	return l.num(analysis.Round1(lo), 1) + l.m.ciTo + l.num(analysis.Round1(hi), 1) + " dB"
}

// verdict is the display text of a verdict constant (analysis.Names.Verdict in
// the report language).
func (l loc) verdict(nm analysis.Names, v string) string {
	switch v {
	case analysis.VerdictBBetter:
		return fmt.Sprintf(l.m.better, nm.B)
	case analysis.VerdictABetter:
		return fmt.Sprintf(l.m.better, nm.A)
	case analysis.VerdictEqual:
		return l.m.equal
	case analysis.VerdictUnclear:
		return l.m.unclear
	case analysis.VerdictTooFew, "":
		return l.m.tooFew
	}
	return v
}

// label translates a stratum label that the analysis writes in English (compass
// sectors, path classes); other labels stay as they are.
func (l loc) label(s string) string {
	if v, ok := l.m.pathLabels[s]; ok {
		return v
	}
	if v, ok := l.m.compassLabels[s]; ok {
		return v
	}
	return s
}

// antLabel translates the built-in default antenna labels; other labels from the
// run configuration stay as they are.
func (l loc) antLabel(s string) string {
	if v, ok := l.m.antLabels[strings.ToLower(strings.TrimSpace(s))]; ok {
		return v
	}
	return s
}

// dropReason translates a known drop reason of the export package.
func (l loc) dropReason(s string) string {
	if v, ok := l.m.dropReasons[s]; ok {
		return v
	}
	return s
}

func (l loc) rxSource(src string, n int) string {
	switch src {
	case analysis.RXDecodes:
		return fmt.Sprintf(l.m.rxDecodes, n)
	case analysis.RXPSK:
		return l.m.rxPSK
	case analysis.RXMixed:
		return fmt.Sprintf(l.m.rxMixed, n)
	}
	return ""
}

var (
	noteDecodes = regexp.MustCompile(`RX: WSJT-X decodes from the 75auto recording \((\d+) decodes in RX slots\)`)
	noteMixed   = regexp.MustCompile(`RX: mixed sources, WSJT-X decodes in some runs \((\d+) decodes in RX slots\) and PSK Reporter reports in the others`)
	noteCalls   = regexp.MustCompile(`call changes confirmed: (\d+), deferred: (\d+), failed: (\d+)`)
	noteTX      = regexp.MustCompile(`transmitted periods: (\d+), in odd slots: (\d+)`)
)

// note translates the notes that the analysis writes in a fixed form (the RX
// source line, the "decodes not used" prefix and the quality lines of the export package). Free-text notes stay as they are.
func (l loc) note(s string) string {
	rep := func(re *regexp.Regexp, src string) {
		s = re.ReplaceAllStringFunc(s, func(m string) string {
			n, _ := strconv.Atoi(re.FindStringSubmatch(m)[1])
			return l.rxSource(src, n)
		})
	}
	rep(noteDecodes, analysis.RXDecodes)
	rep(noteMixed, analysis.RXMixed)
	s = strings.Replace(s, analysis.RXSourceText(analysis.RXPSK, 0), l.m.rxPSK, 1)
	s = noteCalls.ReplaceAllStringFunc(s, func(m string) string {
		g := noteCalls.FindStringSubmatch(m)
		return fmt.Sprintf(l.m.callChanges, g[1], g[2], g[3])
	})
	s = noteTX.ReplaceAllStringFunc(s, func(m string) string {
		g := noteTX.FindStringSubmatch(m)
		return fmt.Sprintf(l.m.txPeriods, g[1], g[2])
	})
	s = strings.Replace(s, "halts of 75auto: ", l.m.halts, 1)
	s = strings.Replace(s, "75auto decodes not used: ", l.m.decodesNotUsed, 1)
	return s
}

// rich formats a caption: the text is escaped, then the tokens [A], [B], [night]
// and [tw] become colour swatches.
func rich(format string, a ...any) template.HTML {
	s := html.EscapeString(fmt.Sprintf(format, a...))
	s = strings.NewReplacer(
		"[A]", `<span class="sw sw-a"></span>`,
		"[B]", `<span class="sw sw-b"></span>`,
		"[night]", `<span class="sw sw-night"></span>`,
		"[tw]", `<span class="sw sw-tw"></span>`,
	).Replace(s)
	return template.HTML(s) // #nosec: the text was escaped above
}

// methodView is one rendered methods paragraph.
type methodView struct {
	Head string
	Body template.HTML
}

// methodsOf fills the {key} placeholders of the methods paragraphs.
func (l loc) methodsOf(a, b string, opt analysis.Options) []methodView {
	r := strings.NewReplacer(
		"{A}", a, "{B}", b,
		"{gapTX}", strconv.Itoa(opt.MaxGapTX), "{gapMin}", l.num(opt.MaxGapTXTime.Minutes(), 0), "{gapRX}", strconv.Itoa(opt.MaxGapRX),
		"{practical}", l.short(opt.Practical), "{strong}", strconv.Itoa(opt.StrongSNR),
		"{boot}", strconv.Itoa(opt.Bootstrap), "{bootStr}", strconv.Itoa(opt.BootstrapStr),
		"{minSta}", strconv.Itoa(opt.MinStations), "{minStrSta}", strconv.Itoa(opt.MinStratumSta), "{minStrPrs}", strconv.Itoa(opt.MinStratumPrs),
		"{equiv}", l.short(opt.Equivalence),
	)
	out := make([]methodView, 0, len(l.m.methods))
	for _, p := range l.m.methods {
		out = append(out, methodView{Head: p.Head, Body: rich("%s", r.Replace(p.Body))})
	}
	return out
}
