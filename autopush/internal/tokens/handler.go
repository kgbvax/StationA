// SPDX-License-Identifier: AGPL-3.0-or-later

// Package tokens receives the ActivityKit push tokens of the phone over HTTP
// and keeps them for the engine.
package tokens

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"regexp"
)

// maxBody is the largest request body the endpoint reads.
const maxBody = 16 << 10

// maxUpdateTokens is the most update tokens one upload may carry.
const maxUpdateTokens = 8

// Upload is the body of POST /tokens.
type Upload struct {
	DeviceID         string   `json:"device_id"`
	Environment      string   `json:"environment"`
	PushToStartToken string   `json:"push_to_start_token"`
	UpdateTokens     []string `json:"update_tokens"`
}

var (
	deviceIDRE = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	tokenRE    = regexp.MustCompile(`^[0-9a-f]{32,512}$`)
)

type handler struct {
	allowed     []netip.Prefix
	environment string
	submit      func(Upload)
	log         *slog.Logger
}

// NewHandler returns the token endpoint. It answers only requests whose
// source address is inside one of the allowed prefixes; others get 403
// before the body is read. POST /tokens validates an upload, passes it to
// submit, and answers 204; submit must only hand the upload to the engine.
// GET /health answers 200. Token values are never logged.
func NewHandler(allowed []netip.Prefix, environment string, submit func(Upload), log *slog.Logger) http.Handler {
	return &handler{allowed: allowed, environment: environment, submit: submit, log: log}
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !h.allowedSource(r.RemoteAddr) {
		h.log.Warn("token endpoint: refused source", "remote", r.RemoteAddr)
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	switch r.URL.Path {
	case "/tokens":
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		h.postTokens(w, r)
	case "/health":
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}` + "\n"))
	default:
		http.NotFound(w, r)
	}
}

func (h *handler) allowedSource(remote string) bool {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		return false
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	for _, p := range h.allowed {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func (h *handler) postTokens(w http.ResponseWriter, r *http.Request) {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	var u Upload
	if err := dec.Decode(&u); err != nil {
		h.log.Warn("token upload: bad body", "remote", r.RemoteAddr, "err", err)
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	if u.Environment != h.environment {
		h.log.Warn("token upload: wrong environment", "device", u.DeviceID,
			"environment", u.Environment, "relay_environment", h.environment)
		http.Error(w, fmt.Sprintf("environment must be %q", h.environment), http.StatusBadRequest)
		return
	}
	if reason := validate(u); reason != "" {
		h.log.Warn("token upload: refused", "device", u.DeviceID, "reason", reason)
		http.Error(w, reason, http.StatusBadRequest)
		return
	}
	start := 0
	if u.PushToStartToken != "" {
		start = 1
	}
	h.log.Info("token upload", "device", u.DeviceID, "start_tokens", start, "update_tokens", len(u.UpdateTokens))
	h.submit(u)
	w.WriteHeader(http.StatusNoContent)
}

// validate returns a short reason when u is invalid, or "".
func validate(u Upload) string {
	if !deviceIDRE.MatchString(u.DeviceID) {
		return "bad device_id"
	}
	if u.PushToStartToken != "" && !validToken(u.PushToStartToken) {
		return "bad push_to_start_token"
	}
	if len(u.UpdateTokens) > maxUpdateTokens {
		return fmt.Sprintf("more than %d update_tokens", maxUpdateTokens)
	}
	seen := map[string]bool{}
	if u.PushToStartToken != "" {
		seen[u.PushToStartToken] = true
	}
	for _, t := range u.UpdateTokens {
		if !validToken(t) {
			return "bad update token"
		}
		if seen[t] {
			return "duplicate token"
		}
		seen[t] = true
	}
	return ""
}

// validToken reports whether t is lowercase hex of even length, 32 to 512
// characters.
func validToken(t string) bool {
	return len(t)%2 == 0 && tokenRE.MatchString(t)
}
