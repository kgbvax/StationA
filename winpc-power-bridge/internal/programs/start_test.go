package programs

import (
	"errors"
	"testing"
)

var errDenied = errors.New("access denied")

func isDenied(err error) bool { return errors.Is(err, errDenied) }

func TestStartPreferBreakaway(t *testing.T) {
	other := errors.New("file not found")
	want := Process{PID: 42, Start: 7}
	cases := []struct {
		name      string
		withFlag  error // result of the breakaway attempt
		without   error // result of the plain attempt
		calls     []bool
		brokeAway bool
		err       error
	}{
		{"breakaway allowed", nil, nil, []bool{true}, true, nil},
		{"breakaway denied, plain works", errDenied, nil, []bool{true, false}, false, nil},
		{"other error, no retry", other, nil, []bool{true}, false, other},
		{"denied twice", errDenied, errDenied, []bool{true, false}, false, errDenied},
		{"denied, then other error", errDenied, other, []bool{true, false}, false, other},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var calls []bool
			start := func(breakaway bool) (Process, error) {
				calls = append(calls, breakaway)
				err := c.without
				if breakaway {
					err = c.withFlag
				}
				if err != nil {
					return Process{}, err
				}
				return want, nil
			}
			p, brokeAway, err := startPreferBreakaway(start, isDenied)
			if !errors.Is(err, c.err) || (c.err == nil && err != nil) {
				t.Fatalf("err = %v, want %v", err, c.err)
			}
			if len(calls) != len(c.calls) {
				t.Fatalf("calls = %v, want %v", calls, c.calls)
			}
			for i := range calls {
				if calls[i] != c.calls[i] {
					t.Fatalf("calls = %v, want %v", calls, c.calls)
				}
			}
			if err != nil {
				if p != (Process{}) {
					t.Fatalf("process = %+v on error", p)
				}
				return
			}
			if p != want || brokeAway != c.brokeAway {
				t.Fatalf("got %+v brokeAway=%v, want %+v brokeAway=%v", p, brokeAway, want, c.brokeAway)
			}
		})
	}
}
