// SPDX-License-Identifier: AGPL-3.0-or-later

package summary

import (
	"encoding/json"
	"time"
)

// Timing of the card.
const (
	// offlineAfter is the time without a fresh message after which an active
	// card shows 75auto offline. 75auto sends /beat every 2 s in a session.
	offlineAfter = 10 * time.Second
	// renewAfter is the card age at which the card is ended and, while the
	// session runs, a new one started, before the 8 h limit of iOS.
	renewAfter = 7*time.Hour + 30*time.Minute
	// minUpdateGap is the least time between two ordinary updates.
	minUpdateGap = 10 * time.Second
	// busyGap is the least time between two updates for a busy change alone.
	busyGap = time.Minute
	// keepalive is the longest time without a push while a card is active.
	keepalive = 2 * time.Minute
	// staleAfter sets the stale date of a start or an update.
	staleAfter = 5 * time.Minute
	// dismissAfter keeps an ended card on the lock screen.
	dismissAfter = 15 * time.Minute
	// Start backoff after a retryable failure: first, doubling, at most.
	startBackoff    = 30 * time.Second
	startBackoffMax = 5 * time.Minute
)

// Kind is the kind of an action.
type Kind int

// Kinds of actions.
const (
	Start Kind = iota + 1
	Update
	End
)

func (k Kind) String() string {
	switch k {
	case Start:
		return "start"
	case Update:
		return "update"
	case End:
		return "end"
	}
	return "unknown"
}

// Action is one push the engine sends.
type Action struct {
	Kind Kind
	// Priority is the APNs priority, 5 or 10. Starts and ends use 10.
	Priority int
	Content  Content
	// StaleAt is the stale date of a start or an update.
	StaleAt time.Time
	// DismissAt is the dismissal date of an end.
	DismissAt time.Time
	// Station is the static attribute of a start: the call of the station.
	Station string
}

// Record is the card state that survives a relay restart. The engine keeps
// it in its state file as JSON.
type Record struct {
	// Active is true while a card is on record.
	Active bool `json:"active"`
	// Started is the time of the first start push of the card.
	Started time.Time `json:"started,omitzero"`
	// Station is the call in the static attributes of the card.
	Station string `json:"station,omitempty"`
	// StartOK is true once APNs answered a start with 200.
	StartOK bool `json:"start_ok,omitempty"`
	// StartFails counts the retryable failures of the start.
	StartFails int `json:"start_fails,omitempty"`
	// NextStart is the time of the next start attempt after a failure.
	NextStart time.Time `json:"next_start,omitzero"`
	// Last is the last pushed content.
	Last Content `json:"last"`
	// LastPush is the time of the last push.
	LastPush time.Time `json:"last_push,omitzero"`
	// LastBusyPush is the time of the last push that changed busy_pct.
	LastBusyPush time.Time `json:"last_busy_push,omitzero"`
	// Offline is true while the card shows 75auto offline.
	Offline bool `json:"offline,omitempty"`
	// OfflineSince is the time 75auto went dark.
	OfflineSince time.Time `json:"offline_since,omitzero"`
}

// Machine decides the pushes of the card from the received 75auto messages.
// Call it from one goroutine. Every method takes the time of receipt or the
// current time on the clock of the relay; the times inside the 75auto
// messages are never used.
type Machine struct {
	rec Record

	view     View
	haveView bool
	// lastSeq is the seq of the last parsed /state; a /state is fresh when
	// its seq differs.
	lastSeq int64
	// lastFresh is the receive time of the last fresh message.
	lastFresh time.Time
	// firstSeen is the time of the first call; it stands in for lastFresh
	// after a restart, before any fresh message.
	firstSeen time.Time
	// statusOffline is true after /status offline until a fresh message.
	statusOffline bool
	// startPending is true while a start push waits for its result.
	startPending bool
	// resync forces one update at the next fresh message: after a restart
	// with a card on record, or after a push that missed the card.
	resync bool
}

// NewMachine returns a machine that continues the card of rec. A nil or
// inactive record means no card.
func NewMachine(rec *Record) *Machine {
	m := &Machine{}
	if rec != nil && rec.Active {
		m.rec = *rec
		m.resync = true
	}
	return m
}

// Record returns the card state to persist. It changes with every action.
func (m *Machine) Record() Record { return m.rec }

// Status takes the /status payload: online is false for "offline". Offline
// shows on an active card at once.
func (m *Machine) Status(online bool, now time.Time) []Action {
	m.touch(now)
	if online {
		// A retained "online" says nothing about freshness; the /state that
		// 75auto sends at each connect clears an offline card.
		return nil
	}
	m.statusOffline = true
	if !m.rec.Active || m.rec.Offline {
		return nil
	}
	since := m.lastFresh
	if since.IsZero() {
		since = now
	}
	return m.goOffline(since, now)
}

// State takes a /state payload. A malformed document gives no action and
// keeps the last view. A document with the seq of the last one is not
// fresh: it may be a retained copy.
func (m *Machine) State(payload []byte, now time.Time) []Action {
	m.touch(now)
	v, err := ParseState(payload)
	if err != nil {
		return nil
	}
	fresh := m.haveView && v.Seq != m.lastSeq
	m.view, m.haveView, m.lastSeq = v, true, v.Seq
	if !fresh {
		return nil
	}
	return m.fresh(now)
}

// Beat takes a /beat payload. Any well-formed beat makes the data fresh.
func (m *Machine) Beat(payload []byte, now time.Time) []Action {
	m.touch(now)
	var b struct {
		StateSeq *int64 `json:"state_seq"`
	}
	if err := json.Unmarshal(payload, &b); err != nil || b.StateSeq == nil {
		return nil
	}
	return m.fresh(now)
}

// StartResult takes the result of the last start push: ok is true when
// APNs answered 200 for at least one token, false after a transport error,
// 429, or 5xx. After a failure, Tick sends the start again after a backoff
// of 30 s that doubles up to 5 min. After a 200, the start is never sent
// again.
func (m *Machine) StartResult(ok bool, now time.Time) {
	m.touch(now)
	m.startPending = false
	if !m.rec.Active || m.rec.StartOK {
		return
	}
	if ok {
		m.rec.StartOK, m.rec.StartFails, m.rec.NextStart = true, 0, time.Time{}
		return
	}
	m.rec.StartFails++
	wait := startBackoff
	for i := 1; i < m.rec.StartFails && wait < startBackoffMax; i++ {
		wait *= 2
	}
	m.rec.NextStart = now.Add(min(wait, startBackoffMax))
}

// Resync makes the next fresh message push the current content to an
// active card, also when nothing changed: the card missed the last push.
func (m *Machine) Resync() {
	if m.rec.Active {
		m.resync = true
	}
}

// Tick drives the time rules: offline after silence, renewal, start
// retries, held updates, and the keepalive. The engine calls it about once
// a second.
func (m *Machine) Tick(now time.Time) []Action {
	m.touch(now)
	if !m.rec.Active {
		return nil
	}
	if now.Sub(m.rec.Started) >= renewAfter {
		if m.isFresh(now) && m.haveView && m.view.Open() {
			return m.renew(now)
		}
		return m.end(now)
	}
	if !m.rec.Offline {
		ref := m.lastFresh
		if ref.IsZero() {
			ref = m.firstSeen
		}
		if now.Sub(ref) >= offlineAfter {
			return m.goOffline(ref, now)
		}
	}
	if !m.rec.StartOK && !m.startPending && !now.Before(m.rec.NextStart) {
		return []Action{m.startAction(now)}
	}
	return m.consider(now)
}

func (m *Machine) touch(now time.Time) {
	if m.firstSeen.IsZero() {
		m.firstSeen = now
	}
}

// isFresh reports whether 75auto counts as online for an active card.
func (m *Machine) isFresh(now time.Time) bool {
	return !m.statusOffline && !m.rec.Offline && !m.lastFresh.IsZero() && now.Sub(m.lastFresh) < offlineAfter
}

// fresh handles a fresh message.
func (m *Machine) fresh(now time.Time) []Action {
	m.lastFresh = now
	m.statusOffline = false
	if !m.haveView {
		return nil
	}
	if !m.rec.Active {
		if m.view.Open() {
			return m.start(now)
		}
		return nil
	}
	if !m.view.Open() {
		return m.end(now)
	}
	if now.Sub(m.rec.Started) >= renewAfter {
		return m.renew(now)
	}
	m.rec.Offline, m.rec.OfflineSince = false, time.Time{}
	if m.resync {
		m.resync = false
		return []Action{m.push(now, 5)}
	}
	return m.consider(now)
}

// content is the current content: the view, or the last pushed content
// before any view arrived, with the offline time.
func (m *Machine) content() Content {
	c := m.rec.Last
	if m.haveView {
		c = m.view.Content()
	}
	c.OfflineSince = 0
	if m.rec.Offline {
		c.OfflineSince = m.rec.OfflineSince.Unix()
	}
	c.Updated = 0
	return c
}

// consider compares the current content with the last pushed one and sends
// an update when the pacing allows it.
func (m *Machine) consider(now time.Time) []Action {
	cur, last := m.content(), m.rec.Last
	last.Updated = 0
	urgent := (cur.PendingCall != "" && cur.PendingCall != last.PendingCall) ||
		(cur.State == StateStopped && last.State != StateStopped) ||
		(cur.OfflineSince != 0 && last.OfflineSince == 0)
	if urgent {
		return []Action{m.push(now, 10)}
	}
	sinceLast := now.Sub(m.rec.LastPush)
	busyOnly := cur.BusyPct != last.BusyPct
	other := cur
	other.BusyPct = last.BusyPct
	switch {
	case other != last:
		if sinceLast >= minUpdateGap {
			return []Action{m.push(now, 5)}
		}
	case busyOnly:
		if sinceLast >= minUpdateGap && now.Sub(m.rec.LastBusyPush) >= busyGap {
			return []Action{m.push(now, 5)}
		}
	}
	if sinceLast >= keepalive {
		return []Action{m.push(now, 5)}
	}
	return nil
}

// push records and returns an update of the current content.
func (m *Machine) push(now time.Time, prio int) Action {
	c := m.content()
	c.Updated = now.Unix()
	if c.BusyPct != m.rec.Last.BusyPct {
		m.rec.LastBusyPush = now
	}
	m.rec.Last, m.rec.LastPush = c, now
	return Action{Kind: Update, Priority: prio, Content: c, StaleAt: now.Add(staleAfter)}
}

func (m *Machine) goOffline(since, now time.Time) []Action {
	m.rec.Offline, m.rec.OfflineSince = true, since
	return []Action{m.push(now, 10)}
}

// start puts a new card on record and returns its start.
func (m *Machine) start(now time.Time) []Action {
	m.rec = Record{Active: true, Started: now, Station: m.view.DECall}
	m.resync = false
	return []Action{m.startAction(now)}
}

// startAction returns a start of the card on record with the current
// content.
func (m *Machine) startAction(now time.Time) Action {
	c := m.content()
	c.Updated = now.Unix()
	m.rec.Last, m.rec.LastPush, m.rec.LastBusyPush = c, now, now
	m.startPending = true
	return Action{Kind: Start, Priority: 10, Content: c, StaleAt: now.Add(staleAfter), Station: m.rec.Station}
}

// end ends the card on record and clears the record.
func (m *Machine) end(now time.Time) []Action {
	c := m.content()
	c.State = StateEnded
	c.Updated = now.Unix()
	m.rec = Record{}
	m.startPending, m.resync = false, false
	return []Action{{Kind: End, Priority: 10, Content: c, DismissAt: now.Add(dismissAfter)}}
}

// renew ends the card on record and starts a new one.
func (m *Machine) renew(now time.Time) []Action {
	return append(m.end(now), m.start(now)...)
}
