package flexradio

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// SmartSDR status/reply framing.
//
// The TCP API uses newline-delimited ASCII. Outgoing commands look like
//
//	C<handle>|<command> <args...>
//
// Replies are either responses
//
//	R<handle>|<seq>|<OK|error>
//
// or asynchronous status messages
//
//	S<handle>|<topic> <key=value> <key=value> ...
//
// All flexbridge cares about are status (S|) messages and the R| ack to
// the version handshake. This file parses the status payloads into typed
// events; framing (splitting C|R|S lines) lives in client.go.

// FrameKind classifies a parsed TCP line.
type FrameKind int

const (
	FrameUnknown FrameKind = iota
	FrameReply             // R<handle>|...
	FrameStatus            // S<handle>|...
	FrameCommand           // C<handle>|... (echoed; ignored)
)

// Frame is a parsed top-level line.
type Frame struct {
	Kind   FrameKind
	Handle string // the leading C/R/S prefix content (e.g. "0") - mostly unused
	// For FrameReply: the sequence number and body ("0|OK" etc).
	Seq  string
	Body string
	// For FrameStatus: the topic (e.g. "slice", "interlock", "atu") and
	// the remainder (e.g. "0 0 freq=...").
	Topic     string
	TopicArgs string // text between the topic and the first key=value
	Fields    map[string]string
	// RawBody is the full status body after the topic word (topicArgs + fields,
	// unparsed). Some status lines carry values with embedded spaces that the
	// space-splitting ParseStatusFields cannot preserve (notably the `profile
	// mic list=A^B C^D` line, where profile names contain spaces delimited by
	// carets); callers that need those values parse RawBody by hand.
	RawBody string
}

// ParseFrame splits one complete newline-delimited line into a Frame.
// It does NOT parse the status key=value payload (that's ParseStatusFields);
// for non-status frames Fields is nil.
func ParseFrame(line string) (Frame, error) {
	line = strings.TrimRight(line, "\r\n")
	if line == "" {
		return Frame{}, errors.New("flexradio: empty frame")
	}
	f := Frame{Kind: FrameUnknown}
	switch line[0] {
	case 'R':
		f.Kind = FrameReply
	case 'S':
		f.Kind = FrameStatus
	case 'C':
		f.Kind = FrameCommand
	default:
		return f, fmt.Errorf("flexradio: unrecognized frame prefix %q", line[0])
	}
	rest := line[1:]
	if idx := strings.IndexByte(rest, '|'); idx >= 0 {
		f.Handle = rest[:idx]
		rest = rest[idx+1:]
	} else {
		f.Handle = rest
		rest = ""
	}

	if f.Kind == FrameStatus {
		// rest = "<topic> <topic-args> <key=value> ..."
		topic, topicRest := splitFirstWord(rest)
		f.Topic = topic
		f.Fields = ParseStatusFields(topicRest)
		// topicArgs = leading words before the first key=value token
		f.TopicArgs = extractTopicArgs(topicRest)
		f.RawBody = topicRest
	} else {
		f.Body = rest
	}
	return f, nil
}

// splitFirstWord splits s into its first whitespace-delimited word and the
// remainder (trimmed). If there is no whitespace, the whole string is the
// first word and the remainder is empty.
func splitFirstWord(s string) (string, string) {
	s = strings.TrimLeft(s, " ")
	i := strings.IndexByte(s, ' ')
	if i < 0 {
		return s, ""
	}
	return s[:i], strings.TrimLeft(s[i+1:], " ")
}

// extractTopicArgs returns the leading words of s that are NOT key=value
// tokens. For "0 0 freq=14.100.000" that's "0 0".
func extractTopicArgs(s string) string {
	var args []string
	for _, tok := range strings.Fields(s) {
		if strings.Contains(tok, "=") {
			break
		}
		args = append(args, tok)
	}
	return strings.Join(args, " ")
}

// ParseStatusFields parses the trailing key=value tokens of a status line
// into a map. Tokens without '=' are ignored. Quoted substrings that contain
// spaces are kept as a single token (see tokenizeQuoted); the surrounding
// double quotes are NOT stripped here, so a value like name="Default Proset HC6"
// round-trips through bridge.fieldsString and re-parsing intact. Callers that
// want the bare name trim the quotes themselves (e.g. ParseProfile).
func ParseStatusFields(s string) map[string]string {
	out := make(map[string]string)
	for _, tok := range tokenizeQuoted(s) {
		eq := strings.IndexByte(tok, '=')
		if eq <= 0 {
			continue
		}
		out[tok[:eq]] = tok[eq+1:]
	}
	return out
}

// tokenizeQuoted splits s on whitespace but keeps double-quoted substrings
// (which may contain spaces) as a single token, retaining the surrounding
// quotes in the returned token. This is what lets a quoted profile name such
// as name="Default ProSet HC6" survive ParseStatusFields and the bridge's
// fieldsString round-trip. Unbalanced quotes are tolerated (the rest of the
// string becomes one token), which matches the loose parsing the rest of the
// parser already applies.
func tokenizeQuoted(s string) []string {
	var toks []string
	var cur strings.Builder
	inQuote := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"':
			inQuote = !inQuote
			cur.WriteByte(c)
		case c == ' ' && !inQuote:
			if cur.Len() > 0 {
				toks = append(toks, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteByte(c)
		}
	}
	if cur.Len() > 0 {
		toks = append(toks, cur.String())
	}
	return toks
}

// SliceStatus holds the per-slice fields flexbridge publishes. Populated
// from "slice" status lines.
type SliceStatus struct {
	Index      int      // first topic arg (slice list index)
	RcvrIndex  int      // second topic arg (receiver/panadapter index, may be absent)
	Letter     string   // index_letter=<A|B|...> — the slice letter SmartSDR shows (CAT's VFO A/B); "" if never reported
	PanHandle  string   // pan=<handle> the slice is on (hex pan stream id, e.g. "0x40000000"); "" if absent
	FreqHz     int64    // frequency in Hz (parsed from RF_frequency in MHz or freq)
	Mode       string   // USB, LSB, CW, ...
	Active     bool     // active=1
	TX         bool     // tx=1
	AGCMode    string   // agc_mode / agc
	FilterLow  int      // filter_lo (Hz)
	FilterHigh int      // filter_hi (Hz)
	RxAnt      string   // rxant=<ANT1|ANT2|RX_A|XVTA…> — the slice's receive antenna port; "" if never reported
	AntList    []string // ant_list=<comma list> — receive ports the slice may select; nil if never reported
	// ClientHandle is client_handle=<hex>: the SmartSDR GUI client that owns the
	// slice (normalized by NormalizeClientHandle); "" if absent.
	ClientHandle string
	NB           DSPSetting // nb=<0|1> nb_level=<0..100> — noise blanker
	NR           DSPSetting // nr=<0|1> nr_level=<0..100> — noise reduction
}

// DSPSetting is one on/off slice function with a level (NB, NR). The radio may
// report the switch and the level in separate frames, so each has its own
// known flag; a value that was never reported stays unknown.
type DSPSetting struct {
	OnKnown    bool
	On         bool
	LevelKnown bool
	Level      int // 0-100
}

// merge applies the <key>= and <key>_level= fields of a slice frame. An absent
// or malformed field keeps the previous value.
func (d *DSPSetting) merge(f map[string]string, key string) {
	switch f[key] {
	case "1":
		d.OnKnown, d.On = true, true
	case "0":
		d.OnKnown, d.On = true, false
	}
	if n, err := strconv.Atoi(f[key+"_level"]); err == nil && n >= 0 && n <= 100 {
		d.LevelKnown, d.Level = true, n
	}
}

// ParseSlice parses an "S|slice ..." status line body into a SliceStatus.
//
// Firmware field names (SmartSDR v3/v4):
//   - RF_frequency=<MHz float>  (e.g. "3.800000") -- the live VFO frequency
//   - freq=<dotted Hz>          (legacy/older firmware, e.g. "14.100.000")
//   - agc_mode=<mode>           (med, fast, slow, off; older fw used "agc")
//   - mode, active, tx, filter_lo, filter_hi
//
// We accept both naming conventions.
// ParseSlice parses a (possibly partial) SmartSDR slice status update and
// merges it onto prev. SmartSDR sends incremental updates — only changed
// fields appear — so callers should pass the currently stored SliceStatus as
// prev; fields absent from the update are carried over unchanged.
// When prev is omitted (e.g. in tests for a full update), a zero value is used.
//
// A malformed RF_frequency/freq token is non-fatal: the freq field is skipped
// (prev FreqHz is carried over) and the rest of the frame is still applied.
// Bailing on one bad field would also drop legitimate mode/tx/filter changes
// in the same incremental update and leave them stale. The returned error is
// therefore currently always nil; it is retained for future frame-level errors.
func ParseSlice(topicArgs, fieldsStr string, prev ...SliceStatus) (SliceStatus, error) {
	f := ParseStatusFields(fieldsStr)
	args := strings.Fields(topicArgs)
	var s SliceStatus
	if len(prev) > 0 {
		s = prev[0]
	}
	if len(args) > 0 {
		s.Index, _ = strconv.Atoi(args[0])
	}
	if len(args) > 1 {
		s.RcvrIndex, _ = strconv.Atoi(args[1])
	}
	// Panadapter the slice is on. SmartSDR carries this as a `pan=<handle>`
	// field (the hex pan stream id, e.g. "0x40000000"). The exact field name is
	// confirmed live; until then this is best-effort and the bridge falls back to
	// the single/lowest tracked pan when PanHandle is empty (single-pan station).
	if v, ok := f["pan"]; ok {
		s.PanHandle = v
	}
	// Slice letter (A, B, …): what SmartSDR labels the slice and what CAT maps
	// VFO A/B to. The bridge's split detection takes slice A as the RX
	// reference (bridge.resolveRxSlice).
	if v, ok := f["index_letter"]; ok {
		s.Letter = strings.ToUpper(strings.TrimSpace(v))
	}
	// Receive antenna port and the ports this slice may select. ant_list is a
	// comma list without spaces (e.g. "ANT1,ANT2,RX_A,XVTA"); tx_ant_list is a
	// different key and is not read here.
	if v, ok := f["rxant"]; ok {
		s.RxAnt = strings.ToUpper(strings.TrimSpace(v))
	}
	if v, ok := f["ant_list"]; ok {
		s.AntList = nil
		for _, a := range strings.Split(v, ",") {
			if a = strings.ToUpper(strings.TrimSpace(a)); a != "" {
				s.AntList = append(s.AntList, a)
			}
		}
	}
	if v, ok := f["client_handle"]; ok {
		s.ClientHandle = NormalizeClientHandle(v)
	}
	// Frequency: prefer RF_frequency (MHz float); fall back to legacy freq.
	// SmartSDR sends incremental slice updates — only changed fields appear —
	// so a malformed freq value must NOT drop the whole frame: doing so would
	// also discard legitimate mode/tx/filter changes carried in the same update
	// and leave them stale until the next frame that happens to include them.
	// On a bad freq token we skip the freq update (prev FreqHz is carried over)
	// and continue processing the rest of the frame. Only frame-level
	// uninterpretability would warrant bailing; a single bad field does not.
	if v, ok := f["RF_frequency"]; ok {
		mhz, err := strconv.ParseFloat(v, 64)
		if err == nil {
			// math.Round, not truncation: int64(mhz*1e6) truncates toward zero
			// and publishes ~1.2% of 10-Hz-step frequencies 1 Hz low (e.g.
			// RF_frequency=2.000040 -> 2000039 instead of 2000040), because the
			// double product lands just below the integer. Rounding fixes it.
			s.FreqHz = int64(math.Round(mhz * 1e6))
		}
	} else if v, ok := f["freq"]; ok {
		if hz, err := parseFlexFreq(v); err == nil {
			s.FreqHz = hz
		}
	}
	if v, ok := f["mode"]; ok {
		s.Mode = v
	}
	// AGC mode: newer firmware uses agc_mode, older used agc.
	if v, ok := f["agc_mode"]; ok {
		s.AGCMode = v
	} else if v, ok := f["agc"]; ok {
		s.AGCMode = v
	}
	if v, ok := f["active"]; ok {
		s.Active = v == "1"
	}
	if v, ok := f["tx"]; ok {
		s.TX = v == "1"
	}
	if v, err := strconv.Atoi(f["filter_lo"]); err == nil {
		s.FilterLow = v
	}
	if v, err := strconv.Atoi(f["filter_hi"]); err == nil {
		s.FilterHigh = v
	}
	s.NB.merge(f, "nb")
	s.NR.merge(f, "nr")
	return s, nil
}

// PanStatus holds the per-panadapter fields flexbridge needs to drive band
// changes. Populated from "display pan" status lines (subscribed via
// `sub pan all`); the SmartSDR panadapter status topic is the two-word
// "display pan", so the frame arrives as Topic="display", TopicArgs="pan <stream_id>".
type PanStatus struct {
	Handle   string // pan stream id (hex, e.g. "0x40000000"); the topic arg after "pan"
	Band     int    // band=<wavelength-in-meters>; 0 if absent (pan status carries center, not band)
	CenterHz int64  // center=<MHz> → Hz; 0 if absent
	// ClientHandle is client_handle=<hex>: the SmartSDR GUI client that owns the
	// panadapter (normalized by NormalizeClientHandle); "" if absent.
	ClientHandle string
}

// ParsePan parses a "display pan" status line body into a PanStatus. The pan
// stream id (handle) is the topic arg following the literal "pan" word and is
// kept as a raw hex string — `display pan s <handle> band=N` takes it verbatim.
// Panadapter status carries `center` (MHz), not `band`; band is best-effort
// (0 when absent). topicArgs is the frame's TopicArgs ("pan <stream_id> ...").
//
// Pan status is incremental like slice status (only changed fields appear), so
// callers pass the stored PanStatus as prev; absent fields — notably
// client_handle, which the radio sends in the first full frame only — are
// carried over.
func ParsePan(topicArgs, fieldsStr string, prev ...PanStatus) PanStatus {
	f := ParseStatusFields(fieldsStr)
	args := strings.Fields(topicArgs)
	var p PanStatus
	if len(prev) > 0 {
		p = prev[0]
	}
	// TopicArgs = "pan <stream_id> [removed]"; the handle follows "pan".
	// A bare "pan" with no stream id (a malformed/empty pan frame) yields no handle.
	if len(args) >= 2 && args[0] == "pan" {
		p.Handle = args[1]
	} else if len(args) > 0 && args[0] != "pan" {
		p.Handle = args[0] // defensive: caller passed just the handle
	}
	if v, ok := f["band"]; ok {
		if n, err := strconv.Atoi(v); err == nil {
			p.Band = n
		}
	}
	if v, ok := f["center"]; ok {
		if mhz, err := strconv.ParseFloat(v, 64); err == nil {
			p.CenterHz = int64(math.Round(mhz * 1e6))
		}
	}
	if v, ok := f["client_handle"]; ok {
		p.ClientHandle = NormalizeClientHandle(v)
	}
	return p
}

// ClientStatus is one SmartSDR client connected to the radio, from "client"
// status frames (subscribed via `sub client all`). Format (per FlexLib;
// SmartSDR v3/v4):
//
//	S0|client 0x5A1C3F2B connected local_ptt=1 client_id=<uuid> program=SmartSDR-Win station=BWPC
//	S0|client 0x5A1C3F2B disconnected forced=0 wan_validation_failed=0 duplicate_client_id=0
//
// GUI clients (SmartSDR for Windows, Maestro, SmartSDR for Mac) own the
// panadapters and slices; their pan/slice status carries the same handle in
// client_handle=. Non-GUI clients such as flexbridge itself own none.
type ClientStatus struct {
	Handle    string // client handle, normalized (NormalizeClientHandle)
	Connected bool   // false for a "disconnected" frame
	Program   string // program=, e.g. "SmartSDR-Win", "SmartSDR-Maestro"
	Station   string // station= (the GUI's station name; 0x7f decoded to space)
	ClientID  string // client_id= (GUI client UUID)
	LocalPTT  bool   // local_ptt=1
}

// ParseClient parses a "client" status frame body (topicArgs = "<handle>
// connected|disconnected", fieldsStr = the key=value tail) and merges it onto
// prev like ParseSlice: absent fields are carried over. SmartSDR encodes spaces
// in the station name as 0x7f; they are decoded here. ok=false when the frame
// carries no client handle.
func ParseClient(topicArgs, fieldsStr string, prev ...ClientStatus) (ClientStatus, bool) {
	args := strings.Fields(topicArgs)
	if len(args) == 0 {
		return ClientStatus{}, false
	}
	var c ClientStatus
	if len(prev) > 0 {
		c = prev[0]
	}
	c.Handle = NormalizeClientHandle(args[0])
	if c.Handle == "" {
		return ClientStatus{}, false
	}
	c.Connected = true
	for _, a := range args[1:] {
		if a == "disconnected" {
			c.Connected = false
		}
	}
	f := ParseStatusFields(fieldsStr)
	if v, ok := f["program"]; ok {
		c.Program = strings.ReplaceAll(v, "\x7f", " ")
	}
	if v, ok := f["station"]; ok {
		c.Station = strings.ReplaceAll(v, "\x7f", " ")
	}
	if v, ok := f["client_id"]; ok {
		c.ClientID = v
	}
	if v, ok := f["local_ptt"]; ok {
		c.LocalPTT = v == "1"
	}
	return c, true
}

// NormalizeClientHandle returns a SmartSDR client handle in one canonical form
// ("0x" + 8 upper-case hex digits) so the handle in a "client" frame and the
// client_handle= field of pan/slice frames compare equal regardless of case or
// zero padding. A value that is not hex is returned trimmed but otherwise
// unchanged; "" stays "".
func NormalizeClientHandle(h string) string {
	h = strings.TrimSpace(h)
	if h == "" {
		return ""
	}
	digits := strings.TrimPrefix(strings.TrimPrefix(h, "0x"), "0X")
	n, err := strconv.ParseUint(digits, 16, 32)
	if err != nil {
		return h
	}
	return fmt.Sprintf("0x%08X", n)
}

// ProfileStatus holds a parsed "profile" status line. SmartSDR does NOT
// broadcast profiles via `sub radio all`; the list/current are obtained by
// sending the one-shot `profile <type> info` command (undocumented, from
// FlexLib; confirmed live on a FLEX-8400, SmartSDR v4.2.20 — see the
// smartsdr-mic-profile-status-topic memory). The radio then emits status
// frames of the form:
//
//	S<h>|profile mic list=Default^Default FHM-1^…^RTTYDefault^
//	S<h>|profile global current=<name>          (mic emits NO current=)
//
// The `list=` value is caret-delimited and profile names contain spaces, so it
// cannot be parsed by the space-splitting ParseStatusFields — ParseProfile
// parses the raw body by hand. The `current=` value is the active profile name
// (a value, not a flag) and may be empty. `importing=`/`exporting=` transfer
// flags ride the same line; flexbridge ignores them. Only `mic` profiles are
// tracked.
//
// Note: SmartSDR does not report an active *mic* profile (mic profiles are
// load-only presets with no "current" pointer, unlike global profiles), so the
// `current=` line never arrives for mic in practice; the bridge tracks the
// active mic name client-side as "last loaded via set_mic_profile". ParseProfile
// still honors `current=` defensively should a firmware revision emit it.
type ProfileStatus struct {
	Type      string   // mic | global | transmit (lowercased); "" if the first word is not a profile type
	IsList    bool     // true when the frame was a list= frame (authoritative full snapshot)
	Names     []string // caret-delimited names from list= (empty entries skipped); nil if !IsList
	IsCurrent bool     // true when the frame was a current= frame
	Current   string   // active profile name from current= (may be "")
}

// ParseProfile parses a "profile" status line body (the Frame.RawBody, i.e. the
// text after the "profile" topic word) into a ProfileStatus. rawBody looks like
// "mic list=Default^Default FHM-1^…" or "global current=". The first word is the
// profile type; the remainder is a single key=value whose value may contain
// spaces (so it is taken verbatim up to end-of-line, not space-split).
func ParseProfile(rawBody string) ProfileStatus {
	typ, rest := splitFirstWord(rawBody)
	var p ProfileStatus
	if isProfileType(typ) {
		p.Type = strings.ToLower(typ)
	} else {
		return p // not a profile-type line we recognize
	}
	eq := strings.IndexByte(rest, '=')
	if eq < 0 {
		return p
	}
	key := strings.TrimSpace(rest[:eq])
	val := strings.TrimSpace(rest[eq+1:])
	switch key {
	case "list":
		p.IsList = true
		for _, name := range strings.Split(val, "^") {
			if name = strings.TrimSpace(name); name != "" {
				p.Names = append(p.Names, name)
			}
		}
	case "current":
		p.IsCurrent = true
		p.Current = val
	}
	return p
}

func isProfileType(s string) bool {
	switch strings.ToLower(s) {
	case "mic", "global", "transmit":
		return true
	}
	return false
}

// parseFlexFreq parses a SmartSDR frequency string like "14.100.000" or
// "0.14100000" or "14100000" into Hz.
func parseFlexFreq(s string) (int64, error) {
	// Strip dot digit grouping, then parse as integer Hz.
	clean := strings.ReplaceAll(s, ".", "")
	if clean == "" {
		return 0, errors.New("empty frequency")
	}
	return strconv.ParseInt(clean, 10, 64)
}

// InterlockState enumerates radio transmit interlock states.
type InterlockState string

const (
	InterlockReceiving    InterlockState = "RECEIVING"
	InterlockTransmitting InterlockState = "TRANSMITTING"
	InterlockReady        InterlockState = "READY"
	InterlockPTT          InterlockState = "PTT_REQUESTED"
	InterlockError        InterlockState = "ERROR"
	InterlockUnknown      InterlockState = "UNKNOWN"
)

// ParseInterlock parses an "S|interlock ..." status body and returns the
// state plus the ready/transmitting booleans we publish.
type InterlockStatus struct {
	State        InterlockState
	Transmitting bool
	Reason       string // cause string, if present
}

// ParseInterlock extracts the interlock state from a status fields map.
func ParseInterlock(fieldsStr string) InterlockStatus {
	f := ParseStatusFields(fieldsStr)
	st := InterlockState(strings.ToUpper(f["state"]))
	if st == "" {
		st = InterlockUnknown
	}
	return InterlockStatus{
		State:        st,
		Transmitting: st == InterlockTransmitting,
		Reason:       f["cause"],
	}
}

// ATUStatus holds the automatic tuner state we publish.
type ATUStatus struct {
	Status string // lowercased FlexLib ATU status: tune_in_progress, tune_successful, tune_bypass, tune_fail, ...
	Active bool
}

// Tuning reports whether the ATU is running a tune cycle. FlexLib names that
// state TUNE_IN_PROGRESS (ParseATU lowercases it).
func (a ATUStatus) Tuning() bool {
	return a.Status == "tune_in_progress"
}

// ParseATU parses an "S|atu ..." status body.
func ParseATU(fieldsStr string) ATUStatus {
	f := ParseStatusFields(fieldsStr)
	st := strings.ToLower(f["status"])
	if st == "" {
		st = "unknown"
	}
	return ATUStatus{
		Status: st,
		Active: f["active"] == "1",
	}
}

// DVKStatus holds the Digital Voice Keyer state parsed from a "dvk" status
// line. SmartSDR v4+ emits (after `sub dvk all`; confirmed live on the
// FLEX-8400, which answers the subscription with one `added` frame per slot):
//
//	S<h>|dvk status=idle|recording|preview|playback|disabled [id=<N>] [enabled=1|0]
//	S<h>|dvk added   id=<N> name="CQ ET" duration=<ms>   (memory library)
//	S<h>|dvk id=<N> name="..." duration=<ms>            (memory renamed/re-recorded)
//	S<h>|dvk deleted id=<N>  |  S<h>|dvk id=<N> deleted  (memory removed)
//
// status= frames carry the playback state (HasStatus); the others describe the
// memory library (HasMemory, with Deleted set for a removal).
type DVKStatus struct {
	Status    string // idle|recording|preview|playback|disabled
	ID        int    // active memory id (status frame) or the memory's id (library frame)
	HasStatus bool   // true when a status= key was present

	HasMemory  bool   // true for a memory-library frame with a valid id
	Deleted    bool   // library frame removes memory ID
	Name       string // memory name, quotes stripped (library add/update only)
	DurationMs int    // recording length in ms; 0 = empty slot
}

// ParseDVK parses an "S|dvk ..." status body (Frame.RawBody: topic-args plus
// key=value fields, unparsed — the trailing "deleted" word of the
// "dvk id=<N> deleted" variant is not a key=value token, so the re-joined
// Fields form would lose it).
func ParseDVK(rawBody string) DVKStatus {
	f := ParseStatusFields(rawBody)
	if st, ok := f["status"]; ok {
		d := DVKStatus{Status: strings.ToLower(st), HasStatus: true}
		if id, err := strconv.Atoi(f["id"]); err == nil {
			d.ID = id
		}
		return d
	}
	id, err := strconv.Atoi(f["id"])
	if err != nil || id <= 0 {
		return DVKStatus{} // no status, no memory id — nothing to track
	}
	d := DVKStatus{ID: id, HasMemory: true}
	for _, w := range strings.Fields(rawBody) {
		if w == "deleted" {
			d.Deleted = true
			return d
		}
	}
	d.Name = decodeDVKName(f["name"])
	d.DurationMs, _ = strconv.Atoi(f["duration"])
	return d
}

// decodeDVKName strips the surrounding quotes from a DVK memory name and maps
// SmartSDR's 0x7F space substitute (used in other unquoted name fields) back
// to a space, defensively.
func decodeDVKName(v string) string {
	v = strings.Trim(v, `"`)
	return strings.TrimSpace(strings.ReplaceAll(v, "\x7f", " "))
}

// TransmitStatus is the power-related subset of a "transmit" status frame
// (flows after `sub tx all`). The radio splits the transmit state over several
// incremental frames — confirmed live on the FLEX-8400 (fw v4.2.20):
//
//	S…|transmit tx_rf_power_changes_allowed=1 tune=0 … max_power_level=100
//	S…|transmit freq=14.213000 rfpower=37 tunepower=10 tx_slice_mode=USB …
//
// so each field carries a presence flag and callers merge only what a frame
// carries. All three are 0–100; on the 100 W FLEX-8400 that is watts.
type TransmitStatus struct {
	RFPower       int  // rfpower= (the RF power slider)
	TunePower     int  // tunepower= (the TUNE carrier power slider)
	MaxPowerLevel int  // max_power_level= (radio-side ceiling)
	TuneOn        bool // tune= (1 while the TUNE carrier is keyed)
	HasRF         bool
	HasTune       bool
	HasMax        bool
	HasTuneOn     bool
}

// ParseTransmit extracts rfpower/tunepower/max_power_level and the TUNE flag
// (tune=0|1) from a "transmit" status frame's fields. Absent or non-numeric
// fields leave their Has* flag false.
func ParseTransmit(fieldsStr string) TransmitStatus {
	f := ParseStatusFields(fieldsStr)
	var ts TransmitStatus
	atoi := func(key string) (int, bool) {
		v, ok := f[key]
		if !ok {
			return 0, false
		}
		n, err := strconv.Atoi(v)
		return n, err == nil
	}
	ts.RFPower, ts.HasRF = atoi("rfpower")
	ts.TunePower, ts.HasTune = atoi("tunepower")
	ts.MaxPowerLevel, ts.HasMax = atoi("max_power_level")
	if v, ok := f["tune"]; ok && (v == "0" || v == "1") {
		ts.TuneOn, ts.HasTuneOn = v == "1", true
	}
	return ts
}

// ParseDrive extracts the transmit drive level from a "radio" status line's
// drive field (0–100). Returns ok=false when absent.
func ParseDrive(fieldsStr string) (int, bool) {
	f := ParseStatusFields(fieldsStr)
	v, ok := f["drive"]
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, false
	}
	return n, true
}

// ParseRadioTuning extracts the tuning flag from a "radio" status line.
// Returns (true, true) when tuning=1 is present, (false, true) when
// tuning=0 is present, and (false, false) when the field is absent.
func ParseRadioTuning(fieldsStr string) (bool, bool) {
	f := ParseStatusFields(fieldsStr)
	v, ok := f["tuning"]
	if !ok {
		return false, false
	}
	return v == "1", true
}

// NormalizeMode maps a SmartSDR firmware mode string to the canonical
// vocabulary used by the station model: cw, usb, lsb, am, fm, data.
// Unknown modes return "" so the caller omits the field — the model forbids
// publishing raw firmware mode strings (band-mode-reference.md).
func NormalizeMode(s string) string {
	switch strings.ToUpper(s) {
	case "USB":
		return "usb"
	case "LSB":
		return "lsb"
	case "CW", "CW-U", "CW-L":
		return "cw"
	case "AM", "SAM":
		return "am"
	case "FM", "NFM", "DFM":
		return "fm"
	case "DIGU", "DIGL", "DATA-U", "DATA-L",
		"FDV", "FDVU", "FDVL",
		"RTTY-U", "RTTY-L",
		"PKTUSB", "PKTLSB",
		"DSTR":
		return "data"
	default:
		return ""
	}
}
