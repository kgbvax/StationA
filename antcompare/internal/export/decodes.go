package export

import (
	"strings"
	"time"

	"antcompare/internal/decodes"
)

// RX sources of a run.
const (
	RXFromDecodes = "decodes"     // WSJT-X decodes from the 75auto recording
	RXFromPSK     = "pskreporter" // PSK Reporter reports of the own call
)

// Drop reasons of decodes (the other RX reasons apply too).
const (
	DropOutside   = "period outside the run"
	DropTXSlot    = "own transmission in the period"
	DropOtherBand = "decoded on another band"
	DropNoBlock   = "period not in a block of its antenna"
	DropRepeat    = "same station twice in the period"
	DropLowConf   = "low-confidence decode"
)

// slotLabel is the result of labelling one RX period.
type slotLabel struct {
	label, port, reason string
}

// labelRXSlot labels the period that starts at slot for reception: inside the run,
// no own transmission in it, the port stable over the FT8 signal, the port A or B.
// In a control run the active call decides the side.
func (tl Timeline) labelRXSlot(slot time.Time, twoCalls bool) slotLabel {
	if slot.Before(tl.Start) || slot.After(tl.End) {
		return slotLabel{reason: DropOutside}
	}
	if tl.TXIn(slot, slot.Add(SlotSeconds*time.Second)) {
		return slotLabel{reason: DropTXSlot}
	}
	port := tl.StablePort(slot, slot.Add(slotSignal))
	if port == "" {
		return slotLabel{reason: DropSwitching}
	}
	label := tl.Label(port)
	if label == "" {
		return slotLabel{reason: DropOther}
	}
	if twoCalls && tl.Control == "calls" {
		switch tl.callSide(callAtSlot(tl, slot)) {
		case "A":
			label = tl.A.Label
		case "B":
			label = tl.B.Label
		default:
			return slotLabel{reason: DropCallNotActive}
		}
	}
	return slotLabel{label: label, port: port}
}

// decodeLocators maps each sender to a locator: a grid it sent in a decode of the
// run, else the locator of a PSK Reporter RX spot of it.
func decodeLocators(ds []decodes.Decode, spots []HorstSpot, ownRX func(string) bool) map[string]string {
	loc := map[string]string{}
	for _, d := range ds {
		if d.Grid != "" && loc[d.Sender] == "" {
			loc[d.Sender] = d.Grid
		}
	}
	for _, s := range spots {
		c := strings.ToUpper(s.Sender)
		if s.Locator != "" && ownRX(s.Receiver) && loc[c] == "" {
			loc[c] = s.Locator
		}
	}
	return loc
}

// labelDecodes turns the decodes into RX observations, each with exactly its own
// period. Own calls are not counterparts. Every period is labelled once. A station
// counts once per period (a multi-stream sender or a re-decode is not a second
// observation); low-confidence decodes are not used.
func labelDecodes(tl Timeline, ds []decodes.Decode, spots []HorstSpot, rxCall string, own func(string) bool,
	twoCalls bool, o Options, accept func(labelled) bool, st *Stats, f *HBFile) {
	ownRX := func(c string) bool { return own(c) || strings.EqualFold(c, rxCall) }
	locs := decodeLocators(ds, spots, ownRX)
	slots := map[int64]slotLabel{}
	seen := map[string]bool{} // slot + sender: one observation per station and period
	for _, d := range ds {
		sender := strings.ToUpper(d.Sender)
		if ownRX(sender) {
			st.OwnDecodes++
			continue
		}
		st.Decodes++
		if d.LowConf {
			bump(st.Dropped, DirRX, DropLowConf)
			continue
		}
		seenKey := d.Slot.UTC().Format(time.RFC3339) + " " + sender
		if seen[seenKey] {
			bump(st.Dropped, DirRX, DropRepeat)
			continue
		}
		seen[seenKey] = true
		if d.DialHz != 0 && tl.Band != "" && decodes.BandOf(d.DialHz) != tl.Band {
			bump(st.Dropped, DirRX, DropOtherBand)
			continue
		}
		key := d.Slot.UnixNano()
		sl, ok := slots[key]
		if !ok {
			sl = tl.labelRXSlot(d.Slot, twoCalls)
			slots[key] = sl
		}
		if sl.label == "" {
			bump(st.Dropped, DirRX, sl.reason)
			continue
		}
		spot := HorstSpot{T: d.Slot.Unix(), SNR: d.SNR, Locator: locs[sender], SourceType: SourceDecode,
			Band: tl.Band, Sender: sender, Receiver: rxCall}
		if accept != nil && !accept(labelled{Spot: spot, Dir: DirRX, Other: sender, Label: sl.label, Port: sl.port,
			Slot: d.Slot, Call: rxCall, Decode: true}) {
			bump(st.Dropped, DirRX, DropNoBlock)
			continue
		}
		bump(st.Kept, DirRX, sl.label)
		freq := d.DialHz
		if freq == 0 {
			freq = tl.FreqAt(d.Slot)
		}
		hs := NewHBSpot(sl.label, DirRX, rxCall, o.Loc, sender, spot.Locator, spot.T, d.SNR, freq+int64(d.DF), tl.Band, o.Mode)
		hs.Src = "antcompare-75auto-decode"
		f.Spots = append(f.Spots, hs)
	}
}

// SourceDecode marks a HorstSpot made from an own decode.
const SourceDecode = "decode"
