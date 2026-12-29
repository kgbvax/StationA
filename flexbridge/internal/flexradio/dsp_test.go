package flexradio

import (
	"bufio"
	"net"
	"testing"
	"time"
)

func TestSend_SliceNBNR(t *testing.T) {
	clientConn, radioConn := net.Pipe()
	client := newClientFromConn(clientConn)
	defer client.Close()

	cmds := make(chan string, 1)
	go func() {
		defer radioConn.Close()
		sc := bufio.NewScanner(radioConn)
		for sc.Scan() {
			cmds <- sc.Text()
		}
	}()

	for _, tc := range []struct {
		send func() error
		want string
	}{
		{func() error { return client.SetSliceNB(0, true, 0) }, "C1|slice set 0 nb=1"},
		{func() error { return client.SetSliceNB(1, true, 5) }, "C2|slice set 1 nb=1 nb_level=5"},
		{func() error { return client.SetSliceNB(0, false, 0) }, "C3|slice set 0 nb=0"},
		{func() error { return client.SetSliceNR(0, true, 100) }, "C4|slice set 0 nr=1 nr_level=100"},
		{func() error { return client.SetSliceNR(0, false, 0) }, "C5|slice set 0 nr=0"},
	} {
		if err := tc.send(); err != nil {
			t.Fatalf("%s: %v", tc.want, err)
		}
		select {
		case got := <-cmds:
			if got != tc.want {
				t.Errorf("sent %q, want %q", got, tc.want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("no command sent, want %q", tc.want)
		}
	}
}

// TestParseSlice_NBNR: the switch and the level merge independently, and the
// similar keys of other DSP functions (wnb, lms_nr_level) are not mixed in.
func TestParseSlice_NBNR(t *testing.T) {
	s, _ := ParseSlice("0", "in_use=1 mode=USB wnb=1 wnb_level=90 lms_nr_level=50 nrl=1")
	if s.NB != (DSPSetting{}) || s.NR != (DSPSetting{}) {
		t.Fatalf("NB=%+v NR=%+v, want unknown", s.NB, s.NR)
	}
	s, _ = ParseSlice("0", "nr=0 nr_level=0 nb=1 nb_level=50", s)
	wantNB := DSPSetting{OnKnown: true, On: true, LevelKnown: true, Level: 50}
	wantNR := DSPSetting{OnKnown: true, LevelKnown: true}
	if s.NB != wantNB || s.NR != wantNR {
		t.Errorf("NB=%+v NR=%+v, want %+v %+v", s.NB, s.NR, wantNB, wantNR)
	}
	// A partial or malformed update keeps the earlier values.
	s, _ = ParseSlice("0", "RF_frequency=14.200000 nb=x nb_level=abc nr_level=101", s)
	if s.NB != wantNB || s.NR != wantNR {
		t.Errorf("after partial update: NB=%+v NR=%+v", s.NB, s.NR)
	}
}
