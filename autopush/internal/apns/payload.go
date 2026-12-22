// SPDX-License-Identifier: AGPL-3.0-or-later

package apns

import (
	"encoding/json"
	"fmt"
	"time"
)

// MaxPayload is the APNs size limit of a Live Activity push body in bytes.
const MaxPayload = 4096

// AttributesType is the Swift type name of the activity attributes.
const AttributesType = "AutoOpAttributes"

// alert is the notification that iOS requires with a start push.
type alert struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

// aps holds the fields of all three events; each builder fills its own.
// All times are integer Unix seconds.
type aps struct {
	Timestamp      int64  `json:"timestamp"`
	Event          string `json:"event"`
	ContentState   any    `json:"content-state"`
	StaleDate      int64  `json:"stale-date,omitempty"`
	DismissalDate  int64  `json:"dismissal-date,omitempty"`
	AttributesType string `json:"attributes-type,omitempty"`
	Attributes     any    `json:"attributes,omitempty"`
	Alert          *alert `json:"alert,omitempty"`
	InputPushToken int    `json:"input-push-token,omitempty"`
}

// UpdatePayload builds the body of an update push. content is the content
// state; its times must already be Unix seconds as numbers.
func UpdatePayload(now time.Time, content any, staleDate time.Time) ([]byte, error) {
	return encode(aps{
		Timestamp:    now.Unix(),
		Event:        "update",
		ContentState: content,
		StaleDate:    staleDate.Unix(),
	})
}

// StartPayload builds the body of a push-to-start push: the update fields
// plus the attributes, the alert iOS shows, and a request for an update
// token.
func StartPayload(now time.Time, content any, staleDate time.Time, attributes any, title, body string) ([]byte, error) {
	return encode(aps{
		Timestamp:      now.Unix(),
		Event:          "start",
		ContentState:   content,
		StaleDate:      staleDate.Unix(),
		AttributesType: AttributesType,
		Attributes:     attributes,
		Alert:          &alert{Title: title, Body: body},
		InputPushToken: 1,
	})
}

// EndPayload builds the body of an end push. iOS removes the card at
// dismissalDate.
func EndPayload(now time.Time, content any, dismissalDate time.Time) ([]byte, error) {
	return encode(aps{
		Timestamp:     now.Unix(),
		Event:         "end",
		ContentState:  content,
		DismissalDate: dismissalDate.Unix(),
	})
}

func encode(a aps) ([]byte, error) {
	b, err := json.Marshal(struct {
		APS aps `json:"aps"`
	}{a})
	if err != nil {
		return nil, fmt.Errorf("apns payload: %w", err)
	}
	if len(b) > MaxPayload {
		return nil, fmt.Errorf("apns payload: %d bytes, limit %d", len(b), MaxPayload)
	}
	return b, nil
}
