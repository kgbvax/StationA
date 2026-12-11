package gs232

import (
	"bufio"
	"context"
	"net"
	"sync"
	"testing"
	"time"
)

type gotoCall struct {
	az, el float64
	hasEL  bool
}

// fakeHandler records calls and reports canned readbacks. It is
// mutex-guarded: the connection goroutine writes while the test reads.
type fakeHandler struct {
	mu         sync.Mutex
	az, el     float64
	azOK, elOK bool
	gotos      []gotoCall
	stops      int
}

func (f *fakeHandler) Goto(az, el float64, hasEL bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gotos = append(f.gotos, gotoCall{az, el, hasEL})
}

func (f *fakeHandler) Stop() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stops++
}

func (f *fakeHandler) Readback() (float64, float64, bool, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.az, f.el, f.azOK, f.elOK
}

func (f *fakeHandler) calls() ([]gotoCall, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]gotoCall(nil), f.gotos...), f.stops
}

// session starts a server on a free port and returns one connected client.
func session(t *testing.T, h Handler) (net.Conn, *bufio.Reader) {
	t.Helper()
	srv := &Server{Bind: "127.0.0.1", H: h}
	ln, err := srv.Listen()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx, ln) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("Serve did not return after ctx cancel")
		}
	})
	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn, bufio.NewReader(conn)
}

// exchange sends one command and returns the reply up to and including \r.
func exchange(t *testing.T, conn net.Conn, r *bufio.Reader, cmd string) string {
	t.Helper()
	if _, err := conn.Write([]byte(cmd)); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	b, err := r.ReadBytes('\r')
	if err != nil {
		t.Fatalf("read reply to %q: %v", cmd, err)
	}
	return string(b)
}

func TestQueryReportsBothAxes(t *testing.T) {
	conn, r := session(t, &fakeHandler{az: 208, el: 45, azOK: true, elOK: true})
	for _, cmd := range []string{"C\r", "C2\r", "c2\r"} {
		if got := exchange(t, conn, r, cmd); got != "+0208+0045\r" {
			t.Errorf("%q reply = %q, want +0208+0045\\r", cmd, got)
		}
	}
}

// An axis without a valid readback reports 000 — the legacy display needs a
// parseable answer, never a fabricated position.
func TestQueryInvalidReadbackReportsZeros(t *testing.T) {
	conn, r := session(t, &fakeHandler{az: 208, el: 45})
	if got := exchange(t, conn, r, "C\r"); got != "+0000+0000\r" {
		t.Errorf("C reply = %q, want +0000+0000\\r", got)
	}
}

func TestGotoCommands(t *testing.T) {
	h := &fakeHandler{}
	conn, r := session(t, h)
	if got := exchange(t, conn, r, "W123 045\r"); got != "\r" {
		t.Errorf("W reply = %q, want a bare \\r", got)
	}
	if got := exchange(t, conn, r, "M270\r"); got != "\r" {
		t.Errorf("M reply = %q, want a bare \\r", got)
	}
	gotos, _ := h.calls()
	want := []gotoCall{{123, 45, true}, {270, 0, false}}
	if len(gotos) != 2 || gotos[0] != want[0] || gotos[1] != want[1] {
		t.Errorf("gotos = %+v, want %+v", gotos, want)
	}
}

func TestStopSpellings(t *testing.T) {
	h := &fakeHandler{}
	conn, r := session(t, h)
	for _, cmd := range []string{"S\r", "SA\r", "SE\r"} {
		if got := exchange(t, conn, r, cmd); got != "\r" {
			t.Errorf("%q reply = %q, want a bare \\r", cmd, got)
		}
	}
	if _, stops := h.calls(); stops != 3 {
		t.Errorf("stops = %d, want 3", stops)
	}
}

func TestUnknownAndMalformedGetErrorReply(t *testing.T) {
	h := &fakeHandler{}
	conn, r := session(t, h)
	for _, cmd := range []string{"ML\r", "W12\r", "X\r"} {
		if got := exchange(t, conn, r, cmd); got != "?>\r" {
			t.Errorf("%q reply = %q, want ?>\\r", cmd, got)
		}
	}
	if gotos, stops := h.calls(); len(gotos) != 0 || stops != 0 {
		t.Errorf("unknown commands must not act: gotos=%+v stops=%d", gotos, stops)
	}
}

// \r\n-terminated commands leave an empty line, which is skipped; a real
// PstRotator session (query, then move) works over one connection.
func TestSessionWithCRLF(t *testing.T) {
	h := &fakeHandler{az: 30, azOK: true, elOK: true}
	conn, r := session(t, h)
	if got := exchange(t, conn, r, "C2\r\n"); got != "+0030+0000\r" {
		t.Errorf("query = %q, want +0030+0000\\r", got)
	}
	if got := exchange(t, conn, r, "W200 000\r\n"); got != "\r" {
		t.Errorf("W reply = %q, want a bare \\r", got)
	}
	if gotos, _ := h.calls(); len(gotos) != 1 || gotos[0].az != 200 {
		t.Errorf("gotos = %+v, want one goto to 200", gotos)
	}
}
