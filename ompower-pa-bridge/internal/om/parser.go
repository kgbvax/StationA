// Package om speaks the OM Power amplifier LAN protocol (XPort tunnel, TCP
// 10001). See ../../docs/ompower-device-protocol.md for the protocol, which
// was recovered from the vendor program HF PA_Manager 3.41.
package om

import (
	"bytes"
	"strings"
)

// Meter is one decoded fast meter frame (reply to "I").
type Meter struct {
	FwdW     int  // PO, W
	RflW     int  // PR, W
	DriveW   int  // PI, W
	ScreenMA int  // IS, mA (signed)
	FreqKHz  int  // FR, kHz
	PlateMA  int  // IP, mA; valid only when HasPlate
	HasPlate bool // the frame carried the plate-current byte
}

// Msg is one unit read from the amplifier: a text token (without its ';')
// or a binary meter frame.
type Msg struct {
	Token string
	Meter *Meter
}

// maxBuffered bounds the parser buffer. The longest valid token is the INFO
// reply (well under 200 bytes); anything longer without a ';' is garbage.
const maxBuffered = 4096

// Parser splits the amplifier byte stream into Msgs. It is not safe for
// concurrent use.
type Parser struct {
	buf []byte
	// LongFrame selects the 10-byte meter frame (firmware version known,
	// carries the plate current) over the 9-byte frame. HF PA_Manager
	// chooses by whether it has parsed the firmware version.
	LongFrame bool
	// PlateScale is the plate-current multiplier: 10 mA for the small
	// models (OM2000A+, OM1700A+, OM2000+, OM1700+), 20 mA otherwise.
	PlateScale int
}

// NewParser returns a Parser for a small model with an unknown firmware.
func NewParser() *Parser { return &Parser{PlateScale: 10} }

// Feed appends data and returns every complete Msg.
func (p *Parser) Feed(data []byte) []Msg {
	p.buf = append(p.buf, data...)
	var out []Msg
	for len(p.buf) > 0 {
		if p.buf[0] == '=' {
			n := 9
			if p.LongFrame {
				n = 10
			}
			if len(p.buf) < n {
				break
			}
			if p.buf[n-1] != ';' {
				// Not a meter frame after all ("=" is also a command
				// echo character). Treat it as text: drop the '=' byte.
				p.buf = p.buf[1:]
				continue
			}
			out = append(out, Msg{Meter: p.decodeMeter(p.buf[:n])})
			p.buf = p.buf[n:]
			continue
		}
		i := bytes.IndexByte(p.buf, ';')
		if i < 0 {
			if len(p.buf) > maxBuffered {
				p.buf = p.buf[:0]
			}
			break
		}
		tok := strings.TrimSpace(string(p.buf[:i]))
		p.buf = p.buf[i+1:]
		if tok != "" {
			out = append(out, Msg{Token: tok})
		}
	}
	return out
}

// Pending returns the unparsed bytes (for the login banner check).
func (p *Parser) Pending() []byte { return p.buf }

// decodeMeter decodes a complete frame f ('=' ... ';').
func (p *Parser) decodeMeter(f []byte) *Meter {
	m := &Meter{
		FwdW:     int(f[2])*256 + int(f[1]),
		RflW:     int(f[3]) * 2,
		DriveW:   int(f[4]),
		ScreenMA: int(int8(f[5])),
		FreqKHz:  int(f[7])*256 + int(f[6]),
	}
	if len(f) == 10 {
		m.PlateMA = int(f[8]) * p.PlateScale
		m.HasPlate = true
	}
	return m
}
