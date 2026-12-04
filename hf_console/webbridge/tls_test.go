package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeCert(t *testing.T, dir, cn string) (string, string) {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: cn},
		DNSNames:     []string{cn},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	kd, _ := x509.MarshalECPrivateKey(key)
	cp, kp := filepath.Join(dir, "fullchain.pem"), filepath.Join(dir, "key.pem")
	os.WriteFile(cp, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600)
	os.WriteFile(kp, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kd}), 0o600)
	return cp, kp
}

func TestServeSplitTLSAndRedirect(t *testing.T) {
	dir := t.TempDir()
	cp, kp := writeCert(t, dir, "first.test")
	rl, err := newCertReloader(cp, kp)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "hello") })
	go serveSplit(ln, rl, h)
	addr := ln.Addr().String()

	// Plain HTTP on the TLS port: redirected to https, same host, port and path.
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := noFollow.Get("http://" + addr + "/a?b=1")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusPermanentRedirect || resp.Header.Get("Location") != "https://"+addr+"/a?b=1" {
		t.Fatalf("redirect: %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}

	// HTTPS serves the handler with the loaded certificate.
	tc := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, DisableKeepAlives: true}}
	resp, err = tc.Get("https://" + addr + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "hello" || resp.TLS.PeerCertificates[0].Subject.CommonName != "first.test" {
		t.Fatalf("https: %q cn=%q", body, resp.TLS.PeerCertificates[0].Subject.CommonName)
	}

	// A renewal on disk is picked up by the next handshake after the check interval.
	time.Sleep(10 * time.Millisecond)
	writeCert(t, dir, "second.test")
	future := time.Now().Add(time.Minute)
	os.Chtimes(cp, future, future)
	rl.mu.Lock()
	rl.lastCheck = time.Time{}
	rl.mu.Unlock()
	resp, err = tc.Get("https://" + addr + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if cn := resp.TLS.PeerCertificates[0].Subject.CommonName; cn != "second.test" {
		t.Fatalf("after renewal cn=%q", cn)
	}

	// A broken file keeps the previous pair.
	os.WriteFile(kp, []byte("garbage"), 0o600)
	os.Chtimes(kp, future.Add(time.Minute), future.Add(time.Minute))
	rl.mu.Lock()
	rl.lastCheck = time.Time{}
	rl.mu.Unlock()
	resp, err = tc.Get("https://" + addr + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if cn := resp.TLS.PeerCertificates[0].Subject.CommonName; cn != "second.test" {
		t.Fatalf("after broken renewal cn=%q", cn)
	}
}
