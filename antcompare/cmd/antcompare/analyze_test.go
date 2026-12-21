package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"antcompare/internal/analysis"
	"antcompare/internal/export"
	"antcompare/internal/report"
	"antcompare/internal/session"
	"antcompare/internal/store"
)

const base = int64(1_796_000_400)

func at(sec int64) time.Time { return time.Unix(base+sec, 0).UTC() }

func writeTestSession(t *testing.T, path string) {
	t.Helper()
	writeTestSessionAB(t, path, session.Antenna{Port: "port3", Label: "Vertical"}, session.Antenna{Port: "port6", Label: "Fan dipole"}, 0)
}

// writeTestSessionAB writes the test session with the given A and B antennas,
// shifted by shift seconds.
func writeTestSessionAB(t *testing.T, path string, a, b session.Antenna, shift int64) {
	t.Helper()
	at := func(sec int64) time.Time { return at(sec + shift) }
	w, err := session.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	evs := []session.Event{
		{T: at(-5), Kind: session.KindStart, Band: "40m", A: &a, B: &b},
		{T: at(-5), Kind: session.KindPort, Port: a.Port},
		{T: at(58), Kind: session.KindPort, Port: b.Port},
		{T: at(125), Kind: session.KindEnd},
	}
	for _, s := range []int64{0, 30, 60, 90} {
		evs = append(evs, session.Event{T: at(s).Add(300 * time.Millisecond), Kind: session.KindTX, TX: "tx"},
			session.Event{T: at(s + 13), Kind: session.KindTX, TX: "rx"})
	}
	for _, e := range evs {
		w.Write(e)
	}
}

type fakes struct {
	fetches, analyzed int
	runsSeen          int
}

func (f *fakes) pipe() pipeline {
	return pipeline{
		analyze: func(rs []analysis.Run, o analysis.Options) analysis.Result {
			f.analyzed++
			f.runsSeen = len(rs)
			if len(rs[0].Obs) != 2 {
				panic("expected 2 obs")
			}
			est := analysis.Estimate{Stations: 20, Pairs: 30, Theta: 2.5, CILo: 1, CIHi: 4, Verdict: analysis.VerdictBBetter}
			return analysis.Result{Band: rs[0].Band, A: rs[0].A, B: rs[0].B, TX: analysis.DirResult{Overall: est}, RX: analysis.DirResult{Overall: analysis.Estimate{Verdict: analysis.VerdictTooFew}}, Options: o}
		},
		render: func(w io.Writer, r analysis.Result, m report.Meta) error {
			_, err := io.WriteString(w, `<html lang="`+m.Lang+`">`+m.Title+" | "+m.Other+"</html>")
			return err
		},
		fetch: func(context.Context, []string, bool, time.Time, time.Time) ([]export.HorstSpot, error) {
			f.fetches++
			return []export.HorstSpot{
				{T: base, SNR: -10, Locator: "FN31pr", SourceType: "mqtt", Band: "40m", Sender: "DL9ET", Receiver: "W1AW"},
				{T: base + 75, SNR: -15, Locator: "JO20", SourceType: "mqtt", Band: "40m", Sender: "ON4XX", Receiver: "DL9ET"},
			}, nil
		},
		now: func() time.Time { return at(100000) },
		log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
}

func TestAnalyzePoolRuns(t *testing.T) {
	tmp := t.TempDir()
	sess := filepath.Join(tmp, "s.jsonl")
	writeTestSession(t, sess)
	st, _ := store.Open(filepath.Join(tmp, "store"))
	f := &fakes{}

	var out bytes.Buffer
	path, err := doAnalyze(st, f.pipe(), analyzeInput{Session: sess, Call: "dl9et", Tag: "t1", WireAz: 135}, &out)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{store.FileSession, store.FileHorst, store.FileHB9HIT, store.FileAnalysis, store.FileReport, store.FileReportDE, store.FileSummary, store.FileMeta} {
		if !strings.HasPrefix(path, st.Root) || !st.Has(filepath.Base(filepath.Dir(path)), name) {
			t.Errorf("missing %s", name)
		}
	}
	if !strings.Contains(out.String(), "TX (who hears me)  Fan dipole stronger by 2.5 dB (95% CI 1.0 .. 4.0 dB), 20 stations, 30 pairs: Fan dipole better") || !strings.Contains(out.String(), "Report: "+path) {
		t.Errorf("output:\n%s", out.String())
	}
	id := filepath.Base(filepath.Dir(path))
	if report.LangPath(store.FileReport, report.LangDE) != store.FileReportDE {
		t.Errorf("store.FileReportDE %q is not the German path of %q", store.FileReportDE, store.FileReport)
	}
	for name, want := range map[string]string{
		store.FileReport:   `<html lang="en">Antenna comparison ` + id + " | report.de.html</html>",
		store.FileReportDE: `<html lang="de">Antennenvergleich ` + id + " | report.html</html>",
	} {
		if b, err := os.ReadFile(st.Path(id, name)); err != nil || string(b) != want {
			t.Errorf("%s: %v %q, want %q", name, err, b, want)
		}
	}
	if !strings.Contains(out.String(), "Report (Deutsch): "+st.Path(id, store.FileReportDE)) {
		t.Errorf("output does not name the German report:\n%s", out.String())
	}
	m, _ := st.ReadMeta(id)
	if m.Call() != "DL9ET" || m.Loc != "JO32WE" || m.Tag != "t1" || m.TX == nil || m.TX.Verdict != analysis.VerdictBBetter || m.Spots.Fetched != 2 {
		t.Errorf("meta %+v", m)
	}

	// Same session again, by file and by id: no second fetch, no second run.
	if _, err := doAnalyze(st, f.pipe(), analyzeInput{Session: sess, WireAz: -1}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if _, err := doAnalyze(st, f.pipe(), analyzeInput{RunID: id, WireAz: -1}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if f.fetches != 1 {
		t.Errorf("fetches %d, want 1 (cached)", f.fetches)
	}
	if _, err := doAnalyze(st, f.pipe(), analyzeInput{RunID: id, Refetch: true}, io.Discard); err != nil || f.fetches != 2 {
		t.Errorf("refetch: %v fetches %d", err, f.fetches)
	}
	if ms, _ := st.List(store.Filter{}); len(ms) != 1 {
		t.Errorf("runs %d, want 1", len(ms))
	}

	out.Reset()
	pp, err := doPool(st, f.pipe(), poolInput{Filter: store.Filter{Band: "40m"}}, &out)
	if err != nil || f.runsSeen != 1 || !strings.Contains(filepath.Base(pp), "pooled-") {
		t.Fatalf("pool: %v %q runs=%d", err, pp, f.runsSeen)
	}
	ppDE := strings.TrimSuffix(pp, ".html") + ".de.html"
	if b, _ := os.ReadFile(pp); !strings.Contains(string(b), "1 run pooled | "+filepath.Base(ppDE)) {
		t.Errorf("pooled report %s", b)
	}
	if b, _ := os.ReadFile(ppDE); !strings.Contains(string(b), `lang="de">Antennenvergleich, 1 Lauf zusammengefasst | `+filepath.Base(pp)) {
		t.Errorf("German pooled report %s", b)
	}
	if !strings.Contains(out.String(), "Report (Deutsch): "+ppDE) {
		t.Errorf("pool output does not name the German report:\n%s", out.String())
	}
	if _, err := doPool(st, f.pipe(), poolInput{Filter: store.Filter{Tag: "none"}}, io.Discard); err == nil {
		t.Error("empty pool accepted")
	}

	out.Reset()
	if err := doRuns(st, true, store.Filter{}, &out); err != nil || !strings.Contains(out.String(), id) || !strings.Contains(out.String(), "Fan dipole stronger by 2.5 dB, Fan dipole better") {
		t.Errorf("runs: %v\n%s", err, out.String())
	}
}

func TestAnalyzeNeedsCall(t *testing.T) {
	tmp := t.TempDir()
	sess := filepath.Join(tmp, "s.jsonl")
	writeTestSession(t, sess)
	st, _ := store.Open(filepath.Join(tmp, "store"))
	f := &fakes{}
	if _, err := doAnalyze(st, f.pipe(), analyzeInput{Session: sess}, io.Discard); err == nil {
		t.Error("no call accepted")
	}
}

// A session of the two-call test names its calls in the start event: analyze needs no
// -call, stores both, asks horstreporter for both and labels by call.
func TestAnalyzeTwoCallSession(t *testing.T) {
	tmp := t.TempDir()
	sess := filepath.Join(tmp, "s.jsonl")
	w, err := session.Create(sess)
	if err != nil {
		t.Fatal(err)
	}
	call := func(s int64, c, port string) session.Event {
		return session.Event{T: at(s), Kind: session.KindCall, Call: &session.CallEvent{Call: c, Port: port, State: session.CallActive}}
	}
	evs := []session.Event{
		{T: at(-5), Kind: session.KindStart, Band: "40m", CallA: "DL9ET", CallB: "DL9ET/P",
			A: &session.Antenna{Port: "port3", Label: "Vertical"}, B: &session.Antenna{Port: "port6", Label: "Fan dipole"}},
		{T: at(-5), Kind: session.KindPort, Port: "port3"},
		call(-5, "DL9ET", "port3"),
		call(45, "DL9ET/P", "port6"),
		{T: at(58), Kind: session.KindPort, Port: "port6"},
		{T: at(125), Kind: session.KindEnd},
	}
	for _, s := range []int64{0, 30, 60, 90} {
		evs = append(evs, session.Event{T: at(s).Add(300 * time.Millisecond), Kind: session.KindTX, TX: "tx"},
			session.Event{T: at(s + 13), Kind: session.KindTX, TX: "rx"})
	}
	for _, e := range evs {
		w.Write(e)
	}
	w.Close()

	st, _ := store.Open(filepath.Join(tmp, "store"))
	var gotCalls []string
	var gotExpectB bool
	p := (&fakes{}).pipe()
	p.analyze = func(rs []analysis.Run, o analysis.Options) analysis.Result {
		est := analysis.Estimate{Verdict: analysis.VerdictTooFew}
		r := rs[0]
		if r.CallA != "DL9ET" || r.CallB != "DL9ET/P" || len(r.Obs) != 2 || r.Obs[0].Call != "DL9ET" || r.Obs[1].Call != "DL9ET/P" {
			t.Errorf("run %+v obs %+v", r, r.Obs)
		}
		return analysis.Result{Band: r.Band, A: r.A, B: r.B, TX: analysis.DirResult{Overall: est}, RX: analysis.DirResult{Overall: est}, Options: o}
	}
	p.fetch = func(_ context.Context, calls []string, expectB bool, _, _ time.Time) ([]export.HorstSpot, error) {
		gotCalls, gotExpectB = calls, expectB
		return []export.HorstSpot{
			{T: base, SNR: -10, Locator: "FN31pr", SourceType: "mqtt", Band: "40m", Sender: "DL9ET", Receiver: "W1AW"},
			{T: base + 60, SNR: -8, Locator: "FN31pr", SourceType: "mqtt", Band: "40m", Sender: "DL9ET/P", Receiver: "W1AW"},
		}, nil
	}
	path, err := doAnalyze(st, p, analyzeInput{Session: sess, WireAz: -1}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(gotCalls, ",") != "DL9ET,DL9ET/P" || !gotExpectB {
		t.Errorf("fetch calls %v expectB %v", gotCalls, gotExpectB)
	}
	m, _ := st.ReadMeta(filepath.Base(filepath.Dir(path)))
	if m.Call() != "DL9ET" || m.CallB() != "DL9ET/P" {
		t.Errorf("meta calls %v", m.Calls)
	}
	// Reading the stored run again rebuilds it with both calls.
	if r, err := rebuildRun(st, m); err != nil || r.CallB != "DL9ET/P" {
		t.Errorf("rebuild: %v %+v", err, r.CallB)
	}
	// -call with the configured call names call A: call B still comes from the session.
	st2, _ := store.Open(filepath.Join(tmp, "store2"))
	gotCalls = nil
	if _, err := doAnalyze(st2, p, analyzeInput{Session: sess, Call: "dl9et", WireAz: -1}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if strings.Join(gotCalls, ",") != "DL9ET,DL9ET/P" || !gotExpectB {
		t.Errorf("-call dl9et: fetch calls %v expectB %v", gotCalls, gotExpectB)
	}
}

func TestWriteVerdictsNames(t *testing.T) {
	res := analysis.Result{
		A:  analysis.Antenna{Port: "port3", Label: "Vertical"},
		B:  analysis.Antenna{Port: "port6", Label: "Fan dipole"},
		TX: analysis.DirResult{Overall: analysis.Estimate{Theta: 0.02, CILo: -1.04, CIHi: 0.94, Stations: 20, Pairs: 30, Verdict: analysis.VerdictEqual}},
		RX: analysis.DirResult{Overall: analysis.Estimate{Verdict: analysis.VerdictTooFew}},
	}
	var b strings.Builder
	writeVerdicts(&b, res, []string{"DL9ET", "DL9ET/P"})
	out := b.String()
	for _, want := range []string{
		"TX (who hears me)  no difference (95% CI -1.0 .. +0.9 dB, positive = Fan dipole stronger), 20 stations, 30 pairs",
		"RX (who I hear)    no data\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	if strings.Contains(out, "too few data") {
		t.Errorf("no-data line repeats the verdict:\n%s", out)
	}

	// control run: the sides are the calls
	res.TX.Control, res.RX.Control = true, true
	res.TX.Overall.Theta, res.TX.Overall.Verdict = -2, analysis.VerdictABetter
	b.Reset()
	writeVerdicts(&b, res, []string{"DL9ET", "DL9ET/P"})
	if out := b.String(); !strings.Contains(out, "call DL9ET stronger by 2.0 dB") || !strings.Contains(out, ": call DL9ET better") || strings.Contains(out, "Vertical") {
		t.Errorf("control run:\n%s", out)
	}
}

func TestPoolSet(t *testing.T) {
	ab := func(id, band, a, b, control string) analysis.Run {
		return analysis.Run{ID: id, Band: band, A: analysis.Antenna{Port: a}, B: analysis.Antenna{Port: b}, Control: control}
	}
	runs := []analysis.Run{
		ab("swapped", "40m", "port6", "port3", ""),
		ab("r1", "40m", "port3", "port6", ""),
		ab("control", "40m", "port3", "port6", "calls"),
		ab("r2", "40m", "port3", "port6", ""),
		ab("20m", "20m", "port3", "port6", ""),
	}
	keep, skipped := poolSet(runs)
	if got := runIDs(keep); got != "r1, r2" {
		t.Errorf("kept %s", got)
	}
	if got := runIDs(skipped); got != "swapped, control, 20m" {
		t.Errorf("skipped %s", got)
	}
	// A tie keeps the set of the first run.
	keep, _ = poolSet([]analysis.Run{runs[0], runs[1]})
	if runIDs(keep) != "swapped" {
		t.Errorf("tie kept %s", runIDs(keep))
	}
}

// TestPoolRefusesMixedRuns: runs with swapped antennas are skipped when selected by
// a filter and refused when named with -runs.
func TestPoolRefusesMixedRuns(t *testing.T) {
	tmp := t.TempDir()
	st, _ := store.Open(filepath.Join(tmp, "store"))
	f := &fakes{}
	pipe := f.pipe()
	pipe.analyze = func(rs []analysis.Run, o analysis.Options) analysis.Result {
		f.runsSeen = len(rs)
		return analysis.Result{Band: rs[0].Band, A: rs[0].A, B: rs[0].B, Options: o}
	}
	var ids []string
	for i, sw := range []bool{false, true} {
		a, b := session.Antenna{Port: "port3", Label: "Vertical"}, session.Antenna{Port: "port6", Label: "Fan dipole"}
		if sw {
			a, b = b, a
		}
		sess := filepath.Join(tmp, fmt.Sprintf("s%d.jsonl", i))
		writeTestSessionAB(t, sess, a, b, int64(i)*86400)
		path, err := doAnalyze(st, pipe, analyzeInput{Session: sess, Call: "dl9et", WireAz: -1}, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, filepath.Base(filepath.Dir(path)))
	}
	var out bytes.Buffer
	if _, err := doPool(st, pipe, poolInput{Filter: store.Filter{Band: "40m"}}, &out); err != nil {
		t.Fatal(err)
	}
	if f.runsSeen != 1 || !strings.Contains(out.String(), "Skipped "+ids[1]) {
		t.Errorf("pooled %d runs, output:\n%s", f.runsSeen, out.String())
	}
	if _, err := doPool(st, pipe, poolInput{IDs: ids}, io.Discard); err == nil || !strings.Contains(err.Error(), "not comparable") {
		t.Errorf("explicit mixed pool: %v", err)
	}
}
