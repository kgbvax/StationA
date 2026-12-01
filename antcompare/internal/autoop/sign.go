// Package autoop talks to 75auto (the auto-op logic slot, topic muehle/hf/auto-op)
// over the station bus: it signs and sends the four commands antcompare may use and
// reads the /state, /beat, /status and /meta documents. The contract is
// docs/interfaces/auto-op-mqtt-api.md of 75auto.
package autoop

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

// KeyBytes is the length of the signing key.
const KeyBytes = 32

func encodeString(s string) string {
	var buf bytes.Buffer
	e := json.NewEncoder(&buf)
	e.SetEscapeHTML(false)
	_ = e.Encode(s)
	return strings.TrimSuffix(buf.String(), "\n")
}

// compactValue encodes a command value as compact JSON without HTML escaping, with
// the keys in the order of the Go struct (a map would sort them).
func compactValue(v any) (json.RawMessage, error) {
	if v == nil {
		return nil, nil
	}
	var buf bytes.Buffer
	e := json.NewEncoder(&buf)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := json.Compact(&out, bytes.TrimSpace(buf.Bytes())); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// SignedText is the exact byte string the signature covers:
// {"action":..,"value":<compact json or null>,"ts":..,"cmd_id":..}.
func SignedText(action string, value json.RawMessage, ts, cmdID string) []byte {
	var buf bytes.Buffer
	buf.WriteString(`{"action":`)
	buf.WriteString(encodeString(action))
	buf.WriteString(`,"value":`)
	var v bytes.Buffer
	if len(value) == 0 || json.Compact(&v, value) != nil {
		v.Reset()
		v.WriteString("null")
	}
	buf.Write(v.Bytes())
	buf.WriteString(`,"ts":`)
	buf.WriteString(encodeString(ts))
	buf.WriteString(`,"cmd_id":`)
	buf.WriteString(encodeString(cmdID))
	buf.WriteString(`}`)
	return buf.Bytes()
}

// Sign is the lowercase hex HMAC-SHA256 of the signed text.
func Sign(key []byte, action string, value json.RawMessage, ts, cmdID string) string {
	m := hmac.New(sha256.New, key)
	m.Write(SignedText(action, value, ts, cmdID))
	return hex.EncodeToString(m.Sum(nil))
}

// FormatTS is the ts of a command: RFC 3339 UTC, whole seconds.
func FormatTS(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05Z") }

// NewCmdID is 16 random hex digits.
func NewCmdID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic("autoop: no randomness: " + err.Error())
	}
	return hex.EncodeToString(b)
}

// Marshal builds the /cmd message: the four signed keys in order, then sig. value is
// any JSON-encodable Go value (nil gives null).
func Marshal(key []byte, action string, value any, t time.Time, cmdID string) ([]byte, error) {
	raw, err := compactValue(value)
	if err != nil {
		return nil, err
	}
	ts := FormatTS(t)
	var buf bytes.Buffer
	buf.WriteString(`{"action":`)
	buf.WriteString(encodeString(action))
	buf.WriteString(`,"value":`)
	if len(raw) == 0 {
		buf.WriteString("null")
	} else {
		buf.Write(raw)
	}
	buf.WriteString(`,"ts":`)
	buf.WriteString(encodeString(ts))
	buf.WriteString(`,"cmd_id":`)
	buf.WriteString(encodeString(cmdID))
	buf.WriteString(`,"sig":"`)
	buf.WriteString(Sign(key, action, raw, ts, cmdID))
	buf.WriteString(`"}`)
	return buf.Bytes(), nil
}

// LoadKey reads the key file: 64 hex digits and a newline. The error never carries
// the content.
func LoadKey(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	key, err := hex.DecodeString(strings.TrimSpace(string(b)))
	if err != nil {
		return nil, fmt.Errorf("%s: not hex digits", path)
	}
	if len(key) != KeyBytes {
		return nil, fmt.Errorf("%s: %d bytes, want %d (64 hex digits)", path, len(key), KeyBytes)
	}
	return key, nil
}

// ErrNoKey is returned when the client has no key.
var ErrNoKey = errors.New("auto-op key missing")
