package main

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// fakeBroker listens on loopback and hands each accepted connection to the
// test over the returned channel.
func fakeBroker(t *testing.T) (string, <-chan net.Conn) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	conns := make(chan net.Conn, 4)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { c.Close() })
			conns <- c
		}
	}()
	return ln.Addr().String(), conns
}

// startBridge runs handleMQTT against the fake broker and returns the ws URL.
func startBridge(t *testing.T) (string, <-chan net.Conn) {
	t.Helper()
	addr, conns := fakeBroker(t)
	srv := httptest.NewServer(mqttHandler(addr))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http") + "/mqtt", conns
}

func dial(t *testing.T, url string, hdr http.Header) *websocket.Conn {
	t.Helper()
	ws, _, err := websocket.DefaultDialer.Dial(url, hdr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { ws.Close() })
	return ws
}

func accept(t *testing.T, conns <-chan net.Conn) net.Conn {
	t.Helper()
	select {
	case c := <-conns:
		return c
	case <-time.After(2 * time.Second):
		t.Fatal("bridge did not connect to the broker")
		return nil
	}
}

func TestRelayForwardsBothWays(t *testing.T) {
	url, conns := startBridge(t)
	ws := dial(t, url, nil)
	broker := accept(t, conns)

	if err := ws.WriteMessage(websocket.BinaryMessage, []byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	broker.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.ReadFull(broker, buf); err != nil || string(buf) != "ping" {
		t.Fatalf("broker got %q, %v", buf, err)
	}
	if _, err := broker.Write([]byte("pong")); err != nil {
		t.Fatal(err)
	}
	ws.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, data, err := ws.ReadMessage()
	if err != nil || string(data) != "pong" {
		t.Fatalf("browser got %q, %v", data, err)
	}
}

// A broker that closes its side must drop the browser at once, with a close
// frame, not leave the WebSocket open until the browser's next write.
func TestRelayBrokerCloseClosesBrowser(t *testing.T) {
	url, conns := startBridge(t)
	ws := dial(t, url, nil)
	broker := accept(t, conns)
	broker.Close()

	ws.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, _, err := ws.ReadMessage()
	if !websocket.IsCloseError(err, websocket.CloseGoingAway) {
		t.Fatalf("want a going-away close frame, got %v", err)
	}
}

// A browser that goes away must free the broker connection at once.
func TestRelayBrowserCloseClosesBroker(t *testing.T) {
	url, conns := startBridge(t)
	ws := dial(t, url, nil)
	broker := accept(t, conns)
	ws.Close()

	broker.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, err := broker.Read(make([]byte, 1))
	if err != io.EOF {
		t.Fatalf("want EOF on the broker side, got %v", err)
	}
}

// A frame above maxFrameBytes ends the session and never reaches the broker.
func TestRelayRejectsOversizeFrame(t *testing.T) {
	url, conns := startBridge(t)
	ws := dial(t, url, nil)
	broker := accept(t, conns)

	if err := ws.WriteMessage(websocket.BinaryMessage, bytes.Repeat([]byte{'x'}, maxFrameBytes+1)); err != nil {
		t.Fatal(err)
	}
	broker.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, err := broker.Read(make([]byte, 16))
	if n != 0 || err != io.EOF {
		t.Fatalf("want EOF with no bytes on the broker side, got %d bytes, %v", n, err)
	}
}

func TestUpgradeChecksOrigin(t *testing.T) {
	url, _ := startBridge(t)
	host := strings.TrimPrefix(url, "ws://")
	host = strings.TrimSuffix(host, "/mqtt")

	// Same origin and no origin (raw clients) are accepted.
	dial(t, url, http.Header{"Origin": {"http://" + host}})
	dial(t, url, nil)

	// A foreign page is refused.
	_, resp, err := websocket.DefaultDialer.Dial(url, http.Header{"Origin": {"https://evil.example"}})
	if err == nil {
		t.Fatal("cross-origin upgrade was accepted")
	}
	if resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("want 403, got %v", resp)
	}
}
