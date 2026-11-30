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
)

// LabelSpot finds the antenna that was on the air for a spot at unix time t.
//
// TX: the candidate slots are narrowed to slots in which the station transmitted.
// RX: to slots in which it did not. The port must be stable over the whole slot
// signal (slot start to +13.2 s: FT8 audio is 0.5 .. 13.14 s). If the remaining slots disagree, the spot is dropped.
func (tl Timeline) LabelSpot(dir string, t int64) (label, reason string) {
	var ports []string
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
		p := tl.StablePort(from, from.Add(13200*time.Millisecond))
		if p == "" {
			ports = append(ports, "")
			continue
		}
		ports = append(ports, p)
	}
	if len(ports) == 0 {
		return "", DropNoSlot
	}
	for _, p := range ports[1:] {
		if p != ports[0] {
			return "", DropAmbiguous
		}
	}
	if ports[0] == "" {
		return "", DropSwitching
	}
	l := tl.Label(ports[0])
	if l == "" {
		return "", DropOther
	}
	return l, ""
}
