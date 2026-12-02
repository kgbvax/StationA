// Package decodes reads the WSJT-X decodes that 75auto records on the shack PC
// (one JSON line per event, the WSJT-X lines carry the raw UDP datagram) and
// fetches the recordings of a run from there. The decodes are the RX side of the
// antenna test: every station WSJT-X decoded, with the exact FT8 period.
package decodes

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Decode is one decoded message of another station.
type Decode struct {
	Slot    time.Time `json:"slot"` // start of the FT8 period (UTC)
	At      time.Time `json:"at"`   // when 75auto received it
	SNR     int       `json:"snr"`
	DT      float64   `json:"dt"`
	DF      int       `json:"df"` // audio offset, Hz
	Mode    string    `json:"mode"`
	Message string    `json:"message"`
	Sender  string    `json:"sender"`
	Grid    string    `json:"grid,omitempty"`
	DialHz  int64     `json:"dial_hz,omitempty"` // dial frequency from the last Status (0 = none yet)
	LowConf bool      `json:"low_confidence,omitempty"`
}

// File is decodes.json: the decodes of one run window and where they came from.
// The full recording is never stored.
type File struct {
	Files    []string  `json:"files"`
	From     time.Time `json:"from"`
	To       time.Time `json:"to"`
	Read     int       `json:"read"`      // new, on-air decodes in the window
	NoSender int       `json:"no_sender"` // of those: free text, hashed sender, ...
	Decodes  []Decode  `json:"decodes"`   // the ones with a sender call
}

// line is one line of a 75auto recording; only WSJT-X lines are decoded.
type line struct {
	At     time.Time `json:"at"`
	Source string    `json:"source"`
	Kind   string    `json:"kind"`
	Data   string    `json:"data"`
}

var wsjtxTag = []byte(`"source":"wsjtx"`)

// Read collects the decodes whose period starts in [from, to] into f. Lines that
// are not WSJT-X datagrams, replays (New = false), off-air decodes and broken
// lines (the last line of a file that is still written) are skipped.
func Read(r io.Reader, from, to time.Time, f *File) error {
	br := bufio.NewReaderSize(r, 1<<20)
	var dial int64
	for {
		b, err := br.ReadBytes('\n')
		if len(b) > 0 && bytes.Contains(b, wsjtxTag) {
			readLine(b, from, to, &dial, f)
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func readLine(b []byte, from, to time.Time, dial *int64, f *File) {
	var l line
	if json.Unmarshal(b, &l) != nil || l.Source != "wsjtx" || l.Kind != "udp" {
		return
	}
	raw, err := base64.StdEncoding.DecodeString(l.Data)
	if err != nil {
		return
	}
	r, typ, ok := header(raw)
	if !ok {
		return
	}
	switch typ {
	case typeStatus:
		if hz, ok := parseStatus(r); ok && hz > 0 {
			*dial = hz
		}
	case typeDecode:
		d, ok := parseDecode(r)
		if !ok || !d.New || d.OffAir {
			return
		}
		slot := slotTime(d.TimeMs, l.At)
		if slot.Before(from) || slot.After(to) {
			return
		}
		f.Read++
		sender, grid := Parse(d.Message)
		if sender == "" {
			f.NoSender++
			return
		}
		f.Decodes = append(f.Decodes, Decode{
			Slot: slot, At: l.At.UTC(), SNR: int(d.SNR), DT: math.Round(d.DT*100) / 100, DF: int(d.DF),
			Mode: d.Mode, Message: strings.TrimSpace(d.Message), Sender: sender, Grid: grid,
			DialHz: *dial, LowConf: d.LowConfidence,
		})
	}
}

// ReadFiles reads the recordings at paths (in order) into one File.
func ReadFiles(paths []string, from, to time.Time) (File, error) {
	f := File{From: from.UTC(), To: to.UTC(), Files: []string{}, Decodes: []Decode{}}
	for _, p := range paths {
		fh, err := os.Open(p)
		if err != nil {
			return f, err
		}
		err = Read(fh, from, to, &f)
		fh.Close()
		if err != nil {
			return f, err
		}
		f.Files = append(f.Files, filepath.Base(p))
	}
	return f, nil
}

// bands are the amateur bands by frequency, for the check that a decode was on
// the run band.
var bands = []struct {
	name   string
	lo, hi int64
}{
	{"160m", 1_800_000, 2_000_000}, {"80m", 3_500_000, 4_000_000}, {"60m", 5_250_000, 5_450_000},
	{"40m", 7_000_000, 7_300_000}, {"30m", 10_100_000, 10_150_000}, {"20m", 14_000_000, 14_350_000},
	{"17m", 18_068_000, 18_168_000}, {"15m", 21_000_000, 21_450_000}, {"12m", 24_890_000, 24_990_000},
	{"10m", 28_000_000, 29_700_000}, {"6m", 50_000_000, 54_000_000}, {"2m", 144_000_000, 148_000_000},
}

// BandOf is the band name of a dial frequency ("" if none matches).
func BandOf(hz int64) string {
	for _, b := range bands {
		if hz >= b.lo && hz <= b.hi {
			return b.name
		}
	}
	return ""
}
