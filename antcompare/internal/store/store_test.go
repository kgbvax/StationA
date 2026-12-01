package store

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"antcompare/internal/session"
)

func writeSession(t *testing.T, dir, name string, start time.Time) string {
	t.Helper()
	p := filepath.Join(dir, name)
	w, err := session.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	w.Write(session.Event{T: start, Kind: session.KindStart, Band: "40m",
		A: &session.Antenna{Port: "port3", Label: "Vertical"}, B: &session.Antenna{Port: "port6", Label: "Fan"}})
	w.Write(session.Event{T: start.Add(time.Hour), Kind: session.KindEnd})
	w.Close()
	return p
}

func TestResolveDir(t *testing.T) {
	t.Setenv("ANTCOMPARE_DIR", "")
	t.Setenv("XDG_DATA_HOME", "")
	if got := ResolveDir("/x"); got != "/x" {
		t.Error(got)
	}
	t.Setenv("XDG_DATA_HOME", "/xdg")
	if got := ResolveDir(""); got != "/xdg/antcompare" {
		t.Error(got)
	}
	t.Setenv("ANTCOMPARE_DIR", "/env")
	if got := ResolveDir(""); got != "/env" {
		t.Error(got)
	}
	if got := ResolveDir("/flag"); got != "/flag" {
		t.Error(got)
	}
	t.Setenv("ANTCOMPARE_DIR", "")
	t.Setenv("XDG_DATA_HOME", "")
	if got := ResolveDir(""); filepath.Base(got) != "antcompare" || filepath.Base(filepath.Dir(got)) != "share" {
		t.Error(got)
	}
}

func TestImportReuseCollisionList(t *testing.T) {
	tmp := t.TempDir()
	s, err := Open(filepath.Join(tmp, "store"))
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 11, 30, 19, 5, 0, 0, time.UTC)
	p1 := writeSession(t, tmp, "a.jsonl", t0)
	m, created, err := s.Import(p1, "night")
	if err != nil || !created || m.ID != "20261130-1905-40m" || m.Band != "40m" || m.A.Port != "port3" {
		t.Fatalf("%+v %v %v", m, created, err)
	}
	m2, created, err := s.Import(p1, "")
	if err != nil || created || m2.ID != m.ID {
		t.Fatalf("reuse: %+v %v %v", m2, created, err)
	}
	// Different content, same start minute: suffix -2.
	p2 := writeSession(t, tmp, "b.jsonl", t0.Add(20*time.Second))
	m3, created, err := s.Import(p2, "")
	if err != nil || !created || m3.ID != "20261130-1905-40m-2" {
		t.Fatalf("%+v %v %v", m3, created, err)
	}
	p3 := writeSession(t, tmp, "c.jsonl", t0.Add(48*time.Hour))
	if _, _, err := s.Import(p3, "day"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(s.Path(m.ID, FileSession)); len(b) == 0 {
		t.Error("session not copied")
	}
	all, _ := s.List(Filter{})
	if len(all) != 3 || all[0].ID != m.ID {
		t.Fatalf("all %+v", all)
	}
	if l, _ := s.List(Filter{Tag: "night"}); len(l) != 1 {
		t.Errorf("tag %+v", l)
	}
	if l, _ := s.List(Filter{Since: t0.Add(24 * time.Hour)}); len(l) != 1 || l[0].Tag != "day" {
		t.Errorf("since %+v", l)
	}
	if l, _ := s.List(Filter{Band: "20m"}); len(l) != 0 {
		t.Errorf("band %+v", l)
	}
}

func TestReindexAndAtomic(t *testing.T) {
	s, _ := Open(t.TempDir())
	id, _ := s.NewID(time.Date(2026, 1, 2, 3, 4, 0, 0, time.UTC), "40m")
	m := Meta{ID: id, Band: "40m", Start: time.Date(2026, 1, 2, 3, 4, 0, 0, time.UTC),
		Calls: []string{"DL9ET"}, Loc: "JO32WE", TX: &Verdict{Theta: 1.5, Verdict: "B better"}}
	if err := s.WriteMeta(m); err != nil {
		t.Fatal(err)
	}
	if err := s.WriteMeta(m); err != nil { // overwrite
		t.Fatal(err)
	}
	ms, err := s.Reindex()
	if err != nil || len(ms) != 1 || ms[0].Call() != "DL9ET" || ms[0].TX.Verdict != "B better" {
		t.Fatalf("%+v %v", ms, err)
	}
	if _, err := os.Stat(filepath.Join(s.Root, FileIndex)); err != nil {
		t.Fatal(err)
	}
	ents, _ := os.ReadDir(s.RunDir(id))
	if len(ents) != 1 {
		t.Errorf("leftover temp files: %v", ents)
	}
	// A directory without meta.json is ignored.
	os.Mkdir(filepath.Join(s.Root, "runs", "junk"), 0o755)
	if ms, _ := s.List(Filter{}); len(ms) != 1 {
		t.Errorf("%+v", ms)
	}
}
