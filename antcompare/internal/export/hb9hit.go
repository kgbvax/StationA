package export

import (
	"fmt"
	"math"
	"strings"
	"time"
)

// HB9HIT FT8 Antenna Comparator import format (hb9hit.com/ft8-compare, exportJSON /
// mergeSession in the page source, appVersion 1.68). Import keeps a spot only with a
// non-empty antenna and sender; dir is "tx" or "rx".

// HBFile is the whole import file.
type HBFile struct {
	App        string   `json:"app"`
	Version    int      `json:"version"`
	AppVersion string   `json:"appVersion"`
	Exported   string   `json:"exported"`
	Form       HBForm   `json:"form"`
	Spots      []HBSpot `json:"spots"`
}

// HBForm restores the page's input rows on import (only when the page is empty).
type HBForm struct {
	Rows   []HBRow `json:"rows"`
	Window string  `json:"window"`
	Band   string  `json:"band"`
	Dir    string  `json:"dir"`
}

// HBRow is one input row: callsign, locator, antenna label.
type HBRow struct {
	C string `json:"c"`
	L string `json:"l"`
	A string `json:"a"`
}

// HBSpot is one reception report. Sender is the OTHER station in both directions.
type HBSpot struct {
	Antenna   string `json:"antenna"`
	Dir       string `json:"dir"`
	Sender    string `json:"sender"`
	TS        int64  `json:"ts"`
	SNR       int    `json:"snr"`
	RX        string `json:"rx"`
	RXLoc     string `json:"rxLoc"`
	Dist      *int   `json:"dist"`
	Azimuth   *int   `json:"azimuth"`
	Mode      string `json:"mode"`
	Freq      string `json:"freq"`
	Band      string `json:"band"`
	Locator   string `json:"locator"`
	Continent string `json:"continent"`
	TSHuman   string `json:"tsHuman"`
	Src       string `json:"src,omitempty"`
}

// NewHBSpot fills the derived fields the page would compute (distance and azimuth
// rounded like its geo(): azimuth null under 1 km).
func NewHBSpot(antenna, dir, call, myLoc, other, otherLoc string, ts int64, snr int, freqHz int64, band, mode string) HBSpot {
	s := HBSpot{
		Antenna: antenna, Dir: dir, Sender: strings.ToUpper(other), TS: ts, SNR: snr,
		RX: call, RXLoc: myLoc, Mode: mode, Band: band, Locator: otherLoc,
		Freq:    fmt.Sprintf("%.4f", float64(freqHz)/1e6),
		TSHuman: time.Unix(ts, 0).UTC().Format("2006-01-02 15:04:05"),
		Src:     "antcompare",
	}
	if la1, lo1, ok1 := LocatorLatLon(myLoc); ok1 {
		if la2, lo2, ok2 := LocatorLatLon(otherLoc); ok2 {
			km, az := DistAz(la1, lo1, la2, lo2)
			d := int(math.Round(km))
			s.Dist = &d
			if d >= 1 {
				a := int(math.Round(az))
				s.Azimuth = &a
			}
		}
	}
	return s
}
