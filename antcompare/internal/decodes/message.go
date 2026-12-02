package decodes

import (
	"regexp"
	"strings"
)

// callRE is a plausible amateur callsign: an optional prefix ("PA/"), a base call
// with at least one digit followed by one to four letters, an optional suffix ("/P").
var callRE = regexp.MustCompile(`^([A-Z0-9]{1,4}/)?[A-Z0-9]?[A-Z][A-Z0-9]?[0-9]{1,4}[A-Z]{1,4}(/[A-Z0-9]{1,4})?$`)

// gridRE is a 4-character Maidenhead locator (RR73 is excluded by IsGrid).
var gridRE = regexp.MustCompile(`^[A-R]{2}[0-9]{2}$`)

// reportRE is a signal report, with or without the R of the roger.
var reportRE = regexp.MustCompile(`^R?[+-][0-9]{2}$`)

// cqModRE is a CQ modifier: DX, POTA, NA, EU, TEST, ... or a three-digit frequency.
var cqModRE = regexp.MustCompile(`^([A-Z]{1,4}|[0-9]{3})$`)

// IsCall reports whether s looks like a callsign (not hashed, not a grid, not a
// report).
func IsCall(s string) bool { return callRE.MatchString(s) }

// IsGrid reports whether s is a 4-character locator. RR73 looks like one and is not.
func IsGrid(s string) bool { return s != "RR73" && gridRE.MatchString(s) }

// isHashed is a call that WSJT-X shows in angle brackets (sent as a hash).
func isHashed(s string) bool { return strings.HasPrefix(s, "<") && strings.HasSuffix(s, ">") }

// Parse returns the sender call of a standard FT8/FT4 message and the grid it
// carries ("" when none). It returns "" for the sender when the message is free
// text, telemetry, a hashed sender or anything else it cannot read safely:
//
//	CQ [modifier] CALL [GRID]           -> CALL
//	TO FROM [GRID|report|R+report|RRR|RR73|73] -> FROM
//	TO FROM R GRID                      -> FROM
func Parse(msg string) (sender, grid string) {
	if strings.ContainsAny(msg, ";") { // Fox/Hound multi-messages
		return "", ""
	}
	w := strings.Fields(strings.ToUpper(msg))
	if len(w) == 0 {
		return "", ""
	}
	if w[0] == "CQ" {
		return parseCQ(w[1:])
	}
	if len(w) == 4 && w[2] == "R" && IsGrid(w[3]) { // TO FROM R GRID
		w = []string{w[0], w[1], w[3]}
	}
	if len(w) < 2 || len(w) > 3 || !(IsCall(w[0]) || isHashed(w[0])) || !IsCall(w[1]) {
		return "", ""
	}
	if len(w) == 3 {
		switch x := w[2]; {
		case IsGrid(x):
			grid = x
		case reportRE.MatchString(x), x == "RRR", x == "RR73", x == "73":
		default:
			return "", ""
		}
	}
	return w[1], grid
}

// parseCQ reads the words after CQ.
func parseCQ(w []string) (sender, grid string) {
	if len(w) >= 2 && !IsCall(w[0]) && cqModRE.MatchString(w[0]) {
		w = w[1:]
	}
	if len(w) == 0 || len(w) > 2 || !IsCall(w[0]) {
		return "", ""
	}
	if len(w) == 2 {
		if !IsGrid(w[1]) {
			return "", ""
		}
		grid = w[1]
	}
	return w[0], grid
}
