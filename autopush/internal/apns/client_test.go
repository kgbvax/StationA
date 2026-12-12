// SPDX-License-Identifier: AGPL-3.0-or-later

package apns

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	testKeyID  = "ABC123DEFG"
	testTeamID = "TEAM123456"
	testTopic  = "codeberg.kgbvax.hfConsole.push-type.liveactivity"
	testToken  = "aabbccddeeff00112233"
)

// testKey makes a fresh P-256 key and its PKCS#8 PEM.
func testKey(t *testing.T) (*ecdsa.PrivateKey, []byte) {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return k, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
}

// seen is one request as the test server received it.
type seen struct {
	path   string
	proto  int
	header http.Header
	body   []byte
}

// reply is what the test server answers to one request.
type reply struct {
	status int
	reason string
}

type fakeAPNs struct {
	mu      sync.Mutex
	seen    []seen
	replies []reply // consumed in order; the last one repeats
}

func (f *fakeAPNs) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.seen = append(f.seen, seen{path: r.URL.Path, proto: r.ProtoMajor, header: r.Header.Clone(), body: b})
	rp := reply{status: 200}
	if len(f.replies) > 0 {
		rp = f.replies[0]
		if len(f.replies) > 1 {
			f.replies = f.replies[1:]
		}
	}
	f.mu.Unlock()
	if rp.status != 200 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(rp.status)
		_ = json.NewEncoder(w).Encode(map[string]string{"reason": rp.reason})
		return
	}
	w.WriteHeader(200)
}

type harness struct {
	fake   *fakeAPNs
	client *Client
	key    *ecdsa.PrivateKey
	now    time.Time
}

func newHarness(t *testing.T, replies ...reply) *harness {
	t.Helper()
	h := &harness{fake: &fakeAPNs{replies: replies}, now: time.Unix(1_800_000_000, 0)}
	srv := httptest.NewUnstartedServer(h.fake)
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)
	key, pemBytes := testKey(t)
	h.key = key
	c, err := New(Config{
		KeyPEM:  pemBytes,
		KeyID:   testKeyID,
		TeamID:  testTeamID,
		Topic:   testTopic,
		BaseURL: srv.URL,
		HTTP:    srv.Client(),
		Now:     func() time.Time { return h.now },
	})
	if err != nil {
		t.Fatal(err)
	}
	h.client = c
	return h
}

func (h *harness) send(t *testing.T, priority int) Result {
	t.Helper()
	return h.client.Send(context.Background(), testToken, priority, []byte(`{"aps":{}}`))
}

func (h *harness) bearer(t *testing.T, i int) string {
	t.Helper()
	h.fake.mu.Lock()
	defer h.fake.mu.Unlock()
	a := h.fake.seen[i].header.Get("Authorization")
	if !strings.HasPrefix(a, "bearer ") {
		t.Fatalf("authorization %q lacks the bearer prefix", a)
	}
	return strings.TrimPrefix(a, "bearer ")
}

func TestUpdateCarriesHeadersAndValidJWT(t *testing.T) {
	h := newHarness(t)
	r := h.send(t, 5)
	if r.Outcome != OK || r.Status != 200 {
		t.Fatalf("result %+v, want OK 200", r)
	}
	s := h.fake.seen[0]
	if s.proto != 2 {
		t.Errorf("protocol HTTP/%d, want HTTP/2", s.proto)
	}
	if s.path != "/3/device/"+testToken {
		t.Errorf("path %q", s.path)
	}
	for k, want := range map[string]string{
		"apns-push-type": "liveactivity",
		"apns-topic":     testTopic,
		"apns-priority":  "5",
	} {
		if got := s.header.Get(k); got != want {
			t.Errorf("header %s = %q, want %q", k, got, want)
		}
	}
	if string(s.body) != `{"aps":{}}` {
		t.Errorf("body %q", s.body)
	}

	jwt := h.bearer(t, 0)
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		t.Fatalf("jwt has %d parts", len(parts))
	}
	var hdr map[string]any
	decodePart(t, parts[0], &hdr)
	if hdr["alg"] != "ES256" || hdr["kid"] != testKeyID {
		t.Errorf("jwt header %v", hdr)
	}
	var claims map[string]any
	decodePart(t, parts[1], &claims)
	if claims["iss"] != testTeamID {
		t.Errorf("jwt iss %v", claims["iss"])
	}
	if iat, ok := claims["iat"].(float64); !ok || int64(iat) != h.now.Unix() {
		t.Errorf("jwt iat %v, want %d", claims["iat"], h.now.Unix())
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		t.Fatalf("signature is not unpadded base64url: %v", err)
	}
	if len(sig) != 64 {
		t.Fatalf("signature has %d bytes, want 64 (r||s)", len(sig))
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	r1 := new(big.Int).SetBytes(sig[:32])
	s1 := new(big.Int).SetBytes(sig[32:])
	if !ecdsa.Verify(&h.key.PublicKey, digest[:], r1, s1) {
		t.Error("signature does not verify with the public key")
	}
}

func decodePart(t *testing.T, part string, v any) {
	t.Helper()
	b, err := base64.RawURLEncoding.DecodeString(part)
	if err != nil {
		t.Fatalf("part %q is not unpadded base64url: %v", part, err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatal(err)
	}
}

func TestPriorityTenIsSent(t *testing.T) {
	h := newHarness(t)
	h.send(t, 10)
	if got := h.fake.seen[0].header.Get("apns-priority"); got != "10" {
		t.Errorf("apns-priority %q", got)
	}
}

func TestJWTReusedFor45Minutes(t *testing.T) {
	h := newHarness(t)
	h.send(t, 5)
	h.now = h.now.Add(44 * time.Minute)
	h.send(t, 5)
	h.now = h.now.Add(2 * time.Minute) // 46 minutes after the first
	h.send(t, 5)
	a, b, c := h.bearer(t, 0), h.bearer(t, 1), h.bearer(t, 2)
	if a != b {
		t.Error("second send within 45 minutes signed a new JWT")
	}
	if c == a {
		t.Error("send after 46 minutes reused the old JWT")
	}
}

func TestOutcomes(t *testing.T) {
	cases := []struct {
		name string
		rep  reply
		want Outcome
	}{
		{"gone", reply{410, "Unregistered"}, TokenGone},
		{"bad device token", reply{400, "BadDeviceToken"}, TokenGone},
		{"not for topic", reply{400, "DeviceTokenNotForTopic"}, TokenGone},
		{"other 400", reply{400, "BadPriority"}, Drop},
		{"too large", reply{413, "PayloadTooLarge"}, Drop},
		{"too many", reply{429, "TooManyRequests"}, Backoff},
		{"unavailable", reply{503, "ServiceUnavailable"}, Backoff},
		{"internal", reply{500, "InternalServerError"}, Backoff},
		{"invalid provider token", reply{403, "InvalidProviderToken"}, Drop},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, tc.rep)
			r := h.send(t, 5)
			if r.Outcome != tc.want {
				t.Errorf("outcome %v, want %v", r.Outcome, tc.want)
			}
			if r.Status != tc.rep.status || r.Reason != tc.rep.reason {
				t.Errorf("result %+v, want status %d reason %q", r, tc.rep.status, tc.rep.reason)
			}
			if len(h.fake.seen) != 1 {
				t.Errorf("%d requests, want 1", len(h.fake.seen))
			}
		})
	}
}

func TestTransportErrorBacksOff(t *testing.T) {
	h := newHarness(t)
	h.client.baseURL = "https://127.0.0.1:1" // nothing listens there
	r := h.send(t, 5)
	if r.Outcome != Backoff || r.Err == nil {
		t.Errorf("result %+v, want Backoff with an error", r)
	}
	if strings.Contains(r.Err.Error(), testToken) {
		t.Errorf("error text holds the device token: %v", r.Err)
	}
}

func TestExpiredProviderTokenRetriesOnceWithNewJWT(t *testing.T) {
	h := newHarness(t, reply{403, "ExpiredProviderToken"}, reply{200, ""})
	r := h.send(t, 5)
	if r.Outcome != OK {
		t.Fatalf("result %+v, want OK after the retry", r)
	}
	if len(h.fake.seen) != 2 {
		t.Fatalf("%d requests, want 2", len(h.fake.seen))
	}
	if h.bearer(t, 0) == h.bearer(t, 1) {
		t.Error("retry reused the expired JWT")
	}
}

func TestExpiredProviderTokenTwiceDrops(t *testing.T) {
	h := newHarness(t, reply{403, "ExpiredProviderToken"})
	r := h.send(t, 5)
	if r.Outcome != Drop || r.Reason != "ExpiredProviderToken" {
		t.Errorf("result %+v, want Drop ExpiredProviderToken", r)
	}
	if len(h.fake.seen) != 2 {
		t.Errorf("%d requests, want exactly 2", len(h.fake.seen))
	}
}

func TestNewRejectsBadKey(t *testing.T) {
	if _, err := New(Config{KeyPEM: []byte("not a key"), KeyID: testKeyID, TeamID: testTeamID, Topic: testTopic}); err == nil {
		t.Error("New accepted a key that is not PEM")
	}
}

func TestHosts(t *testing.T) {
	_, pemBytes := testKey(t)
	for prod, want := range map[bool]string{true: "https://api.push.apple.com", false: "https://api.sandbox.push.apple.com"} {
		c, err := New(Config{KeyPEM: pemBytes, KeyID: testKeyID, TeamID: testTeamID, Topic: testTopic, Production: prod})
		if err != nil {
			t.Fatal(err)
		}
		if c.baseURL != want {
			t.Errorf("production=%v: host %q, want %q", prod, c.baseURL, want)
		}
	}
}
