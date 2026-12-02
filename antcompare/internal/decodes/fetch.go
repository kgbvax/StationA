package decodes

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Defaults of the shack PC that records the 75auto sessions.
const (
	DefaultHost = "iotte@bwpc"
	DefaultDir  = "C:/Users/iotte/75auto/recordings"
)

// startSlack: the run's recording can start a little after the run (start_session
// opens it); the newest recording up to run start + 2 min is the run's.
const startSlack = 2 * time.Minute

// oldRecording: a first recording that started this long before the run is
// probably not the run's session (no new session was opened); it is still used,
// with a warning, because it is copied in full.
const oldRecording = time.Hour

// ErrNoRecording means no recording covers the run.
var ErrNoRecording = errors.New("no 75auto recording covers the run")

// Remote lists and copies the recordings on the shack PC.
type Remote interface {
	List(ctx context.Context) ([]string, error)
	Copy(ctx context.Context, name, dst string) error
}

// SSH is the Remote over ssh and scp (key authentication, no prompts).
type SSH struct {
	Host string // user@host
	Dir  string // recordings folder, forward slashes
}

var sshOpts = []string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=20", "-o", "LogLevel=ERROR",
	// A PC that goes to sleep during the copy ends ssh/scp after about 60 s.
	"-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=4"}

// List runs "dir /b" on the Windows host.
func (s SSH) List(ctx context.Context) ([]string, error) {
	win := strings.ReplaceAll(s.Dir, "/", `\`)
	args := append(append([]string{}, sshOpts...), s.Host, `cmd /c dir /b "`+win+`"`)
	out, err := exec.CommandContext(ctx, "ssh", args...).Output()
	if err != nil {
		return nil, fmt.Errorf("ssh %s: %w", s.Host, cmdErr(err))
	}
	var names []string
	for _, l := range strings.Split(string(out), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			names = append(names, l)
		}
	}
	return names, nil
}

// Copy copies one recording to dst with scp.
func (s SSH) Copy(ctx context.Context, name, dst string) error {
	src := s.Host + ":" + strings.TrimRight(s.Dir, "/") + "/" + name
	args := append(append([]string{"-q"}, sshOpts...), src, dst)
	if out, err := exec.CommandContext(ctx, "scp", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("scp %s: %w: %s", src, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func cmdErr(err error) error {
	var ee *exec.ExitError
	if errors.As(err, &ee) && len(ee.Stderr) > 0 {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(ee.Stderr)))
	}
	return err
}

// nameTime is the UTC start time in a recording name, 75auto-YYYYMMDD-HHMMSS.jsonl.
func nameTime(name string) (time.Time, bool) {
	s, ok := strings.CutPrefix(name, "75auto-")
	if !ok {
		return time.Time{}, false
	}
	s, ok = strings.CutSuffix(s, ".jsonl")
	if !ok {
		return time.Time{}, false
	}
	t, err := time.ParseInLocation("20060102-150405", s, time.UTC)
	return t, err == nil
}

// Select picks the recordings of a run: the newest one that started at or before
// start + 2 min, and every later one that started at or before end (75auto
// restarted during the run). The result is in time order.
func Select(names []string, start, end time.Time) []string {
	type rec struct {
		name string
		t    time.Time
	}
	var rs []rec
	for _, n := range names {
		if t, ok := nameTime(n); ok {
			rs = append(rs, rec{n, t})
		}
	}
	sort.Slice(rs, func(i, j int) bool { return rs[i].t.Before(rs[j].t) })
	first := -1
	for i, r := range rs {
		if !r.t.After(start.Add(startSlack)) {
			first = i
		}
	}
	if first < 0 {
		return nil
	}
	out := []string{rs[first].name}
	for _, r := range rs[first+1:] {
		if r.t.After(end) {
			break
		}
		out = append(out, r.name)
	}
	return out
}

// Window is the period range a run keeps: one slot before the start to one slot
// after the end.
func Window(start, end time.Time) (from, to time.Time) {
	return start.Add(-15 * time.Second), end.Add(15 * time.Second)
}

// Fetch copies the run's recordings from the remote to a temporary folder, reads
// the decodes of [start, end] (Window) and removes the copies. log (may be nil)
// gets the chosen names and a warning when the first one is old.
func Fetch(ctx context.Context, r Remote, start, end time.Time, log *slog.Logger) (File, error) {
	names, err := r.List(ctx)
	if err != nil {
		return File{}, err
	}
	sel := Select(names, start, end)
	if len(sel) == 0 {
		return File{}, ErrNoRecording
	}
	if log != nil {
		log.Info("copying 75auto recordings", "files", strings.Join(sel, ","))
		if t, _ := nameTime(sel[0]); start.Sub(t) > oldRecording {
			log.Warn("the 75auto recording started long before the run: probably not the run's session, copied in full",
				"file", sel[0], "before_run", start.Sub(t).Round(time.Minute).String())
		}
	}
	tmp, err := os.MkdirTemp("", "antcompare-rec-")
	if err != nil {
		return File{}, err
	}
	defer os.RemoveAll(tmp)
	var paths []string
	for _, n := range sel {
		p := filepath.Join(tmp, filepath.Base(n))
		if err := r.Copy(ctx, n, p); err != nil {
			return File{}, err
		}
		paths = append(paths, p)
	}
	from, to := Window(start, end)
	return ReadFiles(paths, from, to)
}
