// Command hf-console-web serves the Flutter hf_console web build over HTTP and
// forwards MQTT between WebSocket clients and the station broker. The browser
// cannot open raw TCP sockets, so this bridge provides a WebSocket endpoint at
// /mqtt that is byte-forwarded to the MQTT broker's TCP port.
package main

import (
	"flag"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

var (
	listenAddr = flag.String("listen", "0.0.0.0:8091", "HTTP listen address")
	brokerAddr = flag.String("mqtt-broker", "scmino:1883", "MQTT broker TCP address (station broker on scmino)")
	webRoot    = flag.String("web-root", "/opt/hf-console-web/build/web", "directory containing the Flutter web build")
	tlsCert    = flag.String("tls-cert", "", "PEM certificate chain; with -tls-key the port serves HTTPS and redirects plain HTTP")
	tlsKey     = flag.String("tls-key", "", "PEM private key for -tls-cert")
)

var upgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 4096,
	// The browser's mqtt_client requests the "mqtt" subprotocol; per RFC 6455
	// the browser FAILS the connection unless the server echoes a protocol it
	// offered. Without this, every browser WebSocket dies right after the
	// upgrade while raw clients (no subprotocol) work — exactly the
	// "MQTT link down" signature.
	Subprotocols: []string{"mqtt"},
	// CheckOrigin is left nil: gorilla then accepts a request without an
	// Origin header (raw clients) or one whose host equals the request host.
	// The page is always same-origin (it derives the /mqtt URL from
	// Uri.base), so this costs nothing, and a foreign web page open in a LAN
	// browser can no longer open a raw pipe to the station broker.
}

// maxFrameBytes bounds one WebSocket message from the browser. gorilla's
// default is unlimited, and ReadMessage buffers a whole frame in memory, so
// one huge frame could exhaust the memory of the Pi. The largest console
// publish is a /cmd of well under 1 KiB.
const maxFrameBytes = 256 << 10

func main() {
	flag.Parse()

	root := http.Dir(*webRoot)
	http.Handle("/", revalidate(precompressed(root, http.FileServer(root))))
	http.HandleFunc("/mqtt", mqttHandler(*brokerAddr))

	if *tlsCert != "" || *tlsKey != "" {
		if *tlsCert == "" || *tlsKey == "" {
			log.Fatalf("-tls-cert and -tls-key go together")
		}
		log.Printf("hf-console-web listening on %s (https, plain http redirects), serving %s, broker %s, cert %s",
			*listenAddr, *webRoot, *brokerAddr, *tlsCert)
		if err := serveTLSAndRedirect(*listenAddr, *tlsCert, *tlsKey, http.DefaultServeMux); err != nil {
			log.Fatalf("listen: %v", err)
		}
		return
	}
	log.Printf("hf-console-web listening on %s, serving %s, broker %s", *listenAddr, *webRoot, *brokerAddr)
	if err := http.ListenAndServe(*listenAddr, nil); err != nil {
		log.Fatalf("listen: %v", err)
	}
}

// revalidate makes browsers re-check every static file on each load. The file
// server sends Last-Modified but no Cache-Control, so browsers applied
// heuristic caching and kept running the previous main.dart.js for minutes
// after a deploy (2026-10-02: a fixed build was live but the open tab still
// ran the broken one). no-cache costs one conditional request per file; an
// unchanged file answers 304.
func revalidate(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		h.ServeHTTP(w, r)
	})
}

// precompressed serves <path>.gz with Content-Encoding: gzip when the browser
// accepts gzip and deploy.sh wrote that file next to the original. The Go file
// server compresses nothing, and the large files compress well (main.dart.js
// 3.3 MB to 0.95 MB, canvaskit.wasm 7.3 MB to 2.9 MB). Requests without a .gz
// sibling, and directory requests, go to next unchanged.
func precompressed(root http.FileSystem, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if strings.HasSuffix(p, "/") || strings.HasSuffix(p, ".gz") {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Add("Vary", "Accept-Encoding")
		if !acceptsGzip(r.Header.Get("Accept-Encoding")) {
			next.ServeHTTP(w, r)
			return
		}
		f, err := root.Open(p + ".gz")
		if err != nil {
			next.ServeHTTP(w, r)
			return
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil || st.IsDir() {
			next.ServeHTTP(w, r)
			return
		}
		ctype := mime.TypeByExtension(path.Ext(p))
		if ctype == "" {
			ctype = "application/octet-stream"
		}
		w.Header().Set("Content-Type", ctype)
		w.Header().Set("Content-Encoding", "gzip")
		// ServeContent answers conditional requests with 304 from the .gz
		// modification time, so revalidation still costs one small request.
		http.ServeContent(w, r, p, st.ModTime(), f)
	})
}

// acceptsGzip reports whether an Accept-Encoding header allows gzip. It honours
// an explicit "gzip;q=0" refusal.
func acceptsGzip(header string) bool {
	for _, part := range strings.Split(header, ",") {
		name, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		if !strings.EqualFold(strings.TrimSpace(name), "gzip") {
			continue
		}
		q := strings.ReplaceAll(params, " ", "")
		return q != "q=0" && q != "q=0.0" && q != "q=0.00" && q != "q=0.000"
	}
	return false
}

// mqttHandler returns the /mqtt handler for the broker at address broker.
func mqttHandler(broker string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { handleMQTT(w, r, broker) }
}

// handleMQTT upgrades the HTTP request to a WebSocket and then copies bytes
// bidirectionally to the MQTT broker. No MQTT framing is performed here; the
// browser's mqtt_client sends raw MQTT packets over the WebSocket and the
// broker speaks raw MQTT over TCP.
func handleMQTT(w http.ResponseWriter, r *http.Request, broker string) {
	ws, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("websocket upgrade: %v", err)
		return
	}
	defer ws.Close()

	conn, err := net.Dial("tcp", broker)
	if err != nil {
		log.Printf("broker connect %s: %v", broker, err)
		return
	}
	defer conn.Close()

	relay(ws, conn)
}

// relay copies bytes both ways between the WebSocket and the broker
// connection until one side ends. When either direction ends, it closes both
// connections, so the other direction's blocked read returns at once: a
// broker restart drops the browser at once (it reconnects), and a vanished
// browser frees the broker connection without waiting for TCP keep-alive.
func relay(ws *websocket.Conn, conn net.Conn) {
	ws.SetReadLimit(maxFrameBytes)

	var once sync.Once
	closeBoth := func() {
		once.Do(func() {
			conn.Close()
			ws.Close()
		})
	}

	var wg sync.WaitGroup
	wg.Add(2)

	// WebSocket -> broker
	go func() {
		defer wg.Done()
		defer closeBoth()
		for {
			mt, data, err := ws.ReadMessage()
			if err != nil {
				if !isCloseError(err) {
					log.Printf("websocket read: %v", err)
				}
				return
			}
			if mt != websocket.BinaryMessage && mt != websocket.TextMessage {
				continue
			}
			if _, err := conn.Write(data); err != nil {
				if !isCloseError(err) {
					log.Printf("broker write: %v", err)
				}
				return
			}
		}
	}()

	// Broker -> WebSocket
	go func() {
		defer wg.Done()
		defer closeBoth()
		buf := make([]byte, 4096)
		for {
			n, err := conn.Read(buf)
			if err != nil {
				if err != io.EOF && !isCloseError(err) {
					log.Printf("broker read: %v", err)
				}
				// Tell the browser the broker side is gone, so it reconnects
				// now instead of after its keep-alive and pong watchdog.
				_ = ws.WriteControl(websocket.CloseMessage,
					websocket.FormatCloseMessage(websocket.CloseGoingAway, "broker connection closed"),
					time.Now().Add(time.Second))
				return
			}
			if n == 0 {
				continue
			}
			if err := ws.WriteMessage(websocket.BinaryMessage, buf[:n]); err != nil {
				if !isCloseError(err) {
					log.Printf("websocket write: %v", err)
				}
				return
			}
		}
	}()

	wg.Wait()
}

func isCloseError(err error) bool {
	if err == nil {
		return false
	}
	return websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) ||
		strings.Contains(err.Error(), "use of closed network connection") ||
		strings.Contains(err.Error(), "broken pipe")
}
