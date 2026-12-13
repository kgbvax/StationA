// SPDX-License-Identifier: AGPL-3.0-or-later

package tokens

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

var allowed = []netip.Prefix{
	netip.MustParsePrefix("192.168.1.0/24"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("127.0.0.0/8"),
}

type recorder struct{ got []Upload }

func (r *recorder) submit(u Upload) { r.got = append(r.got, u) }

func newTestHandler(rec *recorder) http.Handler {
	return NewHandler(allowed, "sandbox", rec.submit, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func do(h http.Handler, method, path, remote, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.RemoteAddr = remote
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func validBody() string {
	return `{"device_id":"phone-1","environment":"sandbox","push_to_start_token":"` + hexTok(1) +
		`","update_tokens":["` + hexTok(2) + `"]}`
}

func TestPostValidUploadIsSubmitted(t *testing.T) {
	rec := &recorder{}
	w := do(newTestHandler(rec), http.MethodPost, "/tokens", "192.168.1.20:5000", validBody())
	if w.Code != http.StatusNoContent {
		t.Fatalf("status = %d, body %q", w.Code, w.Body)
	}
	if len(rec.got) != 1 || rec.got[0].DeviceID != "phone-1" || rec.got[0].PushToStartToken != hexTok(1) ||
		len(rec.got[0].UpdateTokens) != 1 {
		t.Fatalf("submitted = %+v", rec.got)
	}
}

func TestPostRefusesBadUploads(t *testing.T) {
	cases := map[string]string{
		"not hex":         `{"device_id":"p","environment":"sandbox","push_to_start_token":"` + strings.Repeat("zz", 32) + `"}`,
		"uppercase hex":   `{"device_id":"p","environment":"sandbox","push_to_start_token":"` + strings.Repeat("AB", 32) + `"}`,
		"odd length":      `{"device_id":"p","environment":"sandbox","push_to_start_token":"` + strings.Repeat("a", 33) + `"}`,
		"too short":       `{"device_id":"p","environment":"sandbox","push_to_start_token":"abcd"}`,
		"other env":       `{"device_id":"p","environment":"production","push_to_start_token":"` + hexTok(1) + `"}`,
		"unknown field":   `{"device_id":"p","environment":"sandbox","push_to_start_token":"` + hexTok(1) + `","extra":1}`,
		"bad device id":   `{"device_id":"a/b","environment":"sandbox"}`,
		"empty device id": `{"device_id":"","environment":"sandbox"}`,
		"duplicate":       `{"device_id":"p","environment":"sandbox","update_tokens":["` + hexTok(2) + `","` + hexTok(2) + `"]}`,
		"bad update":      `{"device_id":"p","environment":"sandbox","update_tokens":["xyz"]}`,
		"nine updates": `{"device_id":"p","environment":"sandbox","update_tokens":["` + hexTok(1) + `","` + hexTok(2) + `","` +
			hexTok(3) + `","` + hexTok(4) + `","` + hexTok(5) + `","` + hexTok(6) + `","` + hexTok(7) + `","` +
			hexTok(8) + `","` + hexTok(9) + `"]}`,
		"not json": `nope`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			rec := &recorder{}
			w := do(newTestHandler(rec), http.MethodPost, "/tokens", "192.168.1.20:5000", body)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", w.Code)
			}
			if len(rec.got) != 0 {
				t.Fatalf("submitted %+v", rec.got)
			}
		})
	}
}

func TestPostFromOutsideIsForbidden(t *testing.T) {
	rec := &recorder{}
	w := do(newTestHandler(rec), http.MethodPost, "/tokens", "203.0.113.5:4000", validBody())
	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", w.Code)
	}
	if len(rec.got) != 0 {
		t.Fatalf("submitted %+v", rec.got)
	}
}

func TestIPv4MappedLANAddressIsAccepted(t *testing.T) {
	rec := &recorder{}
	w := do(newTestHandler(rec), http.MethodPost, "/tokens", "[::ffff:192.168.1.20]:5000", validBody())
	if w.Code != http.StatusNoContent {
		t.Fatalf("status = %d, body %q", w.Code, w.Body)
	}
	if len(rec.got) != 1 {
		t.Fatalf("submitted %d uploads, want 1", len(rec.got))
	}
}

func TestHealth(t *testing.T) {
	w := do(newTestHandler(&recorder{}), http.MethodGet, "/health", "127.0.0.1:1", "")
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"ok":true}` {
		t.Fatalf("status = %d, body %q", w.Code, w.Body)
	}
}

func TestRoutes(t *testing.T) {
	h := newTestHandler(&recorder{})
	if w := do(h, http.MethodGet, "/nope", "127.0.0.1:1", ""); w.Code != http.StatusNotFound {
		t.Fatalf("unknown path status = %d, want 404", w.Code)
	}
	if w := do(h, http.MethodGet, "/tokens", "127.0.0.1:1", ""); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /tokens status = %d, want 405", w.Code)
	}
	if w := do(h, http.MethodPost, "/health", "127.0.0.1:1", ""); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /health status = %d, want 405", w.Code)
	}
}
