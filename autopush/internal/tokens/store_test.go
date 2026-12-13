// SPDX-License-Identifier: AGPL-3.0-or-later

package tokens

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC)

func hexTok(n int) string { return fmt.Sprintf("%064x", n) }

func TestApplyNewDeviceSurvivesJSONRoundTrip(t *testing.T) {
	var s Store
	s.Apply(Upload{DeviceID: "phone-1", Environment: "sandbox", PushToStartToken: hexTok(1), UpdateTokens: []string{hexTok(2)}}, t0)

	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var got Store
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Devices) != 1 {
		t.Fatalf("devices = %d, want 1", len(got.Devices))
	}
	d := got.Devices[0]
	if d.ID != "phone-1" || d.Environment != "sandbox" || d.StartToken != hexTok(1) ||
		!slices.Equal(d.UpdateTokens, []string{hexTok(2)}) || !d.UploadedAt.Equal(t0) {
		t.Fatalf("device after round trip = %+v", d)
	}
}

func TestApplyNinthDeviceRemovesOldest(t *testing.T) {
	var s Store
	// Upload times out of order, so the oldest is not the first entry.
	for i := 0; i < MaxDevices; i++ {
		at := t0.Add(time.Duration(i+1) * time.Minute)
		if i == 3 {
			at = t0
		}
		s.Apply(Upload{DeviceID: fmt.Sprintf("d%d", i), PushToStartToken: hexTok(i)}, at)
	}
	s.Apply(Upload{DeviceID: "new", PushToStartToken: hexTok(99)}, t0.Add(time.Hour))

	if len(s.Devices) != MaxDevices {
		t.Fatalf("devices = %d, want %d", len(s.Devices), MaxDevices)
	}
	ids := map[string]bool{}
	for _, d := range s.Devices {
		ids[d.ID] = true
	}
	if ids["d3"] {
		t.Fatal("oldest device d3 still stored")
	}
	if !ids["new"] {
		t.Fatal("ninth device not stored")
	}
}

func TestApplyKnownDeviceReplacesTokens(t *testing.T) {
	var s Store
	s.Apply(Upload{DeviceID: "p", PushToStartToken: hexTok(1), UpdateTokens: []string{hexTok(2), hexTok(3)}}, t0)
	s.Apply(Upload{DeviceID: "p", PushToStartToken: hexTok(4), UpdateTokens: []string{hexTok(5)}}, t0.Add(time.Minute))

	if len(s.Devices) != 1 {
		t.Fatalf("devices = %d, want 1", len(s.Devices))
	}
	if !slices.Equal(s.StartTokens(), []string{hexTok(4)}) {
		t.Fatalf("start tokens = %v", s.StartTokens())
	}
	if !slices.Equal(s.UpdateTokens(), []string{hexTok(5)}) {
		t.Fatalf("update tokens = %v", s.UpdateTokens())
	}
	if !s.Devices[0].UploadedAt.Equal(t0.Add(time.Minute)) {
		t.Fatalf("uploaded at = %v", s.Devices[0].UploadedAt)
	}
}

func TestRemoveTokenRemovesStartAndUpdateToken(t *testing.T) {
	var s Store
	s.Apply(Upload{DeviceID: "a", PushToStartToken: hexTok(1), UpdateTokens: []string{hexTok(2), hexTok(3)}}, t0)
	s.Apply(Upload{DeviceID: "b", PushToStartToken: hexTok(4)}, t0)

	s.RemoveToken(hexTok(1))
	s.RemoveToken(hexTok(3))

	if !slices.Equal(s.StartTokens(), []string{hexTok(4)}) {
		t.Fatalf("start tokens = %v", s.StartTokens())
	}
	if !slices.Equal(s.UpdateTokens(), []string{hexTok(2)}) {
		t.Fatalf("update tokens = %v", s.UpdateTokens())
	}
	if d, st, up := s.Counts(); d != 2 || st != 1 || up != 1 {
		t.Fatalf("counts = %d %d %d, want 2 1 1", d, st, up)
	}
}

func TestClearUpdateTokens(t *testing.T) {
	var s Store
	s.Apply(Upload{DeviceID: "a", PushToStartToken: hexTok(1), UpdateTokens: []string{hexTok(2)}}, t0)
	s.ClearUpdateTokens()
	if len(s.UpdateTokens()) != 0 || len(s.StartTokens()) != 1 {
		t.Fatalf("after clear: start %v update %v", s.StartTokens(), s.UpdateTokens())
	}
}
