package decodes

import (
	"context"
	"errors"
	"os"
	"reflect"
	"testing"
	"time"
)

func TestSelect(t *testing.T) {
	names := []string{
		"75auto-20261202-090000.jsonl",
		"75auto-20261202-115049.jsonl", // the run's recording, a few s after the start
		"75auto-20261202-120500.jsonl", // 75auto restarted during the run
		"75auto-20261202-140000.jsonl", // after the run
		"notes.txt",
		"75auto-bad.jsonl",
	}
	start := time.Date(2026, 12, 2, 11, 50, 45, 0, time.UTC)
	end := time.Date(2026, 12, 2, 12, 56, 0, 0, time.UTC)
	got := Select(names, start, end)
	want := []string{"75auto-20261202-115049.jsonl", "75auto-20261202-120500.jsonl"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v want %v", got, want)
	}
	// The recording started before the run (no new session): the newest older one.
	if got := Select(names[:2], start.Add(time.Hour), end.Add(time.Hour)); !reflect.DeepEqual(got, names[1:2]) {
		t.Errorf("older: %v", got)
	}
	// More than 2 min after the start is not the run's recording.
	if got := Select([]string{"75auto-20261202-115500.jsonl"}, start, end); got != nil {
		t.Errorf("late: %v", got)
	}
}

type fakeRemote struct {
	names   []string
	files   map[string]string
	listErr error
	copied  []string
}

func (f *fakeRemote) List(context.Context) ([]string, error) { return f.names, f.listErr }
func (f *fakeRemote) Copy(_ context.Context, name, dst string) error {
	f.copied = append(f.copied, name)
	return os.WriteFile(dst, []byte(f.files[name]), 0o600)
}

func TestFetch(t *testing.T) {
	at := time.Date(2026, 12, 2, 11, 51, 12, 0, time.UTC)
	rem := &fakeRemote{
		names: []string{"75auto-20261202-115049.jsonl", "75auto-20261202-090000.jsonl"},
		files: map[string]string{"75auto-20261202-115049.jsonl": jline(at, "wsjtx", decodeDG(dec{new: true, ms: ms(11, 51, 0), msg: "CQ K1ABC FN42"}))},
	}
	start, end := time.Date(2026, 12, 2, 11, 50, 45, 0, time.UTC), time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	f, err := Fetch(context.Background(), rem, start, end, nil)
	if err != nil || len(f.Decodes) != 1 || len(rem.copied) != 1 || f.Files[0] != "75auto-20261202-115049.jsonl" {
		t.Fatalf("%v %+v copied %v", err, f, rem.copied)
	}
	if !f.From.Equal(start.Add(-15*time.Second)) || !f.To.Equal(end.Add(15*time.Second)) {
		t.Errorf("window %v %v", f.From, f.To)
	}
	if _, err := Fetch(context.Background(), &fakeRemote{names: []string{"75auto-20261202-130000.jsonl"}}, start, end, nil); !errors.Is(err, ErrNoRecording) {
		t.Errorf("no recording: %v", err)
	}
	boom := errors.New("ssh: connect timed out")
	if _, err := Fetch(context.Background(), &fakeRemote{listErr: boom}, start, end, nil); !errors.Is(err, boom) {
		t.Errorf("unreachable: %v", err)
	}
}

func TestScpArgsUseLegacyProtocol(t *testing.T) {
	args := scpArgs("h:src", "dst")
	if len(args) < 2 || args[1] != "-O" {
		t.Fatalf("scp args %v: want -O (the SFTP mode truncates copies from Windows)", args)
	}
	if args[len(args)-2] != "h:src" || args[len(args)-1] != "dst" {
		t.Fatalf("scp args %v: source and destination last", args)
	}
}

func TestParseSize(t *testing.T) {
	if n, err := parseSize("f", "17747998\r\n"); err != nil || n != 17747998 {
		t.Fatalf("parseSize = %d, %v", n, err)
	}
	for _, bad := range []string{"", "File Not Found", "-1"} {
		if _, err := parseSize("f", bad); err == nil {
			t.Fatalf("parseSize(%q): want an error", bad)
		}
	}
}

func TestCheckCopy(t *testing.T) {
	if err := checkCopy("f", 17747998, 204800); err == nil {
		t.Fatal("short copy: want an error")
	}
	if err := checkCopy("f", 100, 100); err != nil {
		t.Fatal(err)
	}
	if err := checkCopy("f", 100, 150); err != nil { // the file grew during the copy
		t.Fatal(err)
	}
}
