// Package aziloop speaks the QuietRadio AziLoop API (RFC Rev 0.6, 2026-09-30,
// "Azi-News Issue 6", and the beta test issue of 2026-11-16) over UDP. In phase 1 of that API the AziLoop app on
// Windows answers it for the control box (CIU). In phase 2 the CIU answers
// the same frames itself, so only the address changes.
package aziloop

import (
	"fmt"
	"strconv"
	"strings"
)

// Modes of the antenna, as the API names them.
const (
	ModeK9AY = "K9AY" // terminated loop, one direction
	ModeLoop = "LOOP" // small loop, two directions
)

// attenIsolated is the attenuator value that disconnects the receiver.
const attenIsolated = "INF"

// Status is the state of the loop as far as the bridge uses it.
type Status struct {
	Power    bool   // the loop unit (LCU) has power
	Mode     string // ModeK9AY or ModeLoop
	Az       int    // 0..355
	Preamp   bool
	AttenDB  int  // 0, 6, 12 or 18; 0 while Isolated
	Isolated bool // the receiver is disconnected (attenuator INF)
}

// frame is the content of one {...}: upper case, without spaces.
type frame []string

func (f frame) noun() string {
	if len(f) == 0 {
		return ""
	}
	return f[0]
}

// parseFrames finds the frames in p. Text outside of the braces and a frame
// without an end are ignored, and so is a start that another start follows:
// it is the rest of an answer that was cut off.
func parseFrames(p []byte) []frame {
	var out []frame
	s := string(p)
	for {
		j := strings.IndexByte(s, '}')
		if j < 0 {
			return out
		}
		if i := strings.LastIndexByte(s[:j], '{'); i >= 0 {
			var f frame
			for _, w := range strings.Split(s[i+1:j], ",") {
				f = append(f, strings.ToUpper(strings.TrimSpace(w)))
			}
			out = append(out, f)
		}
		s = s[j+1:]
	}
}

func onOff(s string) (bool, error) {
	switch s {
	case "TRU":
		return true, nil
	case "OFF":
		return false, nil
	}
	return false, fmt.Errorf("%q is not TRU or OFF", s)
}

func azimuth(s string) (int, error) {
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 || n > 360 {
		return 0, fmt.Errorf("heading %q", s)
	}
	return n % 360, nil
}

func atten(s string) (db int, isolated bool, err error) {
	if s == attenIsolated {
		return 0, true, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || !ValidAtten(n) {
		return 0, false, fmt.Errorf("attenuator %q", s)
	}
	return n, false, nil
}

// ValidAtten reports whether the control box has this attenuator step.
func ValidAtten(db int) bool { return db == 0 || db == 6 || db == 12 || db == 18 }

// statusReads are the requests for one Status. {GET,STAT} has all values in one
// answer, but the app (API version 1.0.0) gives UNK there for each value that
// nobody set over the API. The single requests always have the value.
var statusReads = []struct {
	get   string
	nouns []string // the answer has one of these
	read  func(f frame, st *Status) error
}{
	{"HEAD", []string{ModeK9AY, ModeLoop}, func(f frame, st *Status) (err error) {
		st.Mode = f.noun()
		st.Az, err = azimuth(f[1])
		return err
	}},
	{"POWR", []string{"POWR"}, func(f frame, st *Status) (err error) {
		st.Power, err = onOff(f[1])
		return err
	}},
	{"PRMP", []string{"PRMP"}, func(f frame, st *Status) (err error) {
		st.Preamp, err = onOff(f[1])
		return err
	}},
	{"ATTN", []string{"ATTN"}, func(f frame, st *Status) (err error) {
		st.AttenDB, st.Isolated, err = atten(f[1])
		return err
	}},
}

func getFrame(noun string) string { return "{GET," + noun + "}" }

// setFrame builds a SET frame that asks for an answer (echo 1).
func setFrame(noun, value string) string { return "{SET," + noun + ",1," + value + "}" }

func truOff(on bool) string {
	if on {
		return "TRU"
	}
	return "OFF"
}
