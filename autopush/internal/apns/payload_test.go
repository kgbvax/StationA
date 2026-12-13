// SPDX-License-Identifier: AGPL-3.0-or-later

package apns

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

type testContent struct {
	State   string `json:"state"`
	EndsAt  int64  `json:"endsAt"`
	Message string `json:"message"`
}

type testAttrs struct {
	Station string `json:"station"`
}

var (
	t0    = time.Unix(1_800_000_000, 0)
	stale = t0.Add(5 * time.Minute)
)

// decodeAPS decodes a body with numbers kept as json.Number, so a test can
// tell an integer from a float or a string.
func decodeAPS(t *testing.T, b []byte) map[string]any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var top map[string]any
	if err := dec.Decode(&top); err != nil {
		t.Fatal(err)
	}
	if len(top) != 1 {
		t.Errorf("top level has keys %v, want only aps", top)
	}
	aps, ok := top["aps"].(map[string]any)
	if !ok {
		t.Fatalf("aps missing in %s", b)
	}
	return aps
}

func wantInt(t *testing.T, aps map[string]any, key string, want int64) {
	t.Helper()
	n, ok := aps[key].(json.Number)
	if !ok {
		t.Fatalf("%s is %T, want a JSON number", key, aps[key])
	}
	if strings.ContainsAny(n.String(), ".eE") {
		t.Fatalf("%s is %s, want an integer", key, n)
	}
	got, _ := n.Int64()
	if got != want {
		t.Errorf("%s = %d, want %d", key, got, want)
	}
}

func TestUpdatePayload(t *testing.T) {
	b, err := UpdatePayload(t0, testContent{State: "running", EndsAt: t0.Add(time.Hour).Unix()}, stale)
	if err != nil {
		t.Fatal(err)
	}
	aps := decodeAPS(t, b)
	if aps["event"] != "update" {
		t.Errorf("event %v", aps["event"])
	}
	wantInt(t, aps, "timestamp", t0.Unix())
	wantInt(t, aps, "stale-date", stale.Unix())
	cs, ok := aps["content-state"].(map[string]any)
	if !ok {
		t.Fatalf("content-state %T", aps["content-state"])
	}
	wantInt(t, cs, "endsAt", t0.Add(time.Hour).Unix())
	if _, ok := aps["alert"]; ok {
		t.Error("an update carries an alert")
	}
}

func TestStartPayload(t *testing.T) {
	b, err := StartPayload(t0, testContent{State: "connecting"}, stale, testAttrs{Station: "bwpc"}, "75auto", "Session started")
	if err != nil {
		t.Fatal(err)
	}
	aps := decodeAPS(t, b)
	if aps["event"] != "start" {
		t.Errorf("event %v", aps["event"])
	}
	if aps["attributes-type"] != "AutoOpAttributes" {
		t.Errorf("attributes-type %v", aps["attributes-type"])
	}
	if a, ok := aps["attributes"].(map[string]any); !ok || a["station"] != "bwpc" {
		t.Errorf("attributes %v", aps["attributes"])
	}
	al, ok := aps["alert"].(map[string]any)
	if !ok || al["title"] != "75auto" || al["body"] != "Session started" {
		t.Errorf("alert %v", aps["alert"])
	}
	wantInt(t, aps, "input-push-token", 1)
	wantInt(t, aps, "timestamp", t0.Unix())
	wantInt(t, aps, "stale-date", stale.Unix())
	if _, ok := aps["content-state"].(map[string]any); !ok {
		t.Errorf("content-state %v", aps["content-state"])
	}
}

func TestEndPayload(t *testing.T) {
	dismiss := t0.Add(15 * time.Minute)
	b, err := EndPayload(t0, testContent{State: "ended"}, dismiss)
	if err != nil {
		t.Fatal(err)
	}
	aps := decodeAPS(t, b)
	if aps["event"] != "end" {
		t.Errorf("event %v", aps["event"])
	}
	wantInt(t, aps, "timestamp", t0.Unix())
	wantInt(t, aps, "dismissal-date", dismiss.Unix())
	if _, ok := aps["content-state"].(map[string]any); !ok {
		t.Errorf("content-state %v", aps["content-state"])
	}
}

func TestPayloadOverLimitIsRefused(t *testing.T) {
	big := testContent{Message: strings.Repeat("x", MaxPayload)}
	if _, err := UpdatePayload(t0, big, stale); err == nil {
		t.Error("update over the limit accepted")
	}
	if _, err := StartPayload(t0, big, stale, testAttrs{}, "t", "b"); err == nil {
		t.Error("start over the limit accepted")
	}
	if _, err := EndPayload(t0, big, stale); err == nil {
		t.Error("end over the limit accepted")
	}
}

func TestPayloadAtLimitIsAccepted(t *testing.T) {
	empty, err := UpdatePayload(t0, testContent{}, stale)
	if err != nil {
		t.Fatal(err)
	}
	fill := MaxPayload - len(empty)
	b, err := UpdatePayload(t0, testContent{Message: strings.Repeat("x", fill)}, stale)
	if err != nil {
		t.Fatalf("payload of %d bytes refused: %v", len(b), err)
	}
	if len(b) != MaxPayload {
		t.Fatalf("payload has %d bytes, test meant %d", len(b), MaxPayload)
	}
	if _, err := UpdatePayload(t0, testContent{Message: strings.Repeat("x", fill+1)}, stale); err == nil {
		t.Error("payload one byte over the limit accepted")
	}
}
