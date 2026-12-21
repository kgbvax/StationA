package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"antcompare/internal/analysis"
	"antcompare/internal/decodes"
	"antcompare/internal/export"
	"antcompare/internal/report"
	"antcompare/internal/session"
	"antcompare/internal/store"
)

// pipeline holds the parts of analyze/pool that touch the outside world, so tests can
// replace them.
type pipeline struct {
	analyze func([]analysis.Run, analysis.Options) analysis.Result
	render  func(io.Writer, analysis.Result, report.Meta) error
	// fetch gets the spots of the calls (call A first); expectB says the run
	// transmitted on call B, so a missing /P in the answer needs a second query.
	fetch func(ctx context.Context, calls []string, expectB bool, t0, t1 time.Time) ([]export.HorstSpot, error)
	// decodes reads the own WSJT-X decodes of a run from the local recordings, or
	// fetches them from the shack PC when local is empty (nil = none: RX from PSK
	// Reporter).
	decodes func(ctx context.Context, local []string, start, end time.Time) (decodes.File, error)
	now     func() time.Time
	log     *slog.Logger
}

func realPipeline(horstURL string, rem decodes.Remote, log *slog.Logger) pipeline {
	return pipeline{
		analyze: analysis.Analyze,
		render:  report.Write,
		fetch: func(ctx context.Context, calls []string, expectB bool, t0, t1 time.Time) ([]export.HorstSpot, error) {
			return export.Horst{HC: &http.Client{Timeout: 45 * time.Second}, Base: strings.TrimRight(horstURL, "/")}.
				Calls(ctx, calls, expectB, t0, t1)
		},
		decodes: decodeFetcher(rem, log),
		now:     time.Now,
		log:     log,
	}
}

// analyzeInput is the parsed analyze command line.
type analyzeInput struct {
	Session string // file to import, or
	RunID   string // a stored run
	Call    string
	CallB   string // second call of a two-call run ("" = the stored one)
	Loc     string
	Tag     string
	Refetch bool
	WireAz  float64 // < 0: no wire drawn
	Mode    string
	// RXSource is "auto" (or "": the decodes when available) or "pskreporter".
	RXSource string
	// Recordings are local 75auto recordings to read the decodes from (re-read on
	// every analyze, instead of the cache and the remote).
	Recordings []string
}

func wireOptions(az float64) analysis.Options {
	return analysis.Options{DipoleWireAz: az, HasWire: az >= 0}
}

// doAnalyze imports or loads a run, labels its spots, analyses it and writes every
// file of the run directory. It returns the report path.
func doAnalyze(st *store.Store, p pipeline, in analyzeInput, out io.Writer) (string, error) {
	var meta store.Meta
	switch {
	case in.Session != "" && in.RunID != "":
		return "", errors.New("use either -session or -run")
	case in.Session != "":
		m, created, err := st.Import(in.Session, in.Tag)
		if err != nil {
			return "", err
		}
		if created {
			p.log.Info("imported session", "run", m.ID)
		} else {
			p.log.Info("session already in the store", "run", m.ID)
		}
		meta = m
	case in.RunID != "":
		m, err := st.ReadMeta(in.RunID)
		if err != nil {
			return "", fmt.Errorf("run %s: %w", in.RunID, err)
		}
		meta = m
	default:
		return "", errors.New("-session or -run is required")
	}
	id := meta.ID

	evs, err := readSession(st.Path(id, store.FileSession))
	if err != nil {
		return "", err
	}
	tl := export.NewTimeline(evs)
	if tl.A.Port == "" {
		return "", fmt.Errorf("run %s has no start event (the run never passed its checks)", id)
	}

	// The calls: the flags, else the ones stored with the run, else the ones in the
	// start event of a two-call test.
	call, callB := strings.ToUpper(in.Call), strings.ToUpper(in.CallB)
	if call == "" {
		call = meta.Call()
	}
	if call == "" {
		call = tl.CallA
	}
	if call == "" {
		return "", errors.New("-call is required (no callsign stored for this run yet)")
	}
	if callB == "" && (in.Call == "" || strings.EqualFold(in.Call, meta.Call())) {
		callB = meta.CallB()
	}
	// Call A of a two-call test can be the configured call (DL9ET on antenna A,
	// DL9ET/P on antenna B). -call DL9ET then names call A, and call B comes from
	// the session, else the labels would fall back to the time of the spots.
	if callB == "" && strings.EqualFold(call, tl.CallA) {
		callB = tl.CallB
	}
	loc := strings.ToUpper(in.Loc)
	if loc == "" {
		loc = meta.Loc
	}
	if loc == "" {
		loc = "JO32WE"
	}
	meta.Calls, meta.Loc = []string{call}, loc
	if callB != "" {
		meta.Calls = append(meta.Calls, callB)
	}
	if in.Tag != "" {
		meta.Tag = in.Tag
	}
	meta.Control = tl.Control

	spots, err := loadSpots(st, p, id, meta.Calls, tl, in.Refetch)
	if err != nil {
		return "", err
	}

	mode := in.Mode
	if mode == "" {
		mode = "FT8"
	}
	ds, rxNote, err := loadDecodes(st, p, id, tl, in)
	if err != nil {
		return "", err
	}
	run, hb, counts := export.BuildRun(id, evs, spots, export.Options{Call: call, CallB: callB, Loc: loc, Mode: mode, RXDecodes: ds, RXNote: rxNote})
	opts := wireOptions(in.WireAz)
	res := p.analyze([]analysis.Run{run}, opts)

	if err := st.WriteJSON(id, store.FileHB9HIT, hb); err != nil {
		return "", err
	}
	if err := st.WriteJSON(id, store.FileAnalysis, res); err != nil {
		return "", err
	}
	rm := report.Meta{Generated: p.now().UTC(), Calls: meta.Calls, Loc: loc, Lat: run.Lat, Lon: run.Lon}
	title := func(lang string) string { return report.RunTitle(lang, id) }
	if err := p.writeReports(res, rm, title, store.FileReport, func(name string, b []byte) error { return st.WriteFile(id, name, b) }); err != nil {
		return "", err
	}
	var sum bytes.Buffer
	export.WriteSummary(&sum, tl, hb, counts)
	writeVerdicts(&sum, res, meta.Calls)
	if err := st.WriteFile(id, store.FileSummary, sum.Bytes()); err != nil {
		return "", err
	}

	meta.Spots = &store.SpotCounts{Fetched: counts.Fetched, Skipped: counts.Skipped, Kept: counts.Kept, Dropped: counts.Dropped}
	meta.TX, meta.RX = verdictOf(res.TX.Overall), verdictOf(res.RX.Overall)
	meta.RXSource = counts.RXSource
	if err := st.WriteMeta(meta); err != nil {
		return "", err
	}
	if _, err := st.Reindex(); err != nil {
		return "", err
	}
	out.Write(sum.Bytes())
	path := st.Path(id, store.FileReport)
	fmt.Fprintf(out, "\nRun %s stored in %s\nReport: %s\nReport (Deutsch): %s\n", id, st.RunDir(id), path, st.Path(id, store.FileReportDE))
	return path, nil
}

// writeReports renders the report in every language of report.Langs and writes
// each with write: the English one to path, the others to report.LangPath(path,
// lang). Each report links to the other language by its file name.
func (p pipeline) writeReports(res analysis.Result, rm report.Meta, title func(lang string) string, path string, write func(path string, b []byte) error) error {
	for i, lang := range report.Langs {
		m := rm
		m.Lang, m.Title = lang, title(lang)
		m.Other = filepath.Base(report.LangPath(path, report.Langs[(i+1)%len(report.Langs)]))
		var buf bytes.Buffer
		if err := p.render(&buf, res, m); err != nil {
			return fmt.Errorf("report: %w", err)
		}
		if err := write(report.LangPath(path, lang), buf.Bytes()); err != nil {
			return err
		}
	}
	return nil
}

func readSession(path string) ([]session.Event, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return session.Read(f)
}

// loadSpots reads the cached horst.json or fetches the spots once and caches them.
func loadSpots(st *store.Store, p pipeline, id string, calls []string, tl export.Timeline, refetch bool) ([]export.HorstSpot, error) {
	if !refetch && st.Has(id, store.FileHorst) {
		b, err := st.ReadFile(id, store.FileHorst)
		if err != nil {
			return nil, err
		}
		var spots []export.HorstSpot
		if err := json.Unmarshal(b, &spots); err != nil {
			return nil, fmt.Errorf("%s: %w", st.Path(id, store.FileHorst), err)
		}
		return spots, nil
	}
	now := p.now()
	t0, t1 := tl.Start.Add(-time.Minute), tl.End.Add(10*time.Minute)
	if age := now.Sub(tl.End); age < 10*time.Minute {
		p.log.Warn("run ended only recently; PSKReporter uploads still arrive for about 10 min", "ended_ago", age.Round(time.Second))
	}
	if t1.After(now) {
		t1 = now
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cb := ""
	if len(calls) > 1 {
		cb = calls[1]
	}
	spots, err := p.fetch(ctx, export.QueryCalls(tl, calls[0], cb), tl.ExpectsB(), t0, t1)
	if err != nil && spots == nil {
		return nil, err
	}
	if err != nil {
		p.log.Warn("partial history", "err", err)
	}
	if spots == nil {
		spots = []export.HorstSpot{}
	}
	if err := st.WriteJSON(id, store.FileHorst, spots); err != nil {
		return nil, err
	}
	return spots, nil
}

func verdictOf(e analysis.Estimate) *store.Verdict {
	return &store.Verdict{Theta: e.Theta, CILo: e.CILo, CIHi: e.CIHi, Stations: e.Stations, Pairs: e.Pairs, Verdict: e.Verdict}
}

// writeVerdicts prints the overall result per direction and names the stronger
// antenna. In a control run (every run a control run) the sides are the calls:
// calls[0] on side A, calls[1] on side B.
func writeVerdicts(w io.Writer, res analysis.Result, calls []string) {
	nm := resultNames(res, calls)
	fmt.Fprintf(w, "\nOverall (blocks paired close in time, 95%% CI):\n")
	for _, d := range []struct {
		name string
		r    analysis.DirResult
	}{{"TX (who hears me)", res.TX}, {"RX (who I hear)", res.RX}} {
		e := d.r.Overall
		if e.Stations == 0 && e.Pairs == 0 {
			fmt.Fprintf(w, "  %-18s no data\n", d.name)
			continue
		}
		fmt.Fprintf(w, "  %-18s %s (95%% CI %s), %d stations, %d pairs: %s\n",
			d.name, nm.Diff(e.Theta), nm.CI(e.Theta, e.CILo, e.CIHi, " .. "), e.Stations, e.Pairs, nm.Verdict(e.Verdict))
	}
	if line := analysis.RXSourceText(res.RXSource, res.RXDecodes); line != "" {
		fmt.Fprintf(w, "  %s\n", line)
	}
}

// resultNames names the sides of a result: the antennas, or the calls when every
// run is a control run.
func resultNames(res analysis.Result, calls []string) analysis.Names {
	if res.TX.Control || res.RX.Control {
		return controlNames(calls)
	}
	return analysis.NamesOf(res.A, res.B)
}

// controlNames are the call names of a control run; with other than two calls
// they fall back to "call A" and "call B".
func controlNames(calls []string) analysis.Names {
	if len(calls) == 2 {
		return analysis.CallNames(calls[0], calls[1])
	}
	return analysis.CallNames("", "")
}

func openFile(path string) {
	_ = exec.Command("open", path).Start()
}

func cmdAnalyze(args []string, log *slog.Logger) error {
	fs := flag.NewFlagSet("analyze", flag.ExitOnError)
	sess := fs.String("session", "", "session file to import into the store as a new run (or reuse if already imported)")
	runID := fs.String("run", "", "id of a stored run")
	call := fs.String("call", "", "own callsign as sent to PSKReporter (default: the one stored with the run)")
	callB := fs.String("call-b", "", "second callsign of a two-call run (default: the one stored with the run)")
	loc := fs.String("loc", "", "own locator (default: stored with the run, else JO32WE)")
	dir := fs.String("dir", "", "store directory (default $ANTCOMPARE_DIR, $XDG_DATA_HOME/antcompare, ~/.local/share/antcompare)")
	tag := fs.String("tag", "", "tag stored with the run")
	refetch := fs.Bool("refetch", false, "fetch the spots and the 75auto decodes again even if horst.json and decodes.json exist")
	horst := fs.String("horst", export.DefaultHorstURL, "horstreporter base URL")
	wire := fs.Float64("wire-az", 135, "azimuth of the B antenna's wire in degrees for the polar plot, negative = not drawn")
	open := fs.Bool("open", false, "open the report afterwards (macOS open)")
	rec := addRecFlags(fs, true)
	_ = fs.Parse(args)
	st, err := store.Open(store.ResolveDir(*dir))
	if err != nil {
		return err
	}
	path, err := doAnalyze(st, realPipeline(*horst, rec.remote(), log), analyzeInput{
		Session: *sess, RunID: *runID, Call: *call, CallB: *callB, Loc: *loc, Tag: *tag, Refetch: *refetch, WireAz: *wire,
		RXSource: *rec.source, Recordings: localPaths(*rec.local),
	}, os.Stdout)
	if err != nil {
		return err
	}
	if *open {
		openFile(path)
	}
	return nil
}

// poolInput is the parsed pool command line.
type poolInput struct {
	Filter store.Filter
	IDs    []string
	Out    string // report path; "" = <dir>/pooled-<timestamp>.html
	WireAz float64
}

// doPool rebuilds every selected run from its stored session and spots, analyses them
// together and writes one pooled report. It returns the report path.
func doPool(st *store.Store, p pipeline, in poolInput, out io.Writer) (string, error) {
	var metas []store.Meta
	if len(in.IDs) > 0 {
		for _, id := range in.IDs {
			m, err := st.ReadMeta(id)
			if err != nil {
				return "", fmt.Errorf("run %s: %w", id, err)
			}
			metas = append(metas, m)
		}
	} else {
		var err error
		if metas, err = st.List(in.Filter); err != nil {
			return "", err
		}
	}
	var runs []analysis.Run
	metaOf := map[string]store.Meta{}
	for _, m := range metas {
		run, err := rebuildRun(st, m)
		if err != nil {
			p.log.Warn("skipping run", "run", m.ID, "err", err)
			continue
		}
		runs = append(runs, run)
		metaOf[run.ID] = m
	}
	if len(runs) == 0 {
		return "", errors.New("no usable runs selected (a run needs session.jsonl, horst.json, a stored call and a start event; run analyze first)")
	}
	runs, skipped := poolSet(runs)
	if len(skipped) > 0 {
		if len(in.IDs) > 0 {
			return "", fmt.Errorf("runs %s are not comparable with %s (%s): pool only runs with the same band, A port, B port and control mode",
				runIDs(skipped), runIDs(runs), poolKey(runs[0]))
		}
		for _, r := range skipped {
			p.log.Warn("skipping run: other band, antennas or control mode", "run", r.ID, "run_set", poolKey(r), "pool_set", poolKey(runs[0]))
		}
		fmt.Fprintf(out, "Skipped %s: not the same band, antennas and control mode as the pooled runs (%s)\n", runIDs(skipped), poolKey(runs[0]))
	}
	var calls []string
	loc := ""
	for _, r := range runs {
		m := metaOf[r.ID]
		for _, c := range m.Calls {
			if !contains(calls, c) {
				calls = append(calls, c)
			}
		}
		if loc == "" {
			loc = m.Loc
		}
	}
	res := p.analyze(runs, wireOptions(in.WireAz))
	now := p.now().UTC()
	rm := report.Meta{Generated: now, Calls: calls, Loc: loc, Lat: runs[0].Lat, Lon: runs[0].Lon, Pooled: true}
	path := in.Out
	if path == "" {
		path = fmt.Sprintf("%s/pooled-%s.html", st.Root, now.Format("20060102-150405"))
	}
	title := func(lang string) string { return report.PooledTitle(lang, len(runs)) }
	if err := p.writeReports(res, rm, title, path, store.WriteFileAtomic); err != nil {
		return "", err
	}
	fmt.Fprintf(out, "Pooled %d runs:", len(runs))
	for _, r := range runs {
		fmt.Fprintf(out, " %s", r.ID)
	}
	fmt.Fprintf(out, "\nBand %s, %s (A) vs %s (B)\n", res.Band, res.A.Label, res.B.Label)
	writeVerdicts(out, res, calls)
	fmt.Fprintf(out, "\nReport: %s\nReport (Deutsch): %s\n", path, report.LangPath(path, report.LangDE))
	return path, nil
}

// poolKey names what must be equal in pooled runs: the band, the A and B ports and
// the control mode. A control run measures the call effect on antenna A, and a run
// with A and B swapped has deltas of the other sign; neither may be pooled with a
// regular run.
func poolKey(r analysis.Run) string {
	k := fmt.Sprintf("band %s, A %s, B %s", r.Band, r.A.Port, r.B.Port)
	if r.Control != "" {
		k += ", control " + r.Control
	}
	return k
}

// poolSet keeps the largest set of runs with one poolKey (on a tie, the set of the
// first run) and returns the other runs as skipped. Order is kept.
func poolSet(runs []analysis.Run) (keep, skipped []analysis.Run) {
	n := map[string]int{}
	for _, r := range runs {
		n[poolKey(r)]++
	}
	best := ""
	for _, r := range runs {
		if k := poolKey(r); best == "" || n[k] > n[best] {
			best = k
		}
	}
	for _, r := range runs {
		if poolKey(r) == best {
			keep = append(keep, r)
		} else {
			skipped = append(skipped, r)
		}
	}
	return keep, skipped
}

func runIDs(runs []analysis.Run) string {
	ids := make([]string, len(runs))
	for i, r := range runs {
		ids[i] = r.ID
	}
	return strings.Join(ids, ", ")
}

// rebuildRun builds the analysis input of a stored run.
func rebuildRun(st *store.Store, m store.Meta) (analysis.Run, error) {
	if m.Call() == "" {
		return analysis.Run{}, errors.New("no callsign in meta.json (run analyze -call first)")
	}
	evs, err := readSession(st.Path(m.ID, store.FileSession))
	if err != nil {
		return analysis.Run{}, err
	}
	b, err := st.ReadFile(m.ID, store.FileHorst)
	if err != nil {
		return analysis.Run{}, fmt.Errorf("no spots yet (run analyze first): %w", err)
	}
	var spots []export.HorstSpot
	if err := json.Unmarshal(b, &spots); err != nil {
		return analysis.Run{}, err
	}
	if export.NewTimeline(evs).A.Port == "" {
		return analysis.Run{}, errors.New("session has no start event")
	}
	loc := m.Loc
	if loc == "" {
		loc = "JO32WE"
	}
	ds, err := storedDecodes(st, m)
	if err != nil {
		return analysis.Run{}, err
	}
	run, _, _ := export.BuildRun(m.ID, evs, spots, export.Options{Call: m.Call(), CallB: m.CallB(), Loc: loc, Mode: "FT8", RXDecodes: ds})
	return run, nil
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

func parseSince(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	for _, layout := range []string{"2006-01-02", "2006-01-02T15:04", time.RFC3339} {
		if t, err := time.ParseInLocation(layout, s, time.UTC); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("-since %q: want YYYY-MM-DD", s)
}

func cmdPool(args []string, log *slog.Logger) error {
	fs := flag.NewFlagSet("pool", flag.ExitOnError)
	since := fs.String("since", "", "only runs starting on or after this UTC date (YYYY-MM-DD)")
	tag := fs.String("tag", "", "only runs with this tag")
	band := fs.String("band", "", "only runs on this band, e.g. 40m")
	runs := fs.String("runs", "", "comma-separated run ids (overrides the filters)")
	dir := fs.String("dir", "", "store directory")
	outFile := fs.String("out", "", "report file (default <dir>/pooled-<timestamp>.html)")
	wire := fs.Float64("wire-az", 135, "azimuth of the B antenna's wire in degrees, negative = not drawn")
	open := fs.Bool("open", false, "open the report afterwards (macOS open)")
	_ = fs.Parse(args)
	t, err := parseSince(*since)
	if err != nil {
		return err
	}
	st, err := store.Open(store.ResolveDir(*dir))
	if err != nil {
		return err
	}
	in := poolInput{Filter: store.Filter{Since: t, Tag: *tag, Band: *band}, Out: *outFile, WireAz: *wire}
	if *runs != "" {
		in.IDs = strings.Split(*runs, ",")
	}
	path, err := doPool(st, realPipeline(export.DefaultHorstURL, nil, log), in, os.Stdout)
	if err != nil {
		return err
	}
	if *open {
		openFile(path)
	}
	return nil
}

// doRuns prints the stored runs.
func doRuns(st *store.Store, reindex bool, f store.Filter, out io.Writer) error {
	if reindex {
		if _, err := st.Reindex(); err != nil {
			return err
		}
	}
	ms, err := st.List(f)
	if err != nil {
		return err
	}
	if len(ms) == 0 {
		fmt.Fprintf(out, "no runs in %s\n", st.Root)
		return nil
	}
	sort.SliceStable(ms, func(i, j int) bool { return ms[i].Start.Before(ms[j].Start) })
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tSTART (UTC)\tBAND\tTAG\tTX\tRX")
	for _, m := range ms {
		nm := analysis.NamesOf(analysis.Antenna(m.A), analysis.Antenna(m.B))
		if m.Control == "calls" {
			nm = controlNames(m.Calls)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", m.ID, m.Start.UTC().Format("2006-01-02 15:04"), m.Band, dash(m.Tag), verdictCell(nm, m.TX), verdictCell(nm, m.RX))
	}
	return tw.Flush()
}

func verdictCell(nm analysis.Names, v *store.Verdict) string {
	if v == nil {
		return "not analysed"
	}
	if v.Stations == 0 && v.Pairs == 0 {
		return "no data"
	}
	return fmt.Sprintf("%s, %s", nm.Diff(v.Theta), nm.Verdict(v.Verdict))
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func cmdRuns(args []string, _ *slog.Logger) error {
	fs := flag.NewFlagSet("runs", flag.ExitOnError)
	dir := fs.String("dir", "", "store directory")
	reindex := fs.Bool("reindex", false, "rebuild index.json from the meta.json files first")
	since := fs.String("since", "", "only runs on or after this UTC date")
	tag := fs.String("tag", "", "only runs with this tag")
	band := fs.String("band", "", "only runs on this band")
	_ = fs.Parse(args)
	t, err := parseSince(*since)
	if err != nil {
		return err
	}
	st, err := store.Open(store.ResolveDir(*dir))
	if err != nil {
		return err
	}
	return doRuns(st, *reindex, store.Filter{Since: t, Tag: *tag, Band: *band}, os.Stdout)
}
