package civ

import (
	"fmt"
)

// Command builders + reply parsers for the read-only serial monitor
// (internal/civserial). Every builder returns the raw CI-V frame; the
// companion Parse
// functions decode the radio's answer. Parsers are strict and typed —
// garbage is an error, never a guessed value (R4.4's bus-side sibling).

// CmdReadFreq builds `03`.
func CmdReadFreq() []byte { return BuildFrame(CivCmdReadFreq, nil) }

// CmdReadMode builds `04`.
func CmdReadMode() []byte { return BuildFrame(CivCmdReadMode, nil) }

// ParseModeReply decodes a mode+filter reply/broadcast (2 bytes). An
// unsupported mode byte returns ok=false — the field is omitted upstream,
// never published raw (R7).
func ParseModeReply(data []byte) (mode string, filter byte, ok bool, err error) {
	if len(data) != 2 {
		return "", 0, false, fmt.Errorf("civ: mode reply must be 2 bytes, got %d", len(data))
	}
	mode, ok = ModeFromByte(data[0])
	if !ok {
		return "", data[1], false, nil
	}
	return mode, data[1], true, nil
}

// CmdReadSatelliteMode builds `16 5A` (no data).
func CmdReadSatelliteMode() []byte {
	return BuildFrame(CivCmdPreamp, []byte{SubSatelliteMode})
}

// CmdReadSMeter / CmdReadSWR / CmdReadALC build `15 02/12/13`.
func CmdReadSMeter() []byte { return BuildFrame(CivCmdReadMeter, []byte{SubSMeter}) }
func CmdReadSWR() []byte    { return BuildFrame(CivCmdReadMeter, []byte{SubSWR}) }
func CmdReadALC() []byte    { return BuildFrame(CivCmdReadMeter, []byte{SubALC}) }

// ParseMeter decodes an 0-255 meter value (S-meter: S9 = 120). Real
// firmware answers `15 <sub> <hi> <lo>` (two bytes, bench 2026-09-20) as
// four BCD digits "0000".."0255" — `01 20` is 120 (S9), NOT 0x0120 = 288.
// The fake's single-byte legacy form is still accepted as a plain value.
func ParseMeter(data []byte) (int, error) {
	switch len(data) {
	case 1:
		return int(data[0]), nil
	case 2:
		v := 0
		for i, b := range data {
			hi, lo := int(b>>4), int(b&0x0f)
			if hi > 9 || lo > 9 {
				return 0, fmt.Errorf("civ: invalid meter BCD digit in byte %d (%02x)", i, b)
			}
			v = v*100 + hi*10 + lo
		}
		return v, nil
	default:
		return 0, fmt.Errorf("civ: meter reply must be 1-2 bytes, got %d", len(data))
	}
}

// CmdSetTransceive builds `1A 05 0127` / `1A 05 0126` (on/off) — enables
// the radio's unsolicited transceive broadcasts so /state updates without
// polling (deploy gate 3's CI-V Transceive prerequisite, settable in the
// radio menu; the bridge sets it once per session as belt-and-braces).
func CmdSetTransceive(on bool) []byte {
	v := byte(0x26)
	if on {
		v = 0x27
	}
	return BuildFrame(CivCmdSetTransceive, []byte{SubTransceiveToggle, 0x01, v})
}
