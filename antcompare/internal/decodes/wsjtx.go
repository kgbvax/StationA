package decodes

import (
	"encoding/binary"
	"errors"
	"math"
	"time"
)

// WSJT-X UDP message types this package reads.
const (
	wsjtxMagic   = 0xadbccbda
	typeStatus   = 1
	typeDecode   = 2
	nullQString  = 0xffffffff
	maxQString   = 1 << 16
	wrapTolerate = 5 * time.Minute
)

var errShort = errors.New("datagram too short")

// reader reads the big-endian Qt fields of a WSJT-X datagram. The first error
// sticks; later reads return zero values.
type reader struct {
	b   []byte
	err error
}

func (r *reader) take(n int) []byte {
	if r.err != nil {
		return nil
	}
	if len(r.b) < n {
		r.err = errShort
		return nil
	}
	out := r.b[:n]
	r.b = r.b[n:]
	return out
}

func (r *reader) u32() uint32 {
	if b := r.take(4); b != nil {
		return binary.BigEndian.Uint32(b)
	}
	return 0
}

func (r *reader) u64() uint64 {
	if b := r.take(8); b != nil {
		return binary.BigEndian.Uint64(b)
	}
	return 0
}

func (r *reader) bool() bool {
	b := r.take(1)
	return b != nil && b[0] != 0
}

func (r *reader) str() string {
	n := r.u32()
	if r.err != nil || n == nullQString {
		return ""
	}
	if n > maxQString {
		r.err = errShort
		return ""
	}
	return string(r.take(int(n)))
}

// header reads magic, schema and type; ok is false for anything else.
func header(b []byte) (r *reader, typ uint32, ok bool) {
	r = &reader{b: b}
	if r.u32() != wsjtxMagic {
		return nil, 0, false
	}
	r.u32() // schema
	typ = r.u32()
	return r, typ, r.err == nil
}

// rawDecode is a type 2 message.
type rawDecode struct {
	New           bool
	TimeMs        uint32 // ms since midnight UTC: the start of the period
	SNR           int32
	DT            float64
	DF            uint32
	Mode, Message string
	LowConfidence bool
	OffAir        bool
}

// parseDecode reads a Decode message. LowConfidence and OffAir are missing in
// old schemas; a short tail after the message is tolerated.
func parseDecode(r *reader) (rawDecode, bool) {
	var d rawDecode
	r.str() // id
	d.New = r.bool()
	d.TimeMs = r.u32()
	d.SNR = int32(r.u32())
	d.DT = math.Float64frombits(r.u64())
	d.DF = r.u32()
	d.Mode = r.str()
	d.Message = r.str()
	if r.err != nil {
		return d, false
	}
	d.LowConfidence = r.bool()
	d.OffAir = r.bool()
	return d, true
}

// parseStatus reads the dial frequency of a Status message.
func parseStatus(r *reader) (dialHz int64, ok bool) {
	r.str() // id
	f := r.u64()
	return int64(f), r.err == nil
}

// slotTime places a period start (ms since midnight UTC) on the day of at, the
// time 75auto received the datagram. A period more than a few minutes after at
// was on the day before (the decode came in just after midnight).
func slotTime(ms uint32, at time.Time) time.Time {
	at = at.UTC()
	day := time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, time.UTC)
	t := day.Add(time.Duration(ms) * time.Millisecond)
	if t.After(at.Add(wrapTolerate)) {
		t = t.AddDate(0, 0, -1)
	}
	return t
}
