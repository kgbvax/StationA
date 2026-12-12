// SPDX-License-Identifier: AGPL-3.0-or-later

// Package engine is the runtime of the relay. It feeds the 75auto messages
// to the card lifecycle, hands the pushes to a separate sender goroutine,
// keeps the tokens and the card in the state file, and publishes the slot's
// own /state. Every method except the sender runs single-threaded on the
// jobs worker of internal/mqtt.
package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"time"

	schema "codeberg.org/kgbvax/stationa/shared/schema"

	"autopush/internal/apns"
	"autopush/internal/config"
	"autopush/internal/mqtt"
	"autopush/internal/summary"
	"autopush/internal/tokens"
)

// sendQueue bounds the pushes that wait for the sender. A full queue drops
// the push: the next update or keepalive carries newer content.
const sendQueue = 64

// An end that APNs did not take (transport error, 429, 5xx) is sent again
// to the tokens it missed: endRetries times, after endRetryWait that doubles.
const (
	endRetries   = 3
	endRetryWait = 30 * time.Second
)

// Sender sends one push to one token (apns.Client in production).
type Sender interface {
	Send(ctx context.Context, token string, priority int, payload []byte) apns.Result
}

// Saver persists the state file (store.File in production).
type Saver interface {
	Save(v any) error
}

// Persisted is the state file: the card and the tokens.
type Persisted struct {
	Card      summary.Record `json:"card"`
	Tokens    tokens.Store   `json:"tokens"`
	LastStart time.Time      `json:"last_start,omitzero"`
}

// job is one push to a set of tokens.
type job struct {
	kind     summary.Kind
	priority int
	payload  []byte
	tokens   []string
	// tries counts the earlier sends of an end.
	tries int
}

// Engine holds the relay state.
type Engine struct {
	cfg   config.Config
	pub   mqtt.Publisher
	saver Saver
	log   *slog.Logger
	now   func() time.Time
	self  string

	machine   *summary.Machine
	tokens    tokens.Store
	lastStart time.Time
	saved     []byte

	pushReady bool
	jobs      chan job

	// endRetry is an end that waits for its next try at endRetryAt. The
	// update tokens of the ended card live only here.
	endRetry   *job
	endRetryAt time.Time

	lastErr   string
	lastErrAt time.Time
	published []byte
}

// New builds an engine over loaded (nil without a state file). now nil
// means time.Now.
func New(cfg config.Config, pub mqtt.Publisher, saver Saver, loaded *Persisted, log *slog.Logger, now func() time.Time) *Engine {
	if now == nil {
		now = time.Now
	}
	m := cfg.MQTT
	e := &Engine{
		cfg: cfg, pub: pub, saver: saver, log: log, now: now,
		self:      schema.SlotBase(m.Site, m.Station, m.Slot),
		jobs:      make(chan job, sendQueue),
		pushReady: cfg.APNs.KeyFile != "",
	}
	if loaded != nil {
		rec := loaded.Card
		e.machine = summary.NewMachine(&rec)
		e.tokens = loaded.Tokens
		e.lastStart = loaded.LastStart
		e.saved, _ = json.Marshal(e.persisted())
	} else {
		e.machine = summary.NewMachine(nil)
		e.saved, _ = json.Marshal(Persisted{})
	}
	return e
}

// RunSender sends the queued pushes until ctx ends. Each result goes back
// to the jobs worker through do. Without a sender (no APNs key), pushes are
// dropped and a start counts as done, so the card does not retry forever.
func (e *Engine) RunSender(ctx context.Context, s Sender, do func(func())) {
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case j := <-e.jobs:
				if s == nil {
					if j.kind == summary.Start {
						do(func() { e.machine.StartResult(true, e.now()); e.persist() })
					}
					continue
				}
				results := make([]apns.Result, len(j.tokens))
				for i, tok := range j.tokens {
					results[i] = s.Send(ctx, tok, j.priority, j.payload)
				}
				do(func() { e.sent(j, results) })
			}
		}
	}()
}

// AutoOpStatus takes the 75auto /status payload.
func (e *Engine) AutoOpStatus(p []byte) {
	e.handle(e.machine.Status(string(p) == "online", e.now()))
}

// AutoOpState takes the 75auto /state payload.
func (e *Engine) AutoOpState(p []byte) { e.handle(e.machine.State(p, e.now())) }

// AutoOpBeat takes the 75auto /beat payload.
func (e *Engine) AutoOpBeat(p []byte) { e.handle(e.machine.Beat(p, e.now())) }

// Tick runs once a second: pacing, offline timeout, keepalive, retries.
func (e *Engine) Tick() {
	if j := e.endRetry; j != nil && !e.now().Before(e.endRetryAt) {
		e.endRetry = nil
		e.enqueue(*j)
	}
	e.handle(e.machine.Tick(e.now()))
}

// Upload takes a validated token upload from the phone. New update tokens
// get the current content at the next fresh message: an update decided
// before they arrived reached no card.
func (e *Engine) Upload(u tokens.Upload) {
	e.tokens.Apply(u, e.now())
	if len(u.UpdateTokens) > 0 {
		e.machine.Resync()
	}
	e.persist()
	e.publishState(false)
}

// Republish publishes /meta and the own /state after a (re)connect.
func (e *Engine) Republish() {
	e.publishMeta()
	e.publishState(true)
}

// handle queues the pushes of the actions, in order.
func (e *Engine) handle(actions []summary.Action) {
	for _, a := range actions {
		e.queue(a)
	}
	e.persist()
	e.publishState(false)
}

func (e *Engine) queue(a summary.Action) {
	now := e.now()
	var (
		payload []byte
		err     error
		toks    []string
	)
	content := withUpdated(a.Content, now)
	switch a.Kind {
	case summary.Start:
		toks = e.tokens.StartTokens()
		e.lastStart = now
		if len(toks) == 0 {
			e.log.Warn("card start: no push-to-start token; retrying later")
			e.machine.StartResult(false, now)
			return
		}
		payload, err = apns.StartPayload(now, content, a.StaleAt,
			map[string]string{"station": a.Station}, "75AUTO", startBody(a.Content))
	case summary.Update:
		toks = e.tokens.UpdateTokens()
		if len(toks) == 0 {
			return // no card on the phone that we can reach
		}
		payload, err = apns.UpdatePayload(now, content, a.StaleAt)
	case summary.End:
		toks = e.tokens.UpdateTokens()
		e.tokens.ClearUpdateTokens()
		e.endRetry = nil
		if len(toks) == 0 {
			return
		}
		payload, err = apns.EndPayload(now, content, a.DismissAt)
	}
	if err != nil {
		e.log.Error("card payload", "kind", a.Kind, "err", err)
		e.setErr("payload: " + err.Error())
		if a.Kind == summary.Start {
			e.machine.StartResult(false, now)
		}
		return
	}
	e.enqueue(job{kind: a.Kind, priority: a.Priority, payload: payload, tokens: toks})
}

// enqueue hands a job to the sender without waiting.
func (e *Engine) enqueue(j job) {
	select {
	case e.jobs <- j:
		e.log.Debug("card push queued", "kind", j.kind, "priority", j.priority, "tokens", len(j.tokens))
	default:
		e.log.Warn("card push dropped: sender queue full", "kind", j.kind)
		if j.kind == summary.Start {
			e.machine.StartResult(false, e.now())
		}
	}
}

// sent takes the results of one job on the jobs worker.
func (e *Engine) sent(j job, results []apns.Result) {
	ok := false
	var retry []string
	for i, r := range results {
		switch r.Outcome {
		case apns.OK:
			ok = true
		case apns.TokenGone:
			e.tokens.RemoveToken(j.tokens[i])
			e.log.Warn("push token gone", "kind", j.kind, "status", r.Status, "reason", r.Reason,
				"environment", e.cfg.APNs.Environment)
			e.setErr(r.Reason)
		case apns.Backoff:
			retry = append(retry, j.tokens[i])
			e.log.Warn("push deferred", "kind", j.kind, "status", r.Status, "reason", r.Reason, "err", r.Err)
			e.setErr(errText(r))
		case apns.Drop:
			e.log.Warn("push dropped", "kind", j.kind, "status", r.Status, "reason", r.Reason, "err", r.Err)
			e.setErr(errText(r))
		}
	}
	if j.kind == summary.Start {
		// Only a start that reached APNs costs iOS budget; anything else
		// is retried with the backoff of the lifecycle.
		e.machine.StartResult(ok, e.now())
		if !ok && len(retry) == 0 {
			e.log.Warn("card start refused for every token; retrying later")
		}
	}
	if j.kind == summary.Update && !ok && len(retry) > 0 {
		e.machine.Resync() // the card missed this content
	}
	if j.kind == summary.End && len(retry) > 0 && j.tries < endRetries {
		e.endRetry = &job{kind: j.kind, priority: j.priority, payload: j.payload, tokens: retry, tries: j.tries + 1}
		e.endRetryAt = e.now().Add(endRetryWait << j.tries)
	}
	e.persist()
	e.publishState(false)
}

func (e *Engine) setErr(s string) {
	e.lastErr, e.lastErrAt = s, e.now()
}

func errText(r apns.Result) string {
	if r.Reason != "" {
		return r.Reason
	}
	if r.Err != nil {
		return r.Err.Error()
	}
	return ""
}

func withUpdated(c summary.Content, now time.Time) summary.Content {
	c.Updated = now.Unix()
	return c
}

func startBody(c summary.Content) string {
	if c.Band != "" {
		return "Session " + c.State + " on " + c.Band
	}
	return "Session " + c.State
}

func (e *Engine) persisted() Persisted {
	return Persisted{Card: e.machine.Record(), Tokens: e.tokens, LastStart: e.lastStart}
}

// persist writes the state file when the card or the tokens changed.
func (e *Engine) persist() {
	p := e.persisted()
	b, err := json.Marshal(p)
	if err == nil && bytes.Equal(b, e.saved) {
		return
	}
	if err := e.saver.Save(p); err != nil {
		e.log.Error("state file not written", "err", err)
		return
	}
	e.saved = b
}

// slotState is the own /state of the slot.
type slotState struct {
	TS            string `json:"ts"`
	Card          string `json:"card"`
	CardStartedMs int64  `json:"card_started_ms"`
	LastStartMs   int64  `json:"last_start_ms"`
	Devices       int    `json:"devices"`
	StartTokens   int    `json:"start_tokens"`
	UpdateTokens  int    `json:"update_tokens"`
	Environment   string `json:"environment"`
	PushReady     bool   `json:"push_ready"`
	LastError     string `json:"last_error"`
	LastErrorMs   int64  `json:"last_error_ms"`
}

func ms(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func (e *Engine) slotState() slotState {
	rec := e.machine.Record()
	card := "none"
	switch {
	case rec.Active && rec.Offline:
		card = "offline"
	case rec.Active:
		card = "active"
	}
	d, s, u := e.tokens.Counts()
	return slotState{
		Card: card, CardStartedMs: ms(rec.Started), LastStartMs: ms(e.lastStart),
		Devices: d, StartTokens: s, UpdateTokens: u,
		Environment: e.cfg.APNs.Environment, PushReady: e.pushReady,
		LastError: e.lastErr, LastErrorMs: ms(e.lastErrAt),
	}
}

// publishState publishes the own /state on a change, or always with force.
// The time stamp ts alone is no change.
func (e *Engine) publishState(force bool) {
	st := e.slotState()
	b, err := json.Marshal(st)
	if err != nil {
		return
	}
	if !force && bytes.Equal(b, e.published) {
		return
	}
	st.TS = e.now().UTC().Format(time.RFC3339)
	out, err := json.Marshal(st)
	if err != nil {
		return
	}
	if err := e.pub.Publish(e.self+"/state", 1, true, out); err != nil {
		e.log.Debug("state not published", "err", err)
		return
	}
	e.published = b
}

func (e *Engine) publishMeta() {
	meta := map[string]any{
		"schema":   "1.0",
		"role":     "push-relay",
		"link":     "none",
		"location": e.cfg.Location,
		"host":     e.cfg.Host,
		"capabilities": map[string]any{
			"reads":       []string{e.cfg.Source.AutoOp},
			"push":        "apns-liveactivity",
			"environment": e.cfg.APNs.Environment,
			"push_ready":  e.pushReady,
		},
	}
	b, err := json.Marshal(meta)
	if err != nil {
		e.log.Error("marshal meta", "err", err)
		return
	}
	if err := e.pub.Publish(e.self+"/meta", 1, true, b); err != nil {
		e.log.Debug("meta not published", "err", err)
	}
}
