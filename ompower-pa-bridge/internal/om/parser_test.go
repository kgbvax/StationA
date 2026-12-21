package om

import (
	"reflect"
	"testing"
)

func tokens(msgs []Msg) []string {
	var out []string
	for _, m := range msgs {
		if m.Meter == nil {
			out = append(out, m.Token)
		}
	}
	return out
}

func TestParserSplitsTokensAcrossReads(t *testing.T) {
	p := NewParser()
	got := tokens(p.Feed([]byte("\r\nOPERA")))
	if len(got) != 0 {
		t.Fatalf("partial token emitted: %q", got)
	}
	got = tokens(p.Feed([]byte("TE;PTTON;PO600,PR6,PI35.0;TE1")))
	want := []string{"OPERATE", "PTTON", "PO600,PR6,PI35.0"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	got = tokens(p.Feed([]byte("68;")))
	if !reflect.DeepEqual(got, []string{"TE168"}) {
		t.Fatalf("got %q", got)
	}
}

func TestParserLongMeterFrame(t *testing.T) {
	p := NewParser()
	p.LongFrame = true
	// PO = 0x05*256+0xDC = 1500 W, PR = 7*2 = 14 W, PI = 40 W, IS = -3 mA,
	// FR = 0x37*256+0x2A = 14122 kHz, IP = 85*10 = 850 mA.
	frame := []byte{'=', 0xDC, 0x05, 7, 40, 0xFD, 0x2A, 0x37, 85, ';'}
	msgs := p.Feed(append(frame, []byte("PTTOFF;")...))
	if len(msgs) != 2 || msgs[0].Meter == nil || msgs[1].Token != "PTTOFF" {
		t.Fatalf("msgs = %+v", msgs)
	}
	want := Meter{FwdW: 1500, RflW: 14, DriveW: 40, ScreenMA: -3, FreqKHz: 14122, PlateMA: 850, HasPlate: true}
	if *msgs[0].Meter != want {
		t.Fatalf("meter = %+v, want %+v", *msgs[0].Meter, want)
	}
}

func TestParserShortMeterFrameAndLargeScale(t *testing.T) {
	p := NewParser() // firmware unknown: 9-byte frame, no plate current
	msgs := p.Feed([]byte{'=', 100, 0, 1, 20, 5, 0x10, 0x1B, ';'})
	if len(msgs) != 1 || msgs[0].Meter == nil {
		t.Fatalf("msgs = %+v", msgs)
	}
	if m := msgs[0].Meter; m.FwdW != 100 || m.RflW != 2 || m.FreqKHz != 6928 || m.HasPlate {
		t.Fatalf("meter = %+v", *m)
	}
	p = &Parser{LongFrame: true, PlateScale: 20}
	msgs = p.Feed([]byte{'=', 0, 0, 0, 0, 0, 0, 0, 10, ';'})
	if msgs[0].Meter.PlateMA != 200 {
		t.Fatalf("plate = %d, want 200", msgs[0].Meter.PlateMA)
	}
}

func TestParserMeterFrameSplitAcrossReads(t *testing.T) {
	p := NewParser()
	p.LongFrame = true
	if msgs := p.Feed([]byte{'=', 1, 0, 0}); len(msgs) != 0 {
		t.Fatalf("incomplete frame emitted: %+v", msgs)
	}
	msgs := p.Feed([]byte{0, 0, 0, 0, 0, ';', 'O', 'K', ';'})
	if len(msgs) != 2 || msgs[0].Meter == nil || msgs[0].Meter.FwdW != 1 || msgs[1].Token != "OK" {
		t.Fatalf("msgs = %+v", msgs)
	}
}

func TestParserDropsStrayEquals(t *testing.T) {
	p := NewParser()
	got := tokens(p.Feed([]byte("=xxxxxxxxxSTBY;")))
	// The '=' is not followed by a frame terminator at byte 8; it is
	// dropped and the rest is read as text.
	if len(got) != 1 || got[0] != "xxxxxxxxxSTBY" {
		t.Fatalf("got %q", got)
	}
}

func TestParserBoundsGarbage(t *testing.T) {
	p := NewParser()
	junk := make([]byte, maxBuffered+10)
	for i := range junk {
		junk[i] = 'x'
	}
	p.Feed(junk)
	if len(p.Pending()) != 0 {
		t.Fatalf("buffer not bounded: %d bytes", len(p.Pending()))
	}
}
