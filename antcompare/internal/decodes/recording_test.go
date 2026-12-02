package decodes

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// dg builds a WSJT-X datagram.
type dg struct{ bytes.Buffer }

func newDG(typ uint32) *dg {
	d := &dg{}
	d.u32(wsjtxMagic)
	d.u32(3)
	d.u32(typ)
	return d
}
func (d *dg) u32(v uint32) *dg { _ = binary.Write(&d.Buffer, binary.BigEndian, v); return d }
func (d *dg) u64(v uint64) *dg { _ = binary.Write(&d.Buffer, binary.BigEndian, v); return d }
func (d *dg) b(v bool) *dg {
	if v {
		d.WriteByte(1)
	} else {
		d.WriteByte(0)
	}
	return d
}
func (d *dg) str(s string) *dg { d.u32(uint32(len(s))); d.WriteString(s); return d }
func (d *dg) null() *dg        { return d.u32(nullQString) }

type dec struct {
	id        *string // nil = null QString
	new       bool
	ms        uint32
	snr       int32
	dt        float64
	df        uint32
	msg       string
	offAir    bool
	shortTail bool // old schema: no LowConfidence/OffAir
}

func decodeDG(x dec) []byte {
	d := newDG(typeDecode)
	if x.id == nil {
		d.null()
	} else {
		d.str(*x.id)
	}
	d.b(x.new).u32(x.ms).u32(uint32(x.snr)).u64(math.Float64bits(x.dt)).u32(x.df).str("~").str(x.msg)
	if !x.shortTail {
		d.b(false).b(x.offAir)
	}
	return d.Bytes()
}

func statusDG(hz uint64) []byte {
	return newDG(typeStatus).str("WSJT-X").u64(hz).str("FT8").Bytes()
}

func jline(at time.Time, source string, data []byte) string {
	b, _ := json.Marshal(map[string]any{"at": at.Format(time.RFC3339Nano), "source": source, "kind": "udp",
		"data": base64.StdEncoding.EncodeToString(data)})
	return string(b) + "\n"
}

func ms(h, m, s int) uint32 { return uint32(((h*60+m)*60 + s) * 1000) }

func TestRead(t *testing.T) {
	id := "WSJT-X"
	day := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	rx := func(h, m, s int) time.Time {
		return day.Add(time.Duration(((h*60+m)*60+s))*time.Second + 12*time.Second)
	}
	var rec strings.Builder
	rec.WriteString(`{"at":"2026-12-02T11:50:49Z","source":"operator","kind":"settings","payload":{}}` + "\n")
	rec.WriteString(jline(rx(11, 50, 0), "wsjtx", statusDG(7_074_000)))
	rec.WriteString(jline(rx(11, 50, 0), "wsjtx", decodeDG(dec{id: &id, new: true, ms: ms(11, 50, 0), snr: -7, dt: 0.30000001192092896, df: 1500, msg: "CQ G4DBW JO01"})))
	rec.WriteString(jline(rx(11, 50, 0), "wsjtx", decodeDG(dec{new: true, ms: ms(11, 50, 0), snr: 3, df: 900, msg: "M0LMN DL1IP RR73"}))) // null id
	rec.WriteString(jline(rx(11, 50, 0), "wsjtx", decodeDG(dec{id: &id, new: false, ms: ms(11, 50, 0), msg: "CQ K1ABC FN42"})))           // replay
	rec.WriteString(jline(rx(11, 50, 0), "wsjtx", decodeDG(dec{id: &id, new: true, offAir: true, ms: ms(11, 50, 0), msg: "CQ K2ABC FN42"})))
	rec.WriteString(jline(rx(11, 50, 15), "wsjtx", decodeDG(dec{id: &id, new: true, shortTail: true, ms: ms(11, 50, 15), snr: -20, msg: "K1ABC G4XYZ -12"})))
	rec.WriteString(jline(rx(11, 50, 15), "wsjtx", decodeDG(dec{id: &id, new: true, ms: ms(11, 50, 15), msg: "TNX FOR QSO"})))
	rec.WriteString(jline(rx(11, 50, 15), "mqtt", decodeDG(dec{id: &id, new: true, ms: ms(11, 50, 15), msg: "CQ K3ABC FN42"}))) // not wsjtx
	rec.WriteString(jline(rx(12, 0, 0), "wsjtx", decodeDG(dec{id: &id, new: true, ms: ms(12, 0, 0), msg: "CQ K4ABC FN42"})))    // after the window
	rec.WriteString(`{"at":"2026-12-02T11:51:00Z","source":"wsjtx","kind":"udp","data":"rb3L2gAAAAMAAAAC` + "\n")               // broken (file still written)
	rec.WriteString(`{"at":"2026-12-02T11:51:00Z","source":"wsjtx","kind":"udp","data":"rb3L2gAA`)                              // cut, no newline

	var f File
	if err := Read(strings.NewReader(rec.String()), day.Add(11*time.Hour+50*time.Minute), day.Add(11*time.Hour+55*time.Minute), &f); err != nil {
		t.Fatal(err)
	}
	if f.Read != 4 || f.NoSender != 1 || len(f.Decodes) != 3 {
		t.Fatalf("read %d no_sender %d decodes %+v", f.Read, f.NoSender, f.Decodes)
	}
	d := f.Decodes[0]
	if d.Sender != "G4DBW" || d.Grid != "JO01" || d.SNR != -7 || d.DF != 1500 || d.DT != 0.3 || d.DialHz != 7_074_000 ||
		!d.Slot.Equal(day.Add(11*time.Hour+50*time.Minute)) || d.Mode != "~" {
		t.Errorf("decode 0 %+v", d)
	}
	if f.Decodes[1].Sender != "DL1IP" {
		t.Errorf("null id: %+v", f.Decodes[1])
	}
	if d := f.Decodes[2]; d.Sender != "G4XYZ" || d.SNR != -20 || !d.Slot.Equal(day.Add(11*time.Hour+50*time.Minute+15*time.Second)) {
		t.Errorf("short tail: %+v", d)
	}
}

func TestSlotTimeMidnightWrap(t *testing.T) {
	at := time.Date(2026, 12, 3, 0, 0, 3, 0, time.UTC) // received just after midnight
	if got := slotTime(ms(23, 59, 45), at); !got.Equal(time.Date(2026, 12, 2, 23, 59, 45, 0, time.UTC)) {
		t.Errorf("wrap: %v", got)
	}
	if got := slotTime(ms(0, 0, 0), at.Add(12*time.Second)); !got.Equal(time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("same day: %v", got)
	}
}

func TestShortDatagram(t *testing.T) {
	b := decodeDG(dec{new: true, msg: "CQ K1ABC FN42"})
	r, typ, ok := header(b[:30])
	if !ok || typ != typeDecode {
		t.Fatal("header")
	}
	if _, ok := parseDecode(r); ok {
		t.Error("cut datagram parsed")
	}
	if _, _, ok := header([]byte{1, 2, 3, 4, 0, 0, 0, 3, 0, 0, 0, 2}); ok {
		t.Error("bad magic accepted")
	}
}

func TestReadFilesAndBand(t *testing.T) {
	dir := t.TempDir()
	at := time.Date(2026, 12, 2, 10, 0, 12, 0, time.UTC)
	p1, p2 := filepath.Join(dir, "a.jsonl"), filepath.Join(dir, "b.jsonl")
	os.WriteFile(p1, []byte(jline(at, "wsjtx", decodeDG(dec{new: true, ms: ms(10, 0, 0), msg: "CQ K1ABC FN42"}))), 0o600)
	os.WriteFile(p2, []byte(jline(at.Add(time.Minute), "wsjtx", decodeDG(dec{new: true, ms: ms(10, 1, 0), msg: "CQ K2ABC FN42"}))), 0o600)
	f, err := ReadFiles([]string{p1, p2}, at.Add(-time.Hour), at.Add(time.Hour))
	if err != nil || len(f.Decodes) != 2 || strings.Join(f.Files, ",") != "a.jsonl,b.jsonl" {
		t.Fatalf("%v %+v", err, f)
	}
	if BandOf(7_074_000) != "40m" || BandOf(14_074_000) != "20m" || BandOf(9_000_000) != "" {
		t.Error("BandOf")
	}
}
