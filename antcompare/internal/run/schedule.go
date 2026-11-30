// Package run drives the antenna A/B schedule over the station bus and records
// what actually happened (switch port, TX edges, frequency) to a session file.
package run

import "time"

// SlotSeconds is the FT8 period.
const SlotSeconds = 15

// PublishOffset is where in a slot the switch command for the NEXT slot goes out:
// after the FT8 audio (0.5 .. 13.14 s), before the next slot starts.
const PublishOffset = 13500 * time.Millisecond

// Schedule alternates two antennas in blocks of Block FT8 slots. Block 4 (60 s)
// gives each antenna both an even and an odd slot per block, so neither antenna
// only ever hears one slot parity.
type Schedule struct {
	Block int
}

// UseB reports whether the slot starting at slotStart belongs to antenna B.
func (s Schedule) UseB(slotStart time.Time) bool {
	idx := slotStart.Unix() / SlotSeconds
	return (idx/int64(s.Block))%2 == 1
}

// SlotStart is the start of the FT8 slot containing t.
func SlotStart(t time.Time) time.Time {
	u := t.Unix()
	return time.Unix(u-u%SlotSeconds, 0)
}

// NextDecision is the next publish moment after now, and the slot it decides.
func NextDecision(now time.Time) (at, slot time.Time) {
	s := SlotStart(now)
	at = s.Add(PublishOffset)
	if !at.After(now) {
		s = s.Add(SlotSeconds * time.Second)
		at = s.Add(PublishOffset)
	}
	return at, s.Add(SlotSeconds * time.Second)
}
