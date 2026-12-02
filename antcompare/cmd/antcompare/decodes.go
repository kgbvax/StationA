package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"antcompare/internal/decodes"
	"antcompare/internal/export"
	"antcompare/internal/store"
)

// fetchTimeout bounds listing and copying the recordings (about 100 MB per hour).
const fetchTimeout = 10 * time.Minute

// recFlags are the flags that say where the 75auto recordings are.
type recFlags struct {
	host, dir, source *string
	local             *multiFlag
}

func addRecFlags(fs *flag.FlagSet, withLocal bool) recFlags {
	r := recFlags{
		host: fs.String("recordings-host", decodes.DefaultHost, "ssh user@host of the PC with the 75auto recordings (RX decodes)"),
		dir:  fs.String("recordings-dir", decodes.DefaultDir, "folder of the 75auto recordings on that host"),
	}
	if withLocal {
		r.local = &multiFlag{}
		fs.Var(r.local, "recording", "local 75auto recording to read the RX decodes from instead of ssh (comma-separated; the flag can repeat)")
		r.source = fs.String("rx-source", "auto", "auto = RX from the 75auto decodes, PSK Reporter if they are not available; pskreporter = RX from PSK Reporter only")
	}
	return r
}

func (r recFlags) remote() decodes.SSH { return decodes.SSH{Host: *r.host, Dir: *r.dir} }

// localPaths splits the -recording values.
func localPaths(vals []string) []string {
	var out []string
	for _, v := range vals {
		for _, p := range strings.Split(v, ",") {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

// multiFlag is a string flag that can repeat.
type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

// decodeFetcher returns the decodes of a run: from the local recordings when
// given, else from the remote.
func decodeFetcher(rem decodes.Remote, log *slog.Logger) func(ctx context.Context, local []string, start, end time.Time) (decodes.File, error) {
	return func(ctx context.Context, local []string, start, end time.Time) (decodes.File, error) {
		if len(local) > 0 {
			from, to := decodes.Window(start, end)
			return decodes.ReadFiles(local, from, to)
		}
		return decodes.Fetch(ctx, rem, start, end, log)
	}
}

// sidecarPath is where the test command keeps the decodes of a session before the
// run is in the store: next to the session file.
func sidecarPath(session string) string {
	return strings.TrimSuffix(session, ".jsonl") + ".decodes.json"
}

func readDecodesFile(path string) (decodes.File, error) {
	var f decodes.File
	b, err := os.ReadFile(path)
	if err != nil {
		return f, err
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return f, fmt.Errorf("%s: %w", path, err)
	}
	return f, nil
}

func writeDecodesFile(path string, f decodes.File) error {
	b, err := json.MarshalIndent(f, "", " ")
	if err != nil {
		return err
	}
	return store.WriteFileAtomic(path, append(b, '\n'))
}

// fetchSidecar gets the decodes of a finished test right after the 75auto session
// (the shack PC may go to sleep later) and writes them next to the session file.
// A failure only logs a warning: the analysis then tries again or uses PSK Reporter.
func fetchSidecar(ctx context.Context, rem decodes.Remote, tl export.Timeline, session string, log *slog.Logger) {
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	f, err := decodes.Fetch(ctx, rem, tl.Start, tl.End, log)
	if err == nil && len(f.Decodes) == 0 {
		err = errors.New("the recording has no decodes in the run window")
	}
	if err != nil {
		log.Warn("75auto decodes not fetched; the analysis tries again, else RX comes from PSK Reporter", "err", err)
		return
	}
	if err := writeDecodesFile(sidecarPath(session), f); err != nil {
		log.Warn("decodes not written", "err", err)
		return
	}
	log.Info("75auto decodes fetched", "files", strings.Join(f.Files, ","), "decodes", len(f.Decodes))
}

// loadDecodes returns the decodes of a run for RX, or nil and the reason why RX
// comes from PSK Reporter. Order: forced PSK Reporter; the cached decodes (not with
// -refetch or -recording); a fetch (local recordings or the remote), cached on
// success. When a -refetch fails, the cached decodes are used again: a shack PC
// that sleeps must not turn a stored run back to PSK Reporter RX. A missing or
// unreachable recording is not an error.
func loadDecodes(st *store.Store, p pipeline, id string, tl export.Timeline, in analyzeInput) ([]decodes.Decode, string, error) {
	if in.RXSource == export.RXFromPSK {
		return nil, "-rx-source pskreporter", nil
	}
	if in.RXSource != "" && in.RXSource != "auto" {
		return nil, "", fmt.Errorf("-rx-source %q: want auto or pskreporter", in.RXSource)
	}
	if len(in.Recordings) == 0 && !in.Refetch {
		if ds, ok, err := cachedDecodes(st, id, in.Session); ok || err != nil {
			return ds, "", err
		}
	}
	if p.decodes == nil {
		return nil, "no source for the 75auto recordings", nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), fetchTimeout)
	defer cancel()
	f, err := p.decodes(ctx, in.Recordings, tl.Start, tl.End)
	if err == nil && len(f.Decodes) == 0 {
		err = errors.New("the recording has no decodes in the run window")
	}
	if err != nil {
		if len(in.Recordings) == 0 && in.Refetch {
			if ds, ok, cerr := cachedDecodes(st, id, in.Session); ok && cerr == nil {
				p.log.Warn("75auto decodes not fetched again: the cached decodes are used", "err", err)
				return ds, "", nil
			}
		}
		p.log.Warn("no 75auto decodes: RX comes from PSK Reporter", "err", err)
		return nil, err.Error(), nil
	}
	if err := st.WriteJSON(id, store.FileDecodes, f); err != nil {
		return nil, "", err
	}
	p.log.Info("75auto decodes", "files", strings.Join(f.Files, ","), "decodes", len(f.Decodes), "no_sender", f.NoSender)
	return f.Decodes, "", nil
}

// cachedDecodes are the decodes.json of the run, else the file the test command
// left next to the session (then copied into the store). ok is false when neither
// has decodes.
func cachedDecodes(st *store.Store, id, session string) ([]decodes.Decode, bool, error) {
	if st.Has(id, store.FileDecodes) {
		f, err := readDecodesFile(st.Path(id, store.FileDecodes))
		if err != nil {
			return nil, false, err
		}
		if len(f.Decodes) > 0 {
			return f.Decodes, true, nil
		}
	}
	if session != "" {
		if f, err := readDecodesFile(sidecarPath(session)); err == nil && len(f.Decodes) > 0 {
			return f.Decodes, true, st.WriteJSON(id, store.FileDecodes, f)
		}
	}
	return nil, false, nil
}

// storedDecodes are the cached decodes of a stored run for pool (nil = RX from
// PSK Reporter: no decodes.json, or the last analysis forced PSK Reporter).
func storedDecodes(st *store.Store, m store.Meta) ([]decodes.Decode, error) {
	if m.RXSource == export.RXFromPSK || !st.Has(m.ID, store.FileDecodes) {
		return nil, nil
	}
	f, err := readDecodesFile(st.Path(m.ID, store.FileDecodes))
	if err != nil {
		return nil, err
	}
	if len(f.Decodes) == 0 {
		return nil, nil
	}
	return f.Decodes, nil
}
