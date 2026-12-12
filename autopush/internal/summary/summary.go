// SPDX-License-Identifier: AGPL-3.0-or-later

// Package summary turns the messages of the 75auto slot into the content of
// the Live Activity card and into lifecycle decisions: start, update, end.
// It is pure logic: no I/O and no goroutines. The time of receipt comes in
// as an argument, so tests use a fake clock.
package summary

import (
	"encoding/json"
	"errors"
	"unicode/utf8"
)

// Byte limits of the text fields, so an APNs payload stays under 4 KB.
const (
	maxReasonBytes = 160
	maxCallBytes   = 20
)

// Card states.
const (
	StateConnecting = "connecting"
	StateRunning    = "running"
	StateStopped    = "stopped"
	StateEnded      = "ended"
)

// Content is the content state of the card. It holds only JSON numbers and
// strings, so the default Swift decoder reads it. Times are Unix seconds; 0
// means none.
type Content struct {
	// State is connecting, running, stopped (a latched stop while the session
	// connects or runs), or ended.
	State string `json:"state"`
	// Mode is observe, confirm, or auto.
	Mode string `json:"mode"`
	Band string `json:"band"`
	// DXCall is the call of the station 75auto works now.
	DXCall string `json:"dx_call"`
	// Stage is the QSO stage, for example RPT or RR73.
	Stage string `json:"stage"`
	// BusyPct is the occupancy in percent of the periods of the next reply;
	// -1 when unknown.
	BusyPct int `json:"busy_pct"`
	// PresenceEnd is the end of the presence time; the phone counts down to it.
	PresenceEnd int64 `json:"presence_end"`
	// PendingCall is the call of the proposal that waits for Approve or
	// Reject, or empty.
	PendingCall string `json:"pending_call"`
	// StopReason is the reason of a latched stop, or empty.
	StopReason string `json:"stop_reason"`
	// OfflineSince is the time 75auto went dark, or 0 while it is online.
	OfflineSince int64 `json:"offline_since"`
	// Updated is the time of the push.
	Updated int64 `json:"updated"`
}

// View holds the fields of a 75auto /state document that the card needs.
type View struct {
	Seq int64
	// Source is session.source: live or replay.
	Source string
	// SessionState is session.state: not-started, connecting, running, or
	// ended.
	SessionState string
	Mode         string
	Band         string
	DXCall       string
	// DECall is the call the station uses now.
	DECall string
	Stage  string
	// BusyPct is occupied_pct of the congestion entry of the next reply; -1
	// when unknown.
	BusyPct       int
	PresenceEndMs int64
	// PendingCall is the call of the waiting proposal, or empty.
	PendingCall string
	Latched     bool
	StopReason  string
}

// Open reports whether the view shows a live session that connects or runs.
func (v View) Open() bool {
	return v.Source == "live" && sessionOpen(v.SessionState)
}

func sessionOpen(state string) bool {
	return state == StateConnecting || state == StateRunning
}

// Content returns the card content of the view, with OfflineSince and
// Updated left at 0.
func (v View) Content() Content {
	c := Content{
		Mode:        v.Mode,
		Band:        v.Band,
		DXCall:      v.DXCall,
		Stage:       v.Stage,
		BusyPct:     v.BusyPct,
		PendingCall: v.PendingCall,
	}
	if v.PresenceEndMs > 0 {
		c.PresenceEnd = v.PresenceEndMs / 1000
	}
	switch {
	case !sessionOpen(v.SessionState):
		c.State = StateEnded
	case v.Latched:
		c.State = StateStopped
		c.StopReason = v.StopReason
	default:
		c.State = v.SessionState
	}
	return c
}

// stateDoc is the part of the /state document that the card reads. The
// typed fields make json.Unmarshal refuse a document with a wrong type.
type stateDoc struct {
	Seq     *int64 `json:"seq"`
	Session *struct {
		State  string `json:"state"`
		Mode   string `json:"mode"`
		Source string `json:"source"`
	} `json:"session"`
	Station *struct {
		Band       string `json:"band"`
		DXCall     string `json:"dx_call"`
		DECall     string `json:"de_call"`
		QSOStage   string `json:"qso_stage"`
		Congestion []struct {
			Next        bool `json:"next"`
			OccupiedPct *int `json:"occupied_pct"`
		} `json:"congestion"`
	} `json:"station"`
	PresenceEndMs int64 `json:"presence_end_ms"`
	Pending       *struct {
		Call string `json:"call"`
	} `json:"pending"`
	Latched    bool   `json:"latched"`
	StopReason string `json:"stop_reason"`
}

// ParseState parses a /state document. A document that is not JSON, has a
// field of the wrong type, or lacks seq or the session object gives an
// error; the caller then keeps its last view. Missing optional fields are
// zero values. Calls and the stop reason are cut to their byte limits.
func ParseState(b []byte) (View, error) {
	var d stateDoc
	if err := json.Unmarshal(b, &d); err != nil {
		return View{}, err
	}
	if d.Seq == nil {
		return View{}, errors.New("state: no seq")
	}
	if d.Session == nil {
		return View{}, errors.New("state: no session")
	}
	v := View{
		Seq:           *d.Seq,
		Source:        d.Session.Source,
		SessionState:  d.Session.State,
		Mode:          d.Session.Mode,
		BusyPct:       -1,
		PresenceEndMs: d.PresenceEndMs,
		Latched:       d.Latched,
		StopReason:    cut(d.StopReason, maxReasonBytes),
	}
	if s := d.Station; s != nil {
		v.Band = s.Band
		v.DXCall = cut(s.DXCall, maxCallBytes)
		v.DECall = cut(s.DECall, maxCallBytes)
		v.Stage = s.QSOStage
		for _, c := range s.Congestion {
			if c.Next && c.OccupiedPct != nil {
				v.BusyPct = *c.OccupiedPct
				break
			}
		}
	}
	if d.Pending != nil {
		v.PendingCall = cut(d.Pending.Call, maxCallBytes)
	}
	return v, nil
}

// cut shortens s to at most n bytes, at the start of a rune.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
