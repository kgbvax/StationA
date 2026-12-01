package autoop

import "encoding/json"

// The subset of the 75auto documents that antcompare reads.

// Result values of last_cmd.
const (
	ResultAccepted = "accepted"
	ResultRefused  = "refused"
)

// Refusal reasons of 75auto that antcompare reacts to.
const (
	ReasonNotAllowed   = "not allowed"
	ReasonNotSupported = "not supported"
	ReasonNoSession    = "no session"
	ReasonBadValue     = "bad value"
	ReasonBusy         = "busy"
)

// Call-change states.
const (
	CallPending  = "pending"
	CallHalting  = "halting"
	CallSetting  = "setting"
	CallDone     = "done"
	CallDeferred = "deferred"
	CallFailed   = "failed"
)

// Session states.
const (
	SessionNotStarted = "not-started"
	SessionConnecting = "connecting"
	SessionRunning    = "running"
	SessionEnded      = "ended"
)

// CmdResult is remote.last_cmd.
type CmdResult struct {
	CmdID  string `json:"cmd_id"`
	Action string `json:"action"`
	Result string `json:"result"`
	Reason string `json:"reason"`
	AtMs   int64  `json:"at_ms"`
}

// CallChange is station.call_change.
type CallChange struct {
	Call   string `json:"call"`
	Port   string `json:"port"`
	State  string `json:"state"`
	Reason string `json:"reason"`
	AtMs   int64  `json:"at_ms"`
}

// TxLine is one transmitted period.
type TxLine struct {
	PeriodStartMs int64  `json:"period_start_ms"`
	Band          string `json:"band"`
	DF            int64  `json:"df"`
	Text          string `json:"text"`
}

// LogLine is one line of the 75auto action log.
type LogLine struct {
	ID         int64  `json:"id"`
	TimeMs     int64  `json:"time_ms"`
	Rule       string `json:"rule"`
	Action     string `json:"action"`
	Call       string `json:"call"`
	Result     string `json:"result"`
	Cause      string `json:"cause"`
	GateReason string `json:"gate_reason"`
	Reason     string `json:"reason"`
}

// Session is the session part of /state.
type Session struct {
	State    string `json:"state"`
	RuleSet  string `json:"rule_set"`
	Mode     string `json:"mode"`
	EndsAtMs int64  `json:"ends_at_ms"`
}

// Station is the station part of /state.
type Station struct {
	Band         string      `json:"band"`
	TxEnabled    bool        `json:"tx_enabled"`
	Transmitting bool        `json:"transmitting"`
	DeCall       string      `json:"de_call"`
	CanSetCall   bool        `json:"can_set_call"`
	CallChange   *CallChange `json:"call_change"`
}

// Remote is the remote part of /state.
type Remote struct {
	Commands string     `json:"commands"`
	LastCmd  *CmdResult `json:"last_cmd"`
}

// State is the subset of /state antcompare reads.
type State struct {
	TS            string    `json:"ts"`
	Seq           int64     `json:"seq"`
	NowMs         int64     `json:"now_ms"`
	Session       Session   `json:"session"`
	Start         StartInfo `json:"start"`
	Station       Station   `json:"station"`
	PresenceEndMs int64     `json:"presence_end_ms"`
	Latched       bool      `json:"latched"`
	TxLines       []TxLine  `json:"tx_lines"`
	Log           []LogLine `json:"log"`
	Remote        Remote    `json:"remote"`
}

// StartInfo lists the rule sets 75auto offers.
type StartInfo struct {
	RuleSets []string `json:"rule_sets"`
}

// Beat is /beat.
type Beat struct {
	TS           string `json:"ts"`
	StateSeq     int64  `json:"state_seq"`
	NowMs        int64  `json:"now_ms"`
	SlotOffsetMs int64  `json:"slot_offset_ms"`
}

// Meta is the subset of /meta antcompare reads.
type Meta struct {
	Role         string `json:"role"`
	Host         string `json:"host"`
	Capabilities struct {
		Commands string `json:"commands"`
		Signed   bool   `json:"signed"`
	} `json:"capabilities"`
}

func parseState(b []byte) (State, error) {
	var s State
	err := json.Unmarshal(b, &s)
	return s, err
}
