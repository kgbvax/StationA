// SPDX-License-Identifier: AGPL-3.0-or-later

package apns

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"sync"
	"time"
)

// TokenLifetime is how long one provider token is reused. Apple refuses a
// new token more often than every 20 minutes and refuses tokens older than
// 60 minutes.
const TokenLifetime = 45 * time.Minute

// ParseKey reads an APNs auth key: a PEM file with a PKCS#8 EC P-256 private
// key, as Apple hands it out as a .p8 file.
func ParseKey(pemBytes []byte) (*ecdsa.PrivateKey, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, errors.New("apns key: no PEM block")
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("apns key: %w", err)
	}
	ec, ok := k.(*ecdsa.PrivateKey)
	if !ok || ec.Curve != elliptic.P256() {
		return nil, errors.New("apns key: not an EC P-256 key")
	}
	return ec, nil
}

// Signer makes the ES256 provider tokens for APNs and reuses each one for
// TokenLifetime. It is safe for concurrent use.
type Signer struct {
	key    *ecdsa.PrivateKey
	keyID  string
	teamID string
	now    func() time.Time

	mu       sync.Mutex
	token    string
	issuedAt time.Time
}

// NewSigner returns a Signer for the key with the given Apple key id and
// team id. now is the clock; nil means time.Now.
func NewSigner(key *ecdsa.PrivateKey, keyID, teamID string, now func() time.Time) *Signer {
	if now == nil {
		now = time.Now
	}
	return &Signer{key: key, keyID: keyID, teamID: teamID, now: now}
}

// Token returns the current provider token, and signs a new one when there
// is none or the current one is TokenLifetime old.
func (s *Signer) Token() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if s.token != "" && now.Sub(s.issuedAt) < TokenLifetime {
		return s.token, nil
	}
	tok, err := s.sign(now)
	if err != nil {
		return "", err
	}
	s.token, s.issuedAt = tok, now
	return tok, nil
}

// Invalidate drops the current token, so the next Token call signs a new
// one. Use it after APNs answers ExpiredProviderToken.
func (s *Signer) Invalidate() {
	s.mu.Lock()
	s.token = ""
	s.mu.Unlock()
}

func (s *Signer) sign(now time.Time) (string, error) {
	h, err := json.Marshal(struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}{"ES256", s.keyID})
	if err != nil {
		return "", err
	}
	c, err := json.Marshal(struct {
		Iss string `json:"iss"`
		Iat int64  `json:"iat"`
	}{s.teamID, now.Unix()})
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding
	signing := enc.EncodeToString(h) + "." + enc.EncodeToString(c)
	digest := sha256.Sum256([]byte(signing))
	r, sv, err := ecdsa.Sign(rand.Reader, s.key, digest[:])
	if err != nil {
		return "", fmt.Errorf("apns jwt: %w", err)
	}
	// JWS wants the raw r||s, each padded to 32 bytes, not ASN.1 DER.
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	sv.FillBytes(sig[32:])
	return signing + "." + enc.EncodeToString(sig), nil
}
