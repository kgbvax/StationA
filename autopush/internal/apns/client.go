// SPDX-License-Identifier: AGPL-3.0-or-later

// Package apns sends ActivityKit Live Activity pushes to Apple Push
// Notification service with token-based (JWT) authentication.
//
// The client posts to /3/device/<token> over HTTP/2 (net/http negotiates it
// over TLS by itself) and maps each answer to an Outcome that tells the
// caller what to do with the token and the push.
package apns

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"
)

// APNs hosts.
const (
	ProductionURL = "https://api.push.apple.com"
	SandboxURL    = "https://api.sandbox.push.apple.com"
)

// maxReply bounds the read of an error answer (Apple's are a few dozen bytes).
const maxReply = 64 << 10

// Config sets up a Client.
type Config struct {
	// KeyPEM is the content of the .p8 auth key file (PKCS#8, EC P-256).
	KeyPEM []byte
	// KeyID is the 10-character id of the auth key.
	KeyID string
	// TeamID is the 10-character Apple team id.
	TeamID string
	// Topic is the bundle id with the ".push-type.liveactivity" suffix.
	Topic string
	// Production selects the production host; false selects the sandbox.
	Production bool

	// BaseURL overrides the host (tests). Empty means the host that
	// Production selects.
	BaseURL string
	// HTTP is the HTTP client. Nil means a client with a 30 s timeout.
	HTTP *http.Client
	// Now is the clock for the provider token. Nil means time.Now.
	Now func() time.Time
}

// Client sends pushes to APNs. It is safe for concurrent use.
type Client struct {
	baseURL string
	topic   string
	http    *http.Client
	signer  *Signer
}

// New parses the key and returns a Client.
func New(cfg Config) (*Client, error) {
	key, err := ParseKey(cfg.KeyPEM)
	if err != nil {
		return nil, err
	}
	if cfg.KeyID == "" || cfg.TeamID == "" || cfg.Topic == "" {
		return nil, errors.New("apns: key id, team id and topic are required")
	}
	base := cfg.BaseURL
	if base == "" {
		base = SandboxURL
		if cfg.Production {
			base = ProductionURL
		}
	}
	hc := cfg.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	return &Client{
		baseURL: base,
		topic:   cfg.Topic,
		http:    hc,
		signer:  NewSigner(key, cfg.KeyID, cfg.TeamID, cfg.Now),
	}, nil
}

// Outcome says what the caller does after a send.
type Outcome int

const (
	// OK: APNs accepted the push (200).
	OK Outcome = iota
	// TokenGone: the device token is no longer valid (410, or 400 with
	// BadDeviceToken or DeviceTokenNotForTopic). Drop the token. A
	// BadDeviceToken often means a token of the other environment, so log
	// the environment.
	TokenGone
	// Drop: APNs refused this push (other 400s, 403, 413). Log it and drop
	// the push; keep the token.
	Drop
	// Backoff: APNs is busy or unreachable (429, 5xx, transport error).
	// Keep the token and retry later.
	Backoff
)

// String names the outcome for logs.
func (o Outcome) String() string {
	switch o {
	case OK:
		return "ok"
	case TokenGone:
		return "token-gone"
	case Drop:
		return "drop"
	case Backoff:
		return "backoff"
	}
	return "outcome(" + strconv.Itoa(int(o)) + ")"
}

// Result is the answer to one send.
type Result struct {
	// Status is the HTTP status; 0 after a transport error.
	Status int
	// Reason is the "reason" of the APNs error answer, empty on 200.
	Reason string
	// Outcome is what the caller does next.
	Outcome Outcome
	// Err is the transport or signing error, nil when APNs answered.
	Err error
}

// Send posts payload as a Live Activity push to the device token with the
// given apns-priority (5 or 10). On 403 ExpiredProviderToken it signs a new
// provider token and sends the request once more.
func (c *Client) Send(ctx context.Context, token string, priority int, payload []byte) Result {
	r := c.send(ctx, token, priority, payload)
	if r.Status == http.StatusForbidden && r.Reason == "ExpiredProviderToken" {
		c.signer.Invalidate()
		r = c.send(ctx, token, priority, payload)
	}
	return r
}

func (c *Client) send(ctx context.Context, token string, priority int, payload []byte) Result {
	jwt, err := c.signer.Token()
	if err != nil {
		return Result{Outcome: Drop, Err: err}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/3/device/"+token, bytes.NewReader(payload))
	if err != nil {
		return Result{Outcome: Drop, Err: err}
	}
	req.Header.Set("authorization", "bearer "+jwt)
	req.Header.Set("apns-push-type", "liveactivity")
	req.Header.Set("apns-topic", c.topic)
	req.Header.Set("apns-priority", strconv.Itoa(priority))
	req.Header.Set("content-type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return Result{Outcome: Backoff, Err: err}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxReply))
	r := Result{Status: resp.StatusCode}
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Reason string `json:"reason"`
		}
		_ = json.Unmarshal(body, &e)
		r.Reason = e.Reason
	}
	r.Outcome = classify(r.Status, r.Reason)
	return r
}

// classify maps an APNs answer to an Outcome.
func classify(status int, reason string) Outcome {
	switch {
	case status == http.StatusOK:
		return OK
	case status == http.StatusGone:
		return TokenGone
	case status == http.StatusBadRequest && (reason == "BadDeviceToken" || reason == "DeviceTokenNotForTopic"):
		return TokenGone
	case status == http.StatusTooManyRequests || status >= 500:
		return Backoff
	default:
		return Drop
	}
}
