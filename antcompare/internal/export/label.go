package export

import "time"

// Direction of a spot relative to the station under test.
const (
	DirTX = "tx" // others heard me (sender == call)
	DirRX = "rx" // I heard others (receiver == call)
)

// Drop reasons, counted in the summary.
const (
	DropNoSlot    = "no matching own slot"
	DropAmbiguous = "slots on different antennas"
	DropSwitching = "antenna changed inside the slot"
	DropOther     = "port is neither A nor B"

	// Two-call test: the sender call is checked against the call WSJT-X had active.
	DropCallNotActive = "call not active in the slot"
	DropCallPort      = "call and port disagree"
)

// LabelSpot finds the antenna that was on the air for a spot at unix time t.
//
// TX: the candidate slots are narrowed to slots in which the station transmitted.
// RX: to slots in which it did not. The port must be stable over the whole slot
// signal (slot start to +13.2 s: FT8 audio is 0.5 .. 13.14 s). If the remaining slots disagree, the spot is dropped.
func (tl Timeline) LabelSpot(dir string, t int64) (label, reason string) {
	label, _, _, reason = tl.labelSpotSlot(dir, t)
	return label, reason
}

// LabelSpotSlot is LabelSpot that also returns the start of the FT8 slot the spot is
// assigned to (the latest of the candidate slots, whose stamps are all <= t+2 s).
func (tl Timeline) LabelSpotSlot(dir string, t int64) (label string, slot time.Time, reason string) {
	label, _, slot, reason = tl.labelSpotSlot(dir, t)
	return label, slot, reason
}

func (tl Timeline) labelSpotSlot(dir string, t int64) (label, port string, slot time.Time, reason string) {
	var ports []string
	var slots []time.Time
	for _, s := range candidateSlots(t) {
		from := time.Unix(s, 0)
		to := from.Add(SlotSeconds * time.Second)
		if from.Before(tl.Start) || from.After(tl.End) {
			continue
		}
		tx := tl.TXIn(from, to)
		if (dir == DirTX) != tx {
			continue
		}
		ports = append(ports, tl.StablePort(from, from.Add(13200*time.Millisecond)))
		slots = append(slots, from)
	}
	if len(ports) == 0 {
		return "", "", time.Time{}, DropNoSlot
	}
	for _, p := range ports[1:] {
		if p != ports[0] {
			return "", "", time.Time{}, DropAmbiguous
		}
	}
	if ports[0] == "" {
		return "", "", time.Time{}, DropSwitching
	}
	l := tl.Label(ports[0])
	if l == "" {
		return "", "", time.Time{}, DropOther
	}
	return l, ports[0], slots[len(slots)-1], ""
}
