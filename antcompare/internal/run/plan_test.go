package run

import (
	"testing"
	"time"
)

func slotAt(idx int64) time.Time { return time.Unix(idx*SlotSeconds, 0) }

func TestPlanBoundaryPhases(t *testing.T) {
	const n = 8
	b := int64(119_733_360) // a multiple of 8
	cases := []struct {
		idx   int64
		phase Phase
		block int64
		bound int64
	}{
		{b - 8, PhaseFirst, (b - 8) / n, b - 8},
		{b - 7, PhaseNone, (b - 7) / n, b},
		{b - 4, PhaseNone, (b - 4) / n, b},
		{b - 3, PhaseRequest, b / n, b}, // odd slot
		{b - 2, PhaseGuard, b / n, b},   // even slot: no TX
		{b - 1, PhaseReceive, b / n, b}, // odd slot
		{b, PhaseFirst, b / n, b},       // even slot: first CQ
		{b + 1, PhaseNone, b / n, b + n},
	}
	for _, c := range cases {
		p := PlanBoundary(slotAt(c.idx), n)
		if p.Phase != c.phase || p.Block != c.block || !p.Boundary.Equal(slotAt(c.bound)) {
			t.Errorf("slot b%+d: %v block %d boundary b%+d, want %v %d b%+d", c.idx-b, p.Phase, p.Block, p.Boundary.Sub(slotAt(b))/(SlotSeconds*time.Second),
				c.phase, c.block, c.bound-b)
		}
	}
	// The request is in an odd slot, the guard slot and the boundary are even.
	for _, n := range []int{6, 8, 10, 12, 20} {
		for i := int64(0); i < int64(n)*3; i++ {
			p := PlanBoundary(slotAt(1000*int64(n)+i), n)
			idx := SlotIndex(p.Slot)
			switch p.Phase {
			case PhaseRequest, PhaseReceive:
				if idx%2 == 0 {
					t.Errorf("n=%d: %v in an even slot", n, p.Phase)
				}
			case PhaseGuard, PhaseFirst:
				if idx%2 != 0 {
					t.Errorf("n=%d: %v in an odd slot", n, p.Phase)
				}
			}
			if SlotIndex(p.Boundary)%int64(n) != 0 {
				t.Errorf("n=%d: boundary %d not a multiple", n, SlotIndex(p.Boundary))
			}
		}
	}
}

func TestPlanBoundaryEveryBlockHasEachPhaseOnce(t *testing.T) {
	counts := map[Phase]int{}
	for i := int64(0); i < 8*10; i++ {
		counts[PlanBoundary(slotAt(5000+i), 8).Phase]++
	}
	for _, ph := range []Phase{PhaseRequest, PhaseGuard, PhaseReceive, PhaseFirst} {
		if counts[ph] != 10 {
			t.Errorf("%v %d times", ph, counts[ph])
		}
	}
	if counts[PhaseNone] != 40 {
		t.Errorf("none %d", counts[PhaseNone])
	}
}

func TestNextMoment(t *testing.T) {
	base := slotAt(1000)
	cases := []struct {
		from time.Duration
		want time.Duration
		late bool
	}{
		{0, 2 * time.Second, false},
		{2 * time.Second, 13500 * time.Millisecond, true},
		{13500 * time.Millisecond, 17 * time.Second, false},
		{14 * time.Second, 17 * time.Second, false},
		{-time.Second, 2 * time.Second, false},
	}
	for _, c := range cases {
		at, slot, late := NextMoment(base.Add(c.from))
		if at.Sub(base) != c.want || late != c.late || slot.Unix()%SlotSeconds != 0 {
			t.Errorf("from %v: at +%v late %v slot %v", c.from, at.Sub(base), late, slot)
		}
	}
}

// N=6: two CQ slots (b, b+2) and the guard slot b+4 per block; the request is b+3.
func TestPlanBoundaryN6(t *testing.T) {
	const n = 6
	b := int64(119_733_360) // a multiple of 6 and 8
	want := []Phase{PhaseFirst, PhaseNone, PhaseNone, PhaseRequest, PhaseGuard, PhaseReceive, PhaseFirst}
	for i, ph := range want {
		p := PlanBoundary(slotAt(b+int64(i)), n)
		if p.Phase != ph {
			t.Errorf("slot b+%d: %v, want %v", i, p.Phase, ph)
		}
		next := b + n // the next boundary; slot b itself for i = 0
		if i == 0 {
			next = b
		}
		if !p.Boundary.Equal(slotAt(next)) {
			t.Errorf("slot b+%d: boundary %v, want b+%d", i, p.Boundary, next-b)
		}
	}
	// TX slots of a block (even, not the guard): b and b+2 only.
	var tx []int64
	for i := int64(0); i < n; i++ {
		p := PlanBoundary(slotAt(b+i), n)
		if (b+i)%2 == 0 && p.Phase != PhaseGuard {
			tx = append(tx, i)
		}
	}
	if len(tx) != 2 || tx[0] != 0 || tx[1] != 2 {
		t.Errorf("tx slots %v, want [0 2]", tx)
	}
}
