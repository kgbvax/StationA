package main

// TLS for the web channel. With -tls-cert and -tls-key set, the bridge serves
// HTTPS (and wss:// on /mqtt) on its one port. A plain-HTTP request on the same
// port gets a 308 redirect to https://, so old http://scmino:8091/ bookmarks keep
// working. The certificate comes from the station CA on bunt through ACME
// (lego, TLS-ALPN-01, see ../../pki/README.md); the renewal replaces the files
// on disk and the next handshake picks them up, so no restart is needed.

import (
	"bufio"
	"crypto/tls"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"sync"
	"time"
)

// certReloader loads the key pair and reloads it when either file changes.
// A failed reload keeps the previous pair, so a half-written renewal never
// takes the console down.
type certReloader struct {
	certPath, keyPath string

	mu        sync.Mutex
	cert      *tls.Certificate
	certMod   time.Time
	keyMod    time.Time
	lastCheck time.Time
}

// reloadCheckInterval bounds the stat calls to one pair per interval.
const reloadCheckInterval = 10 * time.Second

func newCertReloader(certPath, keyPath string) (*certReloader, error) {
	r := &certReloader{certPath: certPath, keyPath: keyPath}
	if err := r.load(); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *certReloader) load() error {
	cs, err := os.Stat(r.certPath)
	if err != nil {
		return err
	}
	ks, err := os.Stat(r.keyPath)
	if err != nil {
		return err
	}
	c, err := tls.LoadX509KeyPair(r.certPath, r.keyPath)
	if err != nil {
		return err
	}
	r.cert, r.certMod, r.keyMod = &c, cs.ModTime(), ks.ModTime()
	return nil
}

func (r *certReloader) GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if time.Since(r.lastCheck) >= reloadCheckInterval {
		r.lastCheck = time.Now()
		cs, cerr := os.Stat(r.certPath)
		ks, kerr := os.Stat(r.keyPath)
		if cerr == nil && kerr == nil && (!cs.ModTime().Equal(r.certMod) || !ks.ModTime().Equal(r.keyMod)) {
			if err := r.load(); err != nil {
				log.Printf("tls: reload %s: %v (keeping the previous certificate)", r.certPath, err)
			} else {
				log.Printf("tls: reloaded %s", r.certPath)
			}
		}
	}
	return r.cert, nil
}

// chanListener is a net.Listener fed by the sniffing accept loop.
type chanListener struct {
	addr  net.Addr
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

func newChanListener(addr net.Addr) *chanListener {
	return &chanListener{addr: addr, conns: make(chan net.Conn), done: make(chan struct{})}
}

func (l *chanListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *chanListener) Close() error   { l.once.Do(func() { close(l.done) }); return nil }
func (l *chanListener) Addr() net.Addr { return l.addr }

func (l *chanListener) put(c net.Conn) {
	select {
	case l.conns <- c:
	case <-l.done:
		c.Close()
	}
}

// peekedConn replays the bytes the sniffer read.
type peekedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *peekedConn) Read(p []byte) (int, error) { return c.r.Read(p) }

// sniffTimeout bounds how long a new connection may stay silent before the
// first byte decides between TLS and plain HTTP.
const sniffTimeout = 10 * time.Second

// splitTLS accepts from ln and routes each connection by its first byte: 0x16
// (TLS handshake record) to tlsL, anything else to plainL. Each sniff runs in
// its own goroutine so a silent client never blocks the accept loop.
func splitTLS(ln net.Listener, tlsL, plainL *chanListener) error {
	for {
		c, err := ln.Accept()
		if err != nil {
			tlsL.Close()
			plainL.Close()
			return err
		}
		go func() {
			_ = c.SetReadDeadline(time.Now().Add(sniffTimeout))
			br := bufio.NewReader(c)
			b, err := br.Peek(1)
			_ = c.SetReadDeadline(time.Time{})
			if err != nil {
				c.Close()
				return
			}
			pc := &peekedConn{Conn: c, r: br}
			if b[0] == 0x16 {
				tlsL.put(pc)
			} else {
				plainL.put(pc)
			}
		}()
	}
}

// redirectToHTTPS sends a plain-HTTP request to the same host, port and path
// over https. 308 keeps the method.
func redirectToHTTPS(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "https://"+r.Host+r.URL.RequestURI(), http.StatusPermanentRedirect)
}

// serveTLSAndRedirect serves handler over TLS on addr and redirects plain HTTP
// on the same port.
func serveTLSAndRedirect(addr, certPath, keyPath string, handler http.Handler) error {
	rl, err := newCertReloader(certPath, keyPath)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	return serveSplit(ln, rl, handler)
}

func serveSplit(ln net.Listener, rl *certReloader, handler http.Handler) error {
	tlsL, plainL := newChanListener(ln.Addr()), newChanListener(ln.Addr())
	cfg := &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: rl.GetCertificate}

	errc := make(chan error, 3)
	go func() { errc <- splitTLS(ln, tlsL, plainL) }()
	go func() {
		srv := &http.Server{Handler: handler, ReadHeaderTimeout: 15 * time.Second}
		errc <- srv.Serve(tls.NewListener(tlsL, cfg))
	}()
	go func() {
		srv := &http.Server{Handler: http.HandlerFunc(redirectToHTTPS), ReadHeaderTimeout: 15 * time.Second}
		errc <- srv.Serve(plainL)
	}()
	err := <-errc
	if errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}
