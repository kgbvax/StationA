// Package session is the on-disk record of one antenna A/B run: a JSONL file with
// one event per line, written by `antcompare run` and read by `antcompare export`.
package session

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"sort"
	"sync"
	"time"
)

// Event kinds.
const (
	KindStart = "start" // run parameters (Band, A, B, Restore, Block)
	KindPort  = "port"  // ant-switch/state.selected changed (Port)
	KindTX    = "tx"    // radio/state.tx changed (TX: "tx" | "rx")
	KindFreq  = "freq"  // radio/state.freq_hz changed (FreqHz)
	KindCmd   = "cmd"   // a choose command was sent (Port)
	KindEnd   = "end"   // run finished

	// Kinds of the two-call test (antcompare test). Old files have none of them.
	KindAutoOp    = "autoop"     // auto-op liveness and session facts changed (AutoOp)
	KindCmdResult = "cmd_result" // auto-op answered a command (Cmd)
	KindCallReq   = "call_req"   // a my_call command was sent (Call)
	KindCall      = "call"       // call change state, or the DE call became Call.Call (Call)
	KindTxLine    = "txline"     // 75auto reported a transmitted period (TxLine)
	KindHalt      = "halt"       // 75auto halted TX (Halt)
	KindNote      = "note"       // free text of the orchestrator (Note)
	KindPower     = "power"      // RF power setting seen at start (Power)
	KindBlock0    = "block0"     // block 0 of the block loop starts at T; the warm-up before it is no block
)

// States of a Call event: the call-change states of 75auto, plus CallActive for the
// observation that the DE call of WSJT-X became Call.
const CallActive = "active"

// AutoOpEvent is the auto-op state at a change.
type AutoOpEvent struct {
	Online        bool   `json:"online"`
	Session       string `json:"session,omitempty"`
	Latched       bool   `json:"latched,omitempty"`
	DeCall        string `json:"de_call,omitempty"`
	CanSetCall    bool   `json:"can_set_call,omitempty"`
	PresenceEndMs int64  `json:"presence_end_ms,omitempty"`
	EndsAtMs      int64  `json:"ends_at_ms,omitempty"`
}

// CmdEvent is the result of one command.
type CmdEvent struct {
	CmdID  string `json:"cmd_id"`
	Action string `json:"action"`
	Result string `json:"result"`
	Reason string `json:"reason,omitempty"`
}

// CallEvent is a requested call change (call_req) or its state (call).
type CallEvent struct {
	Call   string `json:"call"`
	Port   string `json:"port,omitempty"`
	State  string `json:"state,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// TxLineEvent is one transmitted period reported by 75auto.
type TxLineEvent struct {
	PeriodStartMs int64  `json:"period_start_ms"`
	Text          string `json:"text"`
}

// HaltEvent is a Halt Tx of 75auto.
type HaltEvent struct {
	ID     int64  `json:"id,omitempty"`
	Action string `json:"action,omitempty"`
	Cause  string `json:"cause,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// PowerEvent is the RF power setting.
type PowerEvent struct {
	Watts int `json:"watts"`
}

// Antenna is one side of the comparison: a switch port and a display label.
type Antenna struct {
	Port  string `json:"port"`
	Label string `json:"label"`
}

// Event is one JSONL line. T is the local receive (or send) time.
type Event struct {
	T       time.Time `json:"t"`
	Kind    string    `json:"kind"`
	Port    string    `json:"port,omitempty"`
	TX      string    `json:"tx,omitempty"`
	FreqHz  int64     `json:"freq_hz,omitempty"`
	Band    string    `json:"band,omitempty"`
	A       *Antenna  `json:"a,omitempty"`
	B       *Antenna  `json:"b,omitempty"`
	Restore string    `json:"restore,omitempty"`
	Block   int       `json:"block,omitempty"`

	// Start event of a two-call test.
	CallA   string `json:"call_a,omitempty"`
	CallB   string `json:"call_b,omitempty"`
	Control string `json:"control,omitempty"` // "calls": the antenna stays on A, only the calls alternate
	// Primary is the configured call of WSJT-X: it reports what it hears to
	// PSKReporter under this call, whatever call it transmits.
	Primary string `json:"primary,omitempty"`

	// Payloads of the two-call test kinds; nil (and absent) in old files.
	AutoOp *AutoOpEvent `json:"autoop,omitempty"`
	Cmd    *CmdEvent    `json:"cmd_result,omitempty"`
	Call   *CallEvent   `json:"call,omitempty"`
	TxLine *TxLineEvent `json:"txline,omitempty"`
	Halt   *HaltEvent   `json:"halt,omitempty"`
	Note   string       `json:"note,omitempty"`
	Power  *PowerEvent  `json:"power,omitempty"`
}

// Writer appends events to a JSONL file; safe for concurrent use.
type Writer struct {
	mu sync.Mutex
	f  *os.File
}

// Create opens path for appending (0644).
func Create(path string) (*Writer, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	return &Writer{f: f}, nil
}

// CreateNew creates path (0644) for a new run and fails if the file exists, so two
// runs never share one session file.
func CreateNew(path string) (*Writer, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return nil, fmt.Errorf("session file %s exists: choose another -out", path)
		}
		return nil, err
	}
	return &Writer{f: f}, nil
}

// Write appends one event and syncs it, so a crash loses nothing already seen.
func (w *Writer) Write(e Event) error {
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, err := w.f.Write(append(b, '\n')); err != nil {
		return err
	}
	return w.f.Sync()
}

// Close closes the file.
func (w *Writer) Close() error { return w.f.Close() }

// Read parses a JSONL session, sorted by time. A last line that does not parse
// (a write cut off by a crash, a power loss or a full disk) is dropped with a
// warning; a broken line with more events after it is an error.
func Read(r io.Reader) ([]Event, error) {
	var out []Event
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	line := 0
	var badErr error // the last unparsable line, an error only if more lines follow
	badLine := 0
	for sc.Scan() {
		line++
		if len(sc.Bytes()) == 0 {
			continue
		}
		if badErr != nil {
			return nil, fmt.Errorf("line %d: %w", badLine, badErr)
		}
		var e Event
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			badErr, badLine = err, line
			continue
		}
		out = append(out, e)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if badErr != nil {
		slog.Warn("session: dropped unparsable last line (cut-off write)", "line", badLine, "err", badErr)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].T.Before(out[j].T) })
	return out, nil
}

// ReadBytes parses a JSONL session held in memory.
func ReadBytes(b []byte) ([]Event, error) { return Read(bytes.NewReader(b)) }
