// SPDX-License-Identifier: AGPL-3.0-or-later

package preview

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"vhfcam-restream/internal/config"
)

func testServer(t *testing.T) *Server {
	t.Helper()
	dir := t.TempDir()
	return NewServer(func() config.PreviewConfig {
		c := config.Default().Preview
		c.Dir = dir
		return c
	}, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func get(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestPageAndAsset(t *testing.T) {
	s := testServer(t)
	h := s.Handler()

	rec := get(t, h, "/")
	if rec.Code != 200 {
		t.Fatalf("page status %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "/hls/live.m3u8") || !strings.Contains(body, "/hls.js") {
		t.Errorf("page missing player wiring")
	}

	rec = get(t, h, "/hls.js")
	if rec.Code != 200 {
		t.Fatalf("hls.js status %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Errorf("hls.js content-type %q", ct)
	}
	if rec.Body.Len() < 100000 {
		t.Errorf("hls.js suspiciously small: %d bytes", rec.Body.Len())
	}
}

func TestPlaylistAndSegments(t *testing.T) {
	s := testServer(t)
	h := s.Handler()
	dir := s.cfgFn().Dir

	playlist := "#EXTM3U\n#EXT-X-TARGETDURATION:2\n"
	if err := os.WriteFile(filepath.Join(dir, "live.m3u8"), []byte(playlist), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "seg_00001.ts"), []byte("fakets"), 0644); err != nil {
		t.Fatal(err)
	}

	rec := get(t, h, "/hls/live.m3u8")
	if rec.Code != 200 {
		t.Fatalf("playlist status %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/vnd.apple.mpegurl" {
		t.Errorf("playlist content-type %q", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("playlist cache-control %q", cc)
	}

	rec = get(t, h, "/hls/seg_00001.ts")
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "video/mp2t" {
		t.Errorf("segment: status=%d ct=%q", rec.Code, rec.Header().Get("Content-Type"))
	}

	if rec := get(t, h, "/hls/absent.m3u8"); rec.Code != 404 {
		t.Errorf("missing playlist status %d, want 404", rec.Code)
	}
}

func TestPathTraversalBlocked(t *testing.T) {
	s := testServer(t)
	h := s.Handler()
	secret := filepath.Join(s.cfgFn().Dir, "..", "secret.txt")
	if err := os.WriteFile(secret, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/hls/../secret.txt", "/hls/..%2Fsecret.txt", "/hls/sub/../../secret.txt"} {
		if rec := get(t, h, p); rec.Code == 200 {
			t.Errorf("path %s escaped the preview dir", p)
		}
	}
}

func TestRadioCmdEndpoints(t *testing.T) {
	var mu sync.Mutex
	var got []string
	s := testServer(t)
	s.WithCmd(func(action string) error {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, action)
		return nil
	})
	h := s.Handler()

	for _, action := range []string{"audio_on", "audio_off", "power_on", "yt_start", "yt_stop"} {
		req := httptest.NewRequest(http.MethodPost, "/api/cmd/"+action, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Errorf("POST %s = %d", action, rec.Code)
		}
	}
	mu.Lock()
	if strings.Join(got, ",") != "audio_on,audio_off,power_on,yt_start,yt_stop" {
		t.Errorf("cmdFn got %v", got)
	}
	mu.Unlock()

	// Unknown action -> 404; page still carries the control buttons.
	req := httptest.NewRequest(http.MethodPost, "/api/cmd/self_destruct", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 404 {
		t.Errorf("unknown action status %d, want 404", rec.Code)
	}
	if rec := get(t, h, "/"); !strings.Contains(rec.Body.String(), "btn-power") {
		t.Error("page missing radio control bar")
	}
}

func TestRadioCmdWithoutPublisher(t *testing.T) {
	s := testServer(t) // cmdFn nil
	h := s.Handler()
	req := httptest.NewRequest(http.MethodPost, "/api/cmd/power_on", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("status %d, want 503", rec.Code)
	}
}

func TestRadioStatusEndpoint(t *testing.T) {
	dir := t.TempDir()
	var s *Server
	s = NewServer(func() config.PreviewConfig {
		c := config.Default().Preview
		c.Dir = dir
		return c
	}, nil, slog.New(slog.NewTextHandler(io.Discard, nil))).WithStatus(func() RadioStatus {
		return ComputeStatus(true, true, true, true, true)
	})
	h := s.Handler()

	req := httptest.NewRequest(http.MethodGet, "/api/radio-status", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status endpoint %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{`"bridge_online":true`, `"session_held":true`, `"radio_ready":true`, `"audio_stream":true`, `"hint":""`} {
		if !strings.Contains(body, want) {
			t.Errorf("status body missing %s: %s", want, body)
		}
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("status cache-control %q", cc)
	}
}

func TestRadioStatusEndpointZeroesWithoutSource(t *testing.T) {
	s := testServer(t)
	req := httptest.NewRequest(http.MethodGet, "/api/radio-status", nil)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"bridge_online":false`) {
		t.Errorf("zero status: code=%d body=%s", rec.Code, rec.Body.String())
	}
}

// The indicator decision table: every operator-observable state maps to LED
// states + hint that read truthfully (the standby row is the one this whole
// feature exists for).
func TestComputeStatusTable(t *testing.T) {
	cases := []struct {
		name                                          string
		bridge, held, known, ready, audio             bool
		wantBridge, wantSession, wantRadio, wantAudio string
		wantHintSub                                   string
	}{
		{"all good", true, true, true, true, true, "on", "on", "on", "on", ""},
		{"bridge down", false, false, true, false, false, "off", "unk", "unk", "off", "bridge unreachable"},
		{"no session (free / wfview holds)", true, false, true, false, false, "on", "off", "unk", "off", "no radio session"},
		{"standby: held but deaf", true, true, true, false, false, "on", "on", "warn", "off", "in standby? try Power on"},
		{"ready but no audio", true, true, true, true, false, "on", "on", "on", "off", "no audio arriving"},
		// Serial monitor off (scmino default): radio_responding is never
		// published, so the Radio LED is unknown and audio is the signal.
		{"monitor off, audio flowing", true, true, false, false, true, "on", "on", "unk", "on", ""},
		{"monitor off, no audio", true, true, false, false, false, "on", "on", "unk", "off", "no audio arriving"},
	}
	for _, tc := range cases {
		st := ComputeStatus(tc.bridge, tc.held, tc.known, tc.ready, tc.audio)
		if st.Leds.Bridge != tc.wantBridge || st.Leds.Session != tc.wantSession ||
			st.Leds.Radio != tc.wantRadio || st.Leds.Audio != tc.wantAudio {
			t.Errorf("%s: leds = %+v", tc.name, st.Leds)
		}
		if !strings.Contains(st.Hint, tc.wantHintSub) {
			t.Errorf("%s: hint %q missing %q", tc.name, st.Hint, tc.wantHintSub)
		}
		if tc.wantHintSub == "" && st.Hint != "" {
			t.Errorf("%s: hint %q, want none", tc.name, st.Hint)
		}
		if !tc.known && strings.Contains(st.Hint, "Power on") {
			t.Errorf("%s: hint %q suggests Power on while the radio state is unknown", tc.name, st.Hint)
		}
	}
}

func TestOnlyHLSRequestsCountAsDemand(t *testing.T) {
	n := 0
	s := testServer(t).WithTouch(func() { n++ })
	h := s.Handler()
	get(t, h, "/")
	get(t, h, "/api/radio-status")
	if n != 0 {
		t.Fatalf("page and status polls must not count as demand, got %d touches", n)
	}
	get(t, h, "/hls/live.m3u8")
	if n != 1 {
		t.Fatalf("an /hls/ request must count as demand, got %d touches", n)
	}
}
