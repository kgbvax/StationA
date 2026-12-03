// Package store keeps test runs on disk:
//
//	<dir>/runs/<id>/{session.jsonl, horst.json, decodes.json, hb9hit.json,
//	                 analysis.json, report.html, report.de.html,
//	                 summary.txt, meta.json}
//	<dir>/index.json   (rebuilt from the meta.json files)
//
// All writes are atomic (temporary file in the same directory, then rename).
package store

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"antcompare/internal/session"
)

// File names inside a run directory.
const (
	FileSession  = "session.jsonl"
	FileHorst    = "horst.json"
	FileDecodes  = "decodes.json" // the own WSJT-X decodes of the run window (75auto recording)
	FileHB9HIT   = "hb9hit.json"
	FileAnalysis = "analysis.json"
	FileReport   = "report.html"
	FileReportDE = "report.de.html" // the German report (report.LangPath of FileReport)
	FileSummary  = "summary.txt"
	FileMeta     = "meta.json"
	FileIndex    = "index.json"
)

// Antenna is one side of the comparison as stored in meta.json.
type Antenna struct {
	Port  string `json:"port"`
	Label string `json:"label"`
}

// Verdict is the overall result of one direction.
type Verdict struct {
	Theta    float64 `json:"theta"`
	CILo     float64 `json:"ci_lo"`
	CIHi     float64 `json:"ci_hi"`
	Stations int     `json:"stations"`
	Pairs    int     `json:"pairs"`
	Verdict  string  `json:"verdict"`
}

// SpotCounts summarises the labelling of the fetched spots.
type SpotCounts struct {
	Fetched int                       `json:"fetched"`
	Skipped int                       `json:"skipped"`
	Kept    map[string]map[string]int `json:"kept,omitempty"`
	Dropped map[string]map[string]int `json:"dropped,omitempty"`
}

// Meta describes one stored run (meta.json).
type Meta struct {
	ID      string    `json:"id"`
	Created time.Time `json:"created"`
	Band    string    `json:"band"`
	Start   time.Time `json:"start"`
	End     time.Time `json:"end"`
	Calls   []string  `json:"calls,omitempty"`
	Loc     string    `json:"loc,omitempty"`
	A       Antenna   `json:"a"`
	B       Antenna   `json:"b"`
	Tag     string    `json:"tag,omitempty"`
	// Control is "calls" for a control run (both calls on antenna A).
	Control       string      `json:"control,omitempty"`
	SessionSHA256 string      `json:"session_sha256,omitempty"`
	Spots         *SpotCounts `json:"spots,omitempty"`
	// RXSource is where RX came from in the last analysis: "decodes" (the 75auto
	// recording) or "pskreporter".
	RXSource string   `json:"rx_source,omitempty"`
	TX       *Verdict `json:"tx,omitempty"`
	RX       *Verdict `json:"rx,omitempty"`
}

// Call is the primary callsign ("" if none recorded).
func (m Meta) Call() string {
	if len(m.Calls) > 0 {
		return m.Calls[0]
	}
	return ""
}

// CallB is the second callsign of a two-call run ("" if none).
func (m Meta) CallB() string {
	if len(m.Calls) > 1 {
		return m.Calls[1]
	}
	return ""
}

// Filter selects runs for List. Zero fields match everything.
type Filter struct {
	Since time.Time // runs starting at or after this instant
	Tag   string
	Band  string
}

// Store is a runs directory.
type Store struct{ Root string }

// ResolveDir picks the store directory: the flag value, then $ANTCOMPARE_DIR, then
// $XDG_DATA_HOME/antcompare, then ~/.local/share/antcompare.
func ResolveDir(flagValue string) string {
	if flagValue != "" {
		return flagValue
	}
	if d := os.Getenv("ANTCOMPARE_DIR"); d != "" {
		return d
	}
	if x := os.Getenv("XDG_DATA_HOME"); x != "" {
		return filepath.Join(x, "antcompare")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", "antcompare")
}

// Open returns the store at dir, creating dir/runs if needed.
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(filepath.Join(dir, "runs"), 0o755); err != nil {
		return nil, err
	}
	return &Store{Root: dir}, nil
}

// RunDir is the directory of run id.
func (s *Store) RunDir(id string) string { return filepath.Join(s.Root, "runs", id) }

// Path is the path of a file of run id.
func (s *Store) Path(id, name string) string { return filepath.Join(s.RunDir(id), name) }

// NewID creates the directory of a new run and returns its id,
// YYYYMMDD-HHMM-<band> from the start time (UTC); -2, -3, ... on collision.
func (s *Store) NewID(start time.Time, band string) (string, error) {
	base := start.UTC().Format("20060102-1504")
	if band != "" {
		base += "-" + band
	}
	for n := 1; n < 1000; n++ {
		id := base
		if n > 1 {
			id = fmt.Sprintf("%s-%d", base, n)
		}
		err := os.Mkdir(s.RunDir(id), 0o755)
		if err == nil {
			return id, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return "", err
		}
	}
	return "", fmt.Errorf("no free run id for %s", base)
}

// WriteFile writes a file of run id atomically.
func (s *Store) WriteFile(id, name string, data []byte) error {
	return WriteFileAtomic(s.Path(id, name), data)
}

// ReadFile reads a file of run id.
func (s *Store) ReadFile(id, name string) ([]byte, error) { return os.ReadFile(s.Path(id, name)) }

// Has reports whether the file exists.
func (s *Store) Has(id, name string) bool {
	_, err := os.Stat(s.Path(id, name))
	return err == nil
}

// WriteJSON writes v as indented JSON, atomically.
func (s *Store) WriteJSON(id, name string, v any) error {
	b, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		return err
	}
	return s.WriteFile(id, name, append(b, '\n'))
}

// WriteMeta writes meta.json.
func (s *Store) WriteMeta(m Meta) error { return s.WriteJSON(m.ID, FileMeta, m) }

// ReadMeta reads meta.json of run id.
func (s *Store) ReadMeta(id string) (Meta, error) {
	var m Meta
	b, err := s.ReadFile(id, FileMeta)
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return m, fmt.Errorf("%s: %w", s.Path(id, FileMeta), err)
	}
	if m.ID == "" {
		m.ID = id
	}
	return m, nil
}

// WriteFileAtomic writes data to path through a temporary file in the same
// directory and a rename.
func WriteFileAtomic(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	ok = true
	return nil
}

// metas loads every readable meta.json, oldest run first. Broken ones are skipped
// and returned as errors in the second value.
func (s *Store) metas() ([]Meta, []error) {
	ents, err := os.ReadDir(filepath.Join(s.Root, "runs"))
	if err != nil {
		return nil, []error{err}
	}
	var out []Meta
	var errs []error
	for _, e := range ents {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		m, err := s.ReadMeta(e.Name())
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				errs = append(errs, err)
			}
			continue
		}
		out = append(out, m)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].Start.Equal(out[j].Start) {
			return out[i].Start.Before(out[j].Start)
		}
		return out[i].ID < out[j].ID
	})
	return out, errs
}

// Reindex rebuilds index.json from the meta.json files and returns the runs.
func (s *Store) Reindex() ([]Meta, error) {
	ms, _ := s.metas()
	if ms == nil {
		ms = []Meta{}
	}
	b, err := json.MarshalIndent(ms, "", " ")
	if err != nil {
		return nil, err
	}
	if err := WriteFileAtomic(filepath.Join(s.Root, FileIndex), append(b, '\n')); err != nil {
		return nil, err
	}
	return ms, nil
}

// List returns the runs that match f, oldest first.
func (s *Store) List(f Filter) ([]Meta, error) {
	ms, errs := s.metas()
	var out []Meta
	for _, m := range ms {
		if !f.Since.IsZero() && m.Start.Before(f.Since) {
			continue
		}
		if f.Tag != "" && m.Tag != f.Tag {
			continue
		}
		if f.Band != "" && m.Band != f.Band {
			continue
		}
		out = append(out, m)
	}
	if len(out) == 0 && len(errs) > 0 {
		return nil, errs[0]
	}
	return out, nil
}

// FileSHA256 is the hex SHA-256 of a file.
func FileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Import copies a session file into the store as a new run. If a run with the same
// session content (SHA-256 in meta.json) exists, that run is returned and created is
// false. Band, start, end and antennas come from the session events.
func (s *Store) Import(path, tag string) (m Meta, created bool, err error) {
	sum, err := FileSHA256(path)
	if err != nil {
		return m, false, err
	}
	if ms, _ := s.metas(); ms != nil {
		for _, e := range ms {
			if e.SessionSHA256 == sum {
				return e, false, nil
			}
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return m, false, err
	}
	evs, err := session.ReadBytes(data)
	if err != nil {
		return m, false, fmt.Errorf("%s: %w", path, err)
	}
	m = Meta{Created: time.Now().UTC(), Tag: tag, SessionSHA256: sum}
	for _, e := range evs {
		if m.Start.IsZero() || e.T.Before(m.Start) {
			m.Start = e.T
		}
		if e.T.After(m.End) {
			m.End = e.T
		}
		if e.Kind == session.KindStart {
			m.Band = e.Band
			if e.A != nil {
				m.A = Antenna{e.A.Port, e.A.Label}
			}
			if e.B != nil {
				m.B = Antenna{e.B.Port, e.B.Label}
			}
		}
	}
	if m.Start.IsZero() {
		return m, false, fmt.Errorf("%s: no events", path)
	}
	m.Start, m.End = m.Start.UTC(), m.End.UTC()
	if m.ID, err = s.NewID(m.Start, m.Band); err != nil {
		return m, false, err
	}
	if err := s.WriteFile(m.ID, FileSession, data); err != nil {
		os.RemoveAll(s.RunDir(m.ID))
		return m, false, err
	}
	if err := s.WriteMeta(m); err != nil {
		os.RemoveAll(s.RunDir(m.ID))
		return m, false, err
	}
	if _, err := s.Reindex(); err != nil {
		return m, true, err
	}
	return m, true, nil
}
