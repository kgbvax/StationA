// SPDX-License-Identifier: AGPL-3.0-or-later

// Package gs232 is the shared Yaesu GS-232B-compatible TCP server, so legacy
// rotator-control software (PSTRotator, N1MM, …) can drive a station rotator
// directly. It owns the wire grammar and the replies; a small Handler per
// bridge maps the commands onto its rotator. wrc-rotator-bridge (the HF
// rotator, azimuth only) and spid-ercm-rotator-bridge (the sat-ops az/el
// mount) use it.
//
// Supported subset of GS-232B:
//
//	C | C2          query → "+0aaa+0eee\r" (azimuth, elevation; an axis
//	                without a valid readback reports 000, never a guess)
//	Waaa eee        goto azimuth aaa and elevation eee → "\r"
//	Maaa            goto azimuth aaa only → "\r"
//	S | SA | SE     stop → "\r" (every stop spelling halts the rotator — the
//	                safe reading for a legacy client)
//	anything else   "?>\r" (also a malformed W or M)
//
// Commands end at \r or \n. A goto or stop is acknowledged even when the
// rotator refuses it: the wire has no error reply contract, so the Handler
// logs refusals.
package gs232

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"regexp"
	"strconv"
	"strings"
)

// Handler is what a Server drives. Each connection runs on its own
// goroutine, so the methods may be called concurrently.
type Handler interface {
	// Goto receives a W (hasEL true) or M (hasEL false) command.
	Goto(az, el float64, hasEL bool)
	Stop()
	// Readback returns the position for C/C2; an axis without a valid
	// readback sets its ok flag false and is reported as 000.
	Readback() (az, el float64, azOK, elOK bool)
}

// Server is the GS-232B TCP server.
type Server struct {
	Bind string
	Port int
	H    Handler
	Log  *slog.Logger
}

var (
	wRe = regexp.MustCompile(`^W(\d{1,3})\s+(\d+)`)
	mRe = regexp.MustCompile(`^M(\d{1,3})`)
)

func (s *Server) log() *slog.Logger {
	if s.Log == nil {
		return slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return s.Log
}

// Run accepts connections until ctx is done, then returns nil. A listen
// failure is returned so main can exit non-zero or log it.
func (s *Server) Run(ctx context.Context) error {
	ln, err := s.Listen()
	if err != nil {
		return err
	}
	return s.Serve(ctx, ln)
}

// Listen binds the TCP socket. Split from Serve so tests can bind port 0.
func (s *Server) Listen() (net.Listener, error) {
	addr := net.JoinHostPort(s.Bind, strconv.Itoa(s.Port))
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("gs232 listen %s: %w", addr, err)
	}
	s.log().Info("gs232 TCP server up", "addr", ln.Addr().String())
	return ln, nil
}

// Serve accepts connections on ln until ctx is done. It closes ln on return.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			s.log().Warn("gs232 accept error", "err", err)
			continue
		}
		go s.handle(ctx, conn)
	}
}

func (s *Server) handle(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	remote := conn.RemoteAddr().String()
	s.log().Info("gs232 client connected", "remote", remote)
	reader := bufio.NewReader(conn)
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		raw, err := readTerminatedLine(reader)
		if err != nil {
			if err != io.EOF {
				s.log().Warn("gs232 read error", "remote", remote, "err", err)
			}
			return
		}
		line := strings.TrimSpace(strings.ToUpper(raw))
		if line == "" {
			continue
		}
		fmt.Fprint(conn, s.reply(remote, line))
	}
}

// reply executes one command line and returns the wire answer.
func (s *Server) reply(remote, line string) string {
	switch {
	case line == "C" || line == "C2":
		az, el, azOK, elOK := s.H.Readback()
		if !azOK {
			az = 0
		}
		if !elOK {
			el = 0
		}
		return fmt.Sprintf("+0%03d+0%03d\r", int(az), int(el))
	case line == "S" || line == "SA" || line == "SE":
		s.log().Info("gs232 cmd", "remote", remote, "cmd", "stop")
		s.H.Stop()
		return "\r"
	case strings.HasPrefix(line, "W"):
		m := wRe.FindStringSubmatch(line)
		if m == nil {
			break
		}
		az, _ := strconv.ParseFloat(m[1], 64)
		el, _ := strconv.ParseFloat(m[2], 64)
		s.log().Info("gs232 cmd", "remote", remote, "cmd", "goto", "az", az, "el", el)
		s.H.Goto(az, el, true)
		return "\r"
	case strings.HasPrefix(line, "M"):
		m := mRe.FindStringSubmatch(line)
		if m == nil {
			break
		}
		az, _ := strconv.ParseFloat(m[1], 64)
		s.log().Info("gs232 cmd", "remote", remote, "cmd", "goto az", "az", az)
		s.H.Goto(az, 0, false)
		return "\r"
	}
	s.log().Info("gs232 unknown", "remote", remote, "line", line)
	return "?>\r"
}

// readTerminatedLine reads bytes until \r or \n is found (the GS-232
// terminators). It does NOT try to consume a \n following a \r: that would
// require a blocking Peek that deadlocks a client which sends "C\r" then
// waits for the reply. A leftover \n (from \r\n-terminated commands) is read
// on the next pass as an empty line, which the caller skips.
func readTerminatedLine(r *bufio.Reader) (string, error) {
	var sb strings.Builder
	for {
		b, err := r.ReadByte()
		if err != nil {
			return sb.String(), err
		}
		if b == '\r' || b == '\n' {
			return sb.String(), nil
		}
		sb.WriteByte(b)
	}
}
