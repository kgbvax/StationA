// Package run drives the antenna A/B schedule over the station bus and records
// what actually happened (switch port, TX edges, frequency) to a session file.
package run

import "time"

// SlotSeconds is the FT8 period.
const SlotSeconds = 15

// PublishOffset is where in a slot the switch command for the NEXT slot goes out:
// after the FT8 audio (0.5 .. 13.14 s), before the next slot starts.
const PublishOffset = 13500 * time.Millisecond

// Schedule alternates two antennas in blocks of Block FT8 slots. Block 20 (5 min)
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

// txLead allows for PTT going high slightly before the slot boundary (clock offset,
// bus latency) and still counts it as a transmission of that slot.
const txLead = 2 * time.Second

// SwitchFollowsOwnTX reports whether a switch at the end of closingSlot comes
// straight after the station's own transmission in that slot. That happens when
// WSJT-X transmits on the slot parity that ends a block (odd slots for an even
// block). antenna-select still defers the change under TX, but the margin between
// TX end (about 13.1 s) and the switch (13.5 s) is small.
func SwitchFollowsOwnTX(lastTXStart, closingSlot time.Time) bool {
	return !lastTXStart.IsZero() && !lastTXStart.Before(closingSlot.Add(-txLead))
}

// Phase of a slot relative to the next block boundary b (an even slot, a multiple
// of the block length N): the run protocol of the two-call test.
//
//	b-3 (odd)  PhaseRequest  request the call change at +2.0 s
//	b-2 (even) PhaseGuard    guard slot without TX; the antenna switch goes out at +13.5 s
//	b-1 (odd)  PhaseReceive  receive on the new antenna
//	b   (even) PhaseFirst    first CQ of the new block
type Phase int

// The phases.
const (
	PhaseNone Phase = iota
	PhaseRequest
	PhaseGuard
	PhaseReceive
	PhaseFirst
)

func (p Phase) String() string {
	switch p {
	case PhaseRequest:
		return "request"
	case PhaseGuard:
		return "guard"
	case PhaseReceive:
		return "receive"
	case PhaseFirst:
		return "first"
	}
	return "none"
}

// The moments inside a slot at which Run calls the Boundary hook.
const (
	EarlyOffset = 2 * time.Second // the call change is requested
	LateOffset  = PublishOffset   // the antenna switch goes out
)

// Plan says what a slot is for in the block protocol.
type Plan struct {
	Slot  time.Time // start of the slot
	Phase Phase
	// Block is the absolute index (slot index / N) of the block that starts at
	// Boundary, for the phases before the boundary, and of the current block for
	// PhaseFirst and PhaseNone.
	Block int64
	// Boundary is the start of the next block (the slot b), or of this slot for
	// PhaseFirst.
	Boundary time.Time
	// Late is true at the +13.5 s moment of the slot, false at the +2.0 s moment.
	Late bool
}

// SlotIndex is the number of the FT8 slot that contains t (unix seconds / 15).
func SlotIndex(t time.Time) int64 {
	u := t.Unix()
	q := u / SlotSeconds
	if u%SlotSeconds < 0 {
		q--
	}
	return q
}

// PlanBoundary classifies the slot starting at slot for blocks of n slots. n must
// be even and at least 6, so every boundary is an even slot and the four phases are
// distinct slots.
func PlanBoundary(slot time.Time, n int) Plan {
	idx := SlotIndex(slot)
	nn := int64(n)
	r := ((idx % nn) + nn) % nn
	p := Plan{Slot: slot}
	next := idx - r + nn
	switch r {
	case nn - 3:
		p.Phase = PhaseRequest
	case nn - 2:
		p.Phase = PhaseGuard
	case nn - 1:
		p.Phase = PhaseReceive
	case 0:
		p.Phase = PhaseFirst
		p.Block, p.Boundary = idx/nn, slot
		return p
	}
	p.Block, p.Boundary = next/nn, time.Unix(next*SlotSeconds, 0)
	if p.Phase == PhaseNone {
		p.Block = idx / nn
	}
	return p
}

// NextMoment is the first Boundary-hook moment strictly after t, and the slot it
// belongs to.
func NextMoment(t time.Time) (at, slot time.Time, late bool) {
	s := SlotStart(t)
	for i := 0; i < 3; i++ {
		for _, m := range []struct {
			off  time.Duration
			late bool
		}{{EarlyOffset, false}, {LateOffset, true}} {
			c := s.Add(m.off)
			if c.After(t) {
				return c, s, m.late
			}
		}
		s = s.Add(SlotSeconds * time.Second)
	}
	return t, s, false
}
