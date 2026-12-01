package autoop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"antcompare/internal/clock"
)

// AnswerTimeout is how long Send waits for remote.last_cmd to carry the id of the
// command (75auto answers within a second; the page shows NO ANSWER after 5 s).
const AnswerTimeout = 8 * time.Second

// The only commands antcompare may send. touch, arm_cq, mode and every other action
// can raise the presence time or change what the station transmits; antcompare must
// never send them, so Send refuses them before anything is published.
const (
	ActStart = "start_session"
	ActEnd   = "end_session"
	ActMyCal = "my_call"
	ActStop  = "stop"
)

var allowed = map[string]bool{ActStart: true, ActEnd: true, ActMyCal: true, ActStop: true}

// StartValue is the value of start_session. The key order is the signed order.
type StartValue struct {
	RuleSet string `json:"rule_set"`
	Mode    string `json:"mode"`
	MaxS    int    `json:"max_s,omitempty"`
}

// MyCallValue is the value of my_call.
type MyCallValue struct {
	Call string `json:"call"`
	Port string `json:"port,omitempty"`
}

// Errors of Send.
var (
	ErrNoAnswer = errors.New("auto-op gave no answer")
)

// NotAllowedError is returned for an action outside the allowlist.
type NotAllowedError struct{ Action string }

func (e *NotAllowedError) Error() string {
	return fmt.Sprintf("action %q is not allowed for antcompare", e.Action)
}

// PublishError is a command that could not be published (the broker link is down).
type PublishError struct {
	Action string
	Err    error
}

func (e *PublishError) Error() string { return fmt.Sprintf("publish %s: %v", e.Action, e.Err) }

// Unwrap gives the transport error.
func (e *PublishError) Unwrap() error { return e.Err }

// RefusedError is a command that 75auto refused.
type RefusedError struct{ Action, Reason string }

func (e *RefusedError) Error() string {
	return fmt.Sprintf("auto-op refused %s: %s", e.Action, e.Reason)
}

// IsRefused reports whether err is a refusal with the given reason.
func IsRefused(err error, reason string) bool {
	var r *RefusedError
	return errors.As(err, &r) && r.Reason == reason
}

// Sent is one published command, for the record and for tests.
type Sent struct {
	Action string
	Value  json.RawMessage
	ID     string
	At     time.Time
}

// Client reads the auto-op documents and sends signed commands, one at a time.
type Client struct {
	tr     Transport
	key    []byte
	prefix string
	clk    clock.Clock
	log    *slog.Logger

	mu        sync.Mutex
	st        State
	haveState bool
	liveAt    time.Time
	stateAt   time.Time
	status    string
	statusAt  time.Time
	beat      Beat
	haveBeat  bool
	beatAt    time.Time
	meta      Meta
	haveMeta  bool
	sent      []Sent

	sendMu sync.Mutex
}

// New makes a client for the slot at prefix (for example muehle/hf/auto-op). key may
// be empty for a read-only client; Send then fails with ErrNoKey.
func New(tr Transport, key []byte, prefix string, clk clock.Clock, log *slog.Logger) *Client {
	if log == nil {
		log = slog.Default()
	}
	return &Client{tr: tr, key: key, prefix: strings.TrimRight(prefix, "/"), clk: clk, log: log}
}

// Subscribe subscribes to /state, /beat, /status and /meta. The handlers only store
// what they get.
func (c *Client) Subscribe() error {
	for suffix, h := range map[string]func([]byte, bool){
		"/state": c.onState, "/beat": c.onBeat, "/status": c.onStatus, "/meta": c.onMeta,
	} {
		h := h
		if err := c.tr.Subscribe(c.prefix+suffix, func(_ string, p []byte, retained bool) { h(p, retained) }); err != nil {
			return err
		}
	}
	return nil
}

func (c *Client) onState(p []byte, retained bool) {
	s, err := parseState(p)
	if err != nil {
		c.log.Warn("auto-op /state not JSON", "err", err)
		return
	}
	now := c.clk.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.st, c.haveState, c.stateAt = s, true, now
	if !retained {
		c.liveAt = now
	}
}

func (c *Client) onBeat(p []byte, _ bool) {
	var b Beat
	if err := json.Unmarshal(p, &b); err != nil {
		return
	}
	now := c.clk.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.beat, c.haveBeat, c.beatAt, c.liveAt = b, true, now, now
}

func (c *Client) onStatus(p []byte, _ bool) {
	now := c.clk.Now()
	s := strings.TrimSpace(string(p))
	c.mu.Lock()
	defer c.mu.Unlock()
	if s != c.status {
		c.statusAt = now
	}
	c.status = s
}

func (c *Client) onMeta(p []byte, _ bool) {
	var m Meta
	if err := json.Unmarshal(p, &m); err != nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.meta, c.haveMeta = m, true
}

// Snap is a copy of what the client knows.
type Snap struct {
	State     State
	HaveState bool
	StateAt   time.Time // local time the latest /state arrived
	Status    string    // "online", "offline" or "" before any /status
	StatusAt  time.Time
	Beat      Beat
	HaveBeat  bool
	BeatAt    time.Time // local time of the latest /beat
	LiveAt    time.Time // local time of the latest /beat or live /state
	Meta      Meta
	HaveMeta  bool
	Connected bool // broker link
}

// Snapshot copies the current knowledge.
func (c *Client) Snapshot() Snap {
	c.mu.Lock()
	defer c.mu.Unlock()
	return Snap{State: c.st, HaveState: c.haveState, StateAt: c.stateAt, Status: c.status, StatusAt: c.statusAt,
		Beat: c.beat, HaveBeat: c.haveBeat, BeatAt: c.beatAt, LiveAt: c.liveAt,
		Meta: c.meta, HaveMeta: c.haveMeta, Connected: c.tr.Connected()}
}

// silentAfter is the silence after which 75auto counts as unreachable: it beats
// every 2 s while a session runs.
const silentAfter = 8 * time.Second

// DownFor is how long 75auto has been unreachable at now: its /status says offline,
// or neither a /beat nor a live /state came for silentAfter. 0 while it is alive.
func (s Snap) DownFor(now time.Time) time.Duration {
	var d time.Duration
	if s.Status == "offline" {
		d = now.Sub(s.StatusAt)
	}
	if !s.LiveAt.IsZero() {
		if quiet := now.Sub(s.LiveAt); quiet > silentAfter {
			d = max(d, quiet)
		}
	}
	return d
}

// Sent returns the commands published so far.
func (c *Client) Sent() []Sent {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]Sent(nil), c.sent...)
}

func (c *Client) answer(id string) (CmdResult, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if r := c.st.Remote.LastCmd; r != nil && r.CmdID == id {
		return *r, true
	}
	return CmdResult{}, false
}

// Send signs and publishes one command and waits for its answer: remote.last_cmd
// with the same cmd_id. It sends one command at a time. A refusal gives a
// *RefusedError (the result is returned too), no answer within AnswerTimeout gives
// ErrNoAnswer. Only the actions of the allowlist are sent.
func (c *Client) Send(ctx context.Context, action string, value any) (CmdResult, error) {
	if !allowed[action] {
		return CmdResult{}, &NotAllowedError{Action: action}
	}
	if len(c.key) == 0 {
		return CmdResult{}, ErrNoKey
	}
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	id := NewCmdID()
	now := c.clk.Now()
	payload, err := Marshal(c.key, action, value, now, id)
	if err != nil {
		return CmdResult{}, err
	}
	raw, _ := compactValue(value)
	if err := c.tr.Publish(ctx, c.prefix+"/cmd", payload); err != nil {
		return CmdResult{}, &PublishError{Action: action, Err: err}
	}
	c.mu.Lock()
	c.sent = append(c.sent, Sent{Action: action, Value: raw, ID: id, At: now})
	c.mu.Unlock()
	deadline := now.Add(AnswerTimeout)
	for {
		if r, ok := c.answer(id); ok {
			if r.Result == ResultAccepted {
				return r, nil
			}
			return r, &RefusedError{Action: action, Reason: r.Reason}
		}
		if !c.clk.Now().Before(deadline) {
			return CmdResult{}, ErrNoAnswer
		}
		if err := c.clk.Sleep(ctx, 50*time.Millisecond); err != nil {
			return CmdResult{}, err
		}
	}
}

// HasKey reports whether the client can sign commands.
func (c *Client) HasKey() bool { return len(c.key) > 0 }
