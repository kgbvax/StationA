package run

import (
	"testing"
	"time"
)

func TestScheduleBlocks(t *testing.T) {
	s := Schedule{Block: 4}
	base := time.Unix(1_796_000_400, 0) // divisible by 60
	var got []bool
	for i := 0; i < 10; i++ {
		got = append(got, s.UseB(base.Add(time.Duration(i*SlotSeconds)*time.Second)))
	}
	want := []bool{false, false, false, false, true, true, true, true, false, false}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("slot %d: got %v want %v (%v)", i, got[i], want[i], got)
		}
	}
}

func TestNextDecision(t *testing.T) {
	base := time.Unix(1_796_000_400, 0)
	at, slot := NextDecision(base.Add(2 * time.Second))
	if !at.Equal(base.Add(PublishOffset)) || !slot.Equal(base.Add(15*time.Second)) {
		t.Fatalf("at %v slot %v", at.Sub(base), slot.Sub(base))
	}
	at, slot = NextDecision(base.Add(14 * time.Second))
	if !at.Equal(base.Add(15*time.Second+PublishOffset)) || !slot.Equal(base.Add(30*time.Second)) {
		t.Fatalf("late: at %v slot %v", at.Sub(base), slot.Sub(base))
	}
}

func TestSwitchFollowsOwnTX(t *testing.T) {
	slot := time.Unix(1_796_000_415, 0) // an odd slot (:15)
	cases := []struct {
		name string
		tx   time.Time
		want bool
	}{
		{"no TX yet", time.Time{}, false},
		{"TX in this slot", slot.Add(300 * time.Millisecond), true},
		{"PTT just before the boundary", slot.Add(-500 * time.Millisecond), true},
		{"TX in the slot before (even parity)", slot.Add(-15 * time.Second), false},
	}
	for _, c := range cases {
		if got := SwitchFollowsOwnTX(c.tx, slot); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}
