package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"antcompare/internal/analysis"
	"antcompare/internal/decodes"
	"antcompare/internal/export"
	"antcompare/internal/store"
)

// decodePipe is the fake pipeline with the real analysis and a fake decode fetcher.
type decodePipe struct {
	calls int
	local []string
	err   error
}

func (d *decodePipe) pipe() pipeline {
	p := (&fakes{}).pipe()
	p.analyze = analysis.Analyze
	p.decodes = func(_ context.Context, local []string, start, end time.Time) (decodes.File, error) {
		d.calls++
		d.local = local
		if d.err != nil {
			return decodes.File{}, d.err
		}
		// writeTestSession: RX slots 15 (A), 75 and 105 (B).
		var ds []decodes.Decode
		for _, s := range []int64{15, 75, 105} {
			ds = append(ds, decodes.Decode{Slot: at(s), SNR: -10, Message: "CQ K1ABC FN42", Sender: "K1ABC", Grid: "FN42"},
				decodes.Decode{Slot: at(s), SNR: -5, Message: "W1AW G4XYZ -12", Sender: "G4XYZ"})
		}
		return decodes.File{Files: []string{"75auto-x.jsonl"}, Decodes: ds}, nil
	}
	return p
}

func TestAnalyzeRXFromDecodes(t *testing.T) {
	tmp := t.TempDir()
	sess := filepath.Join(tmp, "s.jsonl")
	writeTestSession(t, sess)
	st, _ := store.Open(filepath.Join(tmp, "store"))
	d := &decodePipe{}

	var out bytes.Buffer
	path, err := doAnalyze(st, d.pipe(), analyzeInput{Session: sess, Call: "DL9ET", WireAz: -1}, &out)
	if err != nil {
		t.Fatal(err)
	}
	id := filepath.Base(filepath.Dir(path))
	if d.calls != 1 || !st.Has(id, store.FileDecodes) {
		t.Fatalf("calls %d, decodes.json %v", d.calls, st.Has(id, store.FileDecodes))
	}
	for _, want := range []string{"RX: WSJT-X decodes from the 75auto recording (6 decodes in RX slots)",
		"PSK Reporter RX spots not used for RX 1", "RX (who I hear): Vertical 2 decodes, Fan dipole 4 decodes"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in\n%s", want, out.String())
		}
	}
	m, _ := st.ReadMeta(id)
	if m.RXSource != "decodes" || m.RX == nil || m.RX.Pairs != 2 {
		t.Errorf("meta rx_source %q rx %+v", m.RXSource, m.RX)
	}

	// Cached: no second fetch; -refetch and -recording fetch again.
	if _, err := doAnalyze(st, d.pipe(), analyzeInput{RunID: id, WireAz: -1}, io.Discard); err != nil || d.calls != 1 {
		t.Errorf("cache: %v calls %d", err, d.calls)
	}
	if _, err := doAnalyze(st, d.pipe(), analyzeInput{RunID: id, Refetch: true, WireAz: -1}, io.Discard); err != nil || d.calls != 2 {
		t.Errorf("refetch: %v calls %d", err, d.calls)
	}
	if _, err := doAnalyze(st, d.pipe(), analyzeInput{RunID: id, Recordings: []string{"/x/75auto-x.jsonl"}, WireAz: -1}, io.Discard); err != nil ||
		d.calls != 3 || len(d.local) != 1 {
		t.Errorf("local: %v calls %d local %v", err, d.calls, d.local)
	}

	// pool rebuilds the run with the stored decodes.
	m, _ = st.ReadMeta(id)
	if r, err := rebuildRun(st, m); err != nil || r.RXSource != analysis.RXDecodes || r.RXDecodes != 6 {
		t.Errorf("rebuild: %v %q %d", err, r.RXSource, r.RXDecodes)
	}

	// Forced PSK Reporter: no fetch, the meta says so, and pool follows it.
	out.Reset()
	if _, err := doAnalyze(st, d.pipe(), analyzeInput{RunID: id, RXSource: "pskreporter", WireAz: -1}, &out); err != nil || d.calls != 3 {
		t.Fatalf("pskreporter: %v calls %d", err, d.calls)
	}
	m, _ = st.ReadMeta(id)
	if m.RXSource != "pskreporter" || !strings.Contains(out.String(), "RX: PSK Reporter reports") {
		t.Errorf("forced: meta %q\n%s", m.RXSource, out.String())
	}
	if r, _ := rebuildRun(st, m); r.RXSource != analysis.RXPSK {
		t.Errorf("pool after forced PSK: %q", r.RXSource)
	}
	if _, err := doAnalyze(st, d.pipe(), analyzeInput{RunID: id, RXSource: "bogus"}, io.Discard); err == nil {
		t.Error("bad -rx-source accepted")
	}
}

func TestAnalyzeDecodesFallback(t *testing.T) {
	tmp := t.TempDir()
	sess := filepath.Join(tmp, "s.jsonl")
	writeTestSession(t, sess)
	st, _ := store.Open(filepath.Join(tmp, "store"))
	d := &decodePipe{err: errors.New("ssh iotte@bwpc: connection timed out")}
	var out bytes.Buffer
	path, err := doAnalyze(st, d.pipe(), analyzeInput{Session: sess, Call: "DL9ET", WireAz: -1}, &out)
	if err != nil {
		t.Fatal(err)
	}
	id := filepath.Base(filepath.Dir(path))
	m, _ := st.ReadMeta(id)
	if st.Has(id, store.FileDecodes) || m.RXSource != "pskreporter" {
		t.Errorf("decodes.json %v meta %q", st.Has(id, store.FileDecodes), m.RXSource)
	}
	for _, want := range []string{"RX: PSK Reporter reports", "75auto decodes not used: ssh iotte@bwpc: connection timed out", "Vertical 1 spots"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in\n%s", want, out.String())
		}
	}
}

// A -refetch while the shack PC is unreachable keeps the cached decodes: RX stays
// on the decodes, in the meta too (so pool keeps them).
func TestAnalyzeRefetchFailKeepsDecodes(t *testing.T) {
	tmp := t.TempDir()
	sess := filepath.Join(tmp, "s.jsonl")
	writeTestSession(t, sess)
	st, _ := store.Open(filepath.Join(tmp, "store"))
	d := &decodePipe{}
	path, err := doAnalyze(st, d.pipe(), analyzeInput{Session: sess, Call: "DL9ET", WireAz: -1}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	id := filepath.Base(filepath.Dir(path))
	d.err = errors.New("ssh iotte@bwpc: connection timed out")
	var out bytes.Buffer
	if _, err := doAnalyze(st, d.pipe(), analyzeInput{RunID: id, Refetch: true, WireAz: -1}, &out); err != nil || d.calls != 2 {
		t.Fatalf("refetch: %v calls %d", err, d.calls)
	}
	m, _ := st.ReadMeta(id)
	if m.RXSource != "decodes" || m.RX == nil || m.RX.Pairs != 2 || !st.Has(id, store.FileDecodes) {
		t.Errorf("meta rx_source %q rx %+v", m.RXSource, m.RX)
	}
	if !strings.Contains(out.String(), "RX: WSJT-X decodes from the 75auto recording") {
		t.Errorf("summary\n%s", out.String())
	}
}

type failRemote struct{}

func (failRemote) List(context.Context) ([]string, error)     { return nil, errors.New("unreachable") }
func (failRemote) Copy(context.Context, string, string) error { return nil }

// fetchSidecar only warns when the shack PC is not reachable.
func TestFetchSidecarUnreachable(t *testing.T) {
	sess := filepath.Join(t.TempDir(), "s.jsonl")
	fetchSidecar(context.Background(), failRemote{}, export.Timeline{}, sess, (&fakes{}).pipe().log)
	if _, err := readDecodesFile(sidecarPath(sess)); err == nil {
		t.Error("sidecar written without decodes")
	}
}

// The test command leaves the decodes next to the session file; analyze takes them
// from there and does not fetch.
func TestAnalyzeDecodesSidecar(t *testing.T) {
	tmp := t.TempDir()
	sess := filepath.Join(tmp, "s.jsonl")
	writeTestSession(t, sess)
	f, _ := (&decodePipe{}).pipe().decodes(context.Background(), nil, time.Time{}, time.Time{})
	if err := writeDecodesFile(sidecarPath(sess), f); err != nil {
		t.Fatal(err)
	}
	if sidecarPath(sess) != filepath.Join(tmp, "s.decodes.json") {
		t.Errorf("sidecar %s", sidecarPath(sess))
	}
	st, _ := store.Open(filepath.Join(tmp, "store"))
	d := &decodePipe{}
	path, err := doAnalyze(st, d.pipe(), analyzeInput{Session: sess, Call: "DL9ET", WireAz: -1}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if id := filepath.Base(filepath.Dir(path)); d.calls != 0 || !st.Has(id, store.FileDecodes) {
		t.Errorf("calls %d", d.calls)
	}
}

func TestLocalPaths(t *testing.T) {
	got := localPaths([]string{"a.jsonl, b.jsonl", "c.jsonl", ""})
	if strings.Join(got, "|") != "a.jsonl|b.jsonl|c.jsonl" {
		t.Errorf("%v", got)
	}
}
