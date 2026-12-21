// SPDX-License-Identifier: AGPL-3.0-or-later

// Package rigctld emulates the Hamlib rigctld network protocol in front of the
// FLEX radio, so loggers and digimode programs (WSJT-X, Log4OM, DXLog, fldigi)
// can use their "Hamlib NET rigctl" rig type against flexbridge.
//
// It speaks the subset those programs use: get/set frequency (VFO A, the slice
// the CAT clients call VFO A), get/set mode, split state, PTT state and the
// `\dump_state` / `\chk_vfo` handshake of Hamlib's netrigctl driver. Short
// commands and the `+` extended form are supported.
//
// Deliberate limits: no PTT. flexbridge never transmits, so `T 1` answers
// RPRT -11 (feature not available) and `T 0` answers RPRT 0. Split cannot be
// set from here (RPRT -11). Only the modes the bus accepts are settable.
//
// Like the other station protocol listeners the server is not authenticated
// (the reviewed no-auth station posture). Sessions are capped and idle ones
// are reaped by a read deadline.
package rigctld

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"flexbridge/internal/bridge"
)

// Rig is the radio surface the server drives. *bridge.Bridge satisfies it.
type Rig interface {
	RigSnapshot() bridge.RigSnapshot
	RigSetFreq(hz int64) error
	RigSetMode(canonical string) error
}

var _ Rig = (*bridge.Bridge)(nil)

// Hamlib error codes (enum rig_errcode_e, negated).
const (
	rprtOK       = 0
	rprtEINVAL   = -1
	rprtENIMPL   = -4
	rprtEREJECT  = -9
	rprtENAVAIL  = -11
	defaultPass  = 2400
	cwPass       = 500
	maxClients   = 16
	idleTimeout  = 5 * time.Minute
	writeTimeout = 5 * time.Second
	acceptPause  = 100 * time.Millisecond
	// modeMaskHF is the Hamlib rmode_t mask of the modes the bridge sets:
	// AM|CW|USB|LSB|RTTY|FM (0x3f) plus PKTLSB|PKTUSB (0xc00).
	modeMaskHF   = "0xc3f"
	hfRangeLowHz = 1_800_000
	hfRangeHiHz  = 54_000_000
)

// Server is the rigctld TCP server.
type Server struct {
	rig  Rig
	info string
	log  *slog.Logger

	ln      atomic.Pointer[net.Listener]
	clients atomic.Int64

	// cmdMu serializes radio-changing commands from all sessions, like the
	// MQTT /cmd worker does: one in-flight command to the radio at a time.
	cmdMu sync.Mutex
}

// New builds the server. info is the text `\get_info` returns.
func New(rig Rig, info string, log *slog.Logger) *Server {
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Server{rig: rig, info: info, log: log}
}

// Clients is the number of connected rigctl clients.
func (s *Server) Clients() int { return int(s.clients.Load()) }

// Addr is the bound address (for tests listening on port 0).
func (s *Server) Addr() net.Addr {
	if p := s.ln.Load(); p != nil {
		return (*p).Addr()
	}
	return nil
}

// ListenAndServe serves until ctx is cancelled or the listener fails
// permanently. Transient accept errors are retried.
func (s *Server) ListenAndServe(ctx context.Context, addr string) error {
	ln, err := s.Listen(addr)
	if err != nil {
		return err
	}
	return s.Serve(ctx, ln)
}

// Listen binds the TCP address. Callers that need a bind failure at startup
// call Listen first and then Serve.
func (s *Server) Listen(addr string) (net.Listener, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	s.ln.Store(&ln)
	return ln, nil
}

// Serve accepts sessions on ln until ctx is cancelled.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	go func() { <-ctx.Done(); ln.Close() }()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if transientAcceptError(err) {
				s.log.Warn("rigctld: transient accept error; retrying", "err", err)
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(acceptPause):
				}
				continue
			}
			return err
		}
		if s.clients.Add(1) > maxClients {
			s.clients.Add(-1)
			s.log.Warn("rigctld: session cap reached; connection closed", "clients", maxClients)
			_ = conn.Close()
			continue
		}
		go s.serveConn(conn)
	}
}

func transientAcceptError(err error) bool {
	if errors.Is(err, syscall.ECONNABORTED) || errors.Is(err, syscall.EMFILE) || errors.Is(err, syscall.ENFILE) {
		return true
	}
	var t interface{ Temporary() bool }
	return errors.As(err, &t) && t.Temporary()
}

func (s *Server) serveConn(conn net.Conn) {
	defer s.clients.Add(-1) // counted by the accept loop
	defer conn.Close()

	remote := conn.RemoteAddr().String()
	s.log.Info("rigctld: client connected", "remote", remote)

	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 1024), 4096)
	for {
		_ = conn.SetReadDeadline(time.Now().Add(idleTimeout))
		if !sc.Scan() {
			if err := sc.Err(); err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
				s.log.Debug("rigctld: session read error", "remote", remote, "err", err)
			}
			return
		}
		line := sc.Text()
		reply, closeConn := s.handle(remote, line)
		if reply != "" {
			_ = conn.SetWriteDeadline(time.Now().Add(writeTimeout))
			if _, err := conn.Write([]byte(reply)); err != nil {
				return
			}
		}
		if closeConn {
			return
		}
	}
}

// Handle decodes one command line and returns the reply (newline-terminated,
// empty for nothing) and whether to close the connection.
func (s *Server) Handle(line string) (string, bool) { return s.handle("", line) }

func (s *Server) handle(remote, line string) (string, bool) {
	fields := strings.Fields(line)
	if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
		return "", false
	}
	ext := false
	cmd := fields[0]
	if strings.HasPrefix(cmd, "+") {
		ext = true
		cmd = cmd[1:]
	}
	cmd = strings.TrimPrefix(cmd, "\\")
	args := fields[1:]
	switch cmd {
	case "V", "set_vfo", "S", "set_split_vfo":
	default:
		// Hamlib clients may put a VFO name before the arguments (`M currVFO USB 0`).
		if len(args) > 0 && isVFOName(args[0]) {
			args = args[1:]
		}
	}

	switch cmd {
	case "f", "get_freq":
		snap := s.rig.RigSnapshot()
		if !snap.Online || snap.VFOHz <= 0 {
			return errReply(ext, "get_freq", rprtEREJECT), false
		}
		return getReply(ext, "get_freq", [][2]string{{"Frequency", strconv.FormatInt(snap.VFOHz, 10)}}), false

	case "F", "set_freq":
		if len(args) < 1 {
			return errReply(ext, "set_freq", rprtEINVAL), false
		}
		f, err := strconv.ParseFloat(strings.ReplaceAll(args[0], ",", "."), 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return errReply(ext, "set_freq", rprtEINVAL), false
		}
		if f < 0 || f > 1e12 {
			return errReply(ext, "set_freq", rprtEINVAL), false
		}
		hz := int64(math.Round(f))
		s.log.Info("rigctld: cmd", "remote", remote, "cmd", "set_freq", "freq_hz", hz)
		s.cmdMu.Lock()
		err = s.rig.RigSetFreq(hz)
		s.cmdMu.Unlock()
		return setReply(ext, "set_freq", args[:1], err), false

	case "m", "get_mode":
		snap := s.rig.RigSnapshot()
		name, pass, ok := hamlibMode(snap)
		if !snap.Online || !ok {
			return errReply(ext, "get_mode", rprtEREJECT), false
		}
		return getReply(ext, "get_mode", [][2]string{{"Mode", name}, {"Passband", strconv.Itoa(pass)}}), false

	case "M", "set_mode":
		if len(args) < 1 {
			return errReply(ext, "set_mode", rprtEINVAL), false
		}
		canon, ok := canonicalMode(args[0])
		if !ok {
			return errReply(ext, "set_mode", rprtEINVAL), false
		}
		s.log.Info("rigctld: cmd", "remote", remote, "cmd", "set_mode", "mode", canon)
		s.cmdMu.Lock()
		err := s.rig.RigSetMode(canon)
		s.cmdMu.Unlock()
		return setReply(ext, "set_mode", args, err), false

	case "v", "get_vfo":
		return getReply(ext, "get_vfo", [][2]string{{"VFO", "VFOA"}}), false

	case "V", "set_vfo":
		if len(args) >= 1 && (args[0] == "VFOA" || args[0] == "currVFO" || args[0] == "Main") {
			return setReply(ext, "set_vfo", args, nil), false
		}
		return errReply(ext, "set_vfo", rprtENAVAIL), false

	case "t", "get_ptt":
		snap := s.rig.RigSnapshot()
		v := "0"
		if snap.TX {
			v = "1"
		}
		return getReply(ext, "get_ptt", [][2]string{{"PTT", v}}), false

	case "T", "set_ptt":
		// flexbridge never keys the radio; "unkey" is trivially true.
		if len(args) >= 1 && args[0] == "0" {
			return setReply(ext, "set_ptt", args, nil), false
		}
		s.log.Warn("rigctld: PTT request refused (no remote TX)", "remote", remote)
		return errReply(ext, "set_ptt", rprtENAVAIL), false

	case "s", "get_split_vfo":
		snap := s.rig.RigSnapshot()
		split, txvfo := "0", "VFOA"
		if snap.Split {
			split, txvfo = "1", "VFOB"
		}
		return getReply(ext, "get_split_vfo", [][2]string{{"Split", split}, {"TX VFO", txvfo}}), false

	case "S", "set_split_vfo":
		// Split cannot be changed from here; "off" is only true when it is off.
		if len(args) >= 1 && args[0] == "0" && !s.rig.RigSnapshot().Split {
			return setReply(ext, "set_split_vfo", args, nil), false
		}
		return errReply(ext, "set_split_vfo", rprtENAVAIL), false

	case "i", "get_split_freq":
		snap := s.rig.RigSnapshot()
		if !snap.Online || snap.TXHz <= 0 {
			return errReply(ext, "get_split_freq", rprtEREJECT), false
		}
		return getReply(ext, "get_split_freq", [][2]string{{"TX Frequency", strconv.FormatInt(snap.TXHz, 10)}}), false

	case "x", "get_split_mode":
		snap := s.rig.RigSnapshot()
		name, pass, ok := hamlibModeOf(snap.TXMode, snap.TXWire)
		if !snap.Online || !ok {
			return errReply(ext, "get_split_mode", rprtEREJECT), false
		}
		return getReply(ext, "get_split_mode", [][2]string{{"TX Mode", name}, {"TX Passband", strconv.Itoa(pass)}}), false

	case "get_lock_mode":
		// rigctld sends a trailing RPRT 0 here even in the short form; the
		// netrigctl client waits for it.
		if ext {
			return getReply(ext, "get_lock_mode", [][2]string{{"Locked", "0"}}), false
		}
		return "0\n" + rprt(rprtOK), false

	case "set_lock_mode":
		return setReply(ext, "set_lock_mode", args, nil), false

	case "get_vfo_info":
		snap := s.rig.RigSnapshot()
		name, pass, ok := hamlibMode(snap)
		if !snap.Online || !ok || snap.VFOHz <= 0 {
			return errReply(ext, "get_vfo_info", rprtEREJECT), false
		}
		split := "0"
		if snap.Split {
			split = "1"
		}
		return getReply(ext, "get_vfo_info", [][2]string{
			{"Freq", strconv.FormatInt(snap.VFOHz, 10)}, {"Mode", name},
			{"Width", strconv.Itoa(pass)}, {"Split", split}, {"SatMode", "0"}}), false

	case "chk_vfo":
		return getReply(ext, "chk_vfo", [][2]string{{"ChkVFO", "0"}}), false

	case "get_powerstat":
		v := "0"
		if s.rig.RigSnapshot().Online {
			v = "1"
		}
		return getReply(ext, "get_powerstat", [][2]string{{"Power Status", v}}), false

	case "_", "get_info":
		return getReply(ext, "get_info", [][2]string{{"Info", s.info}}), false

	case "dump_state":
		return s.dumpState(), false

	case "q", "Q", "quit":
		// Hamlib's netrigctl waits for this reply when it closes.
		return rprt(rprtOK), true

	default:
		return errReply(ext, cmd, rprtENIMPL), false
	}
}

// hamlibMode names the VFO A mode the way Hamlib does, with a passband in Hz.
// The digital modes report as PKTUSB/PKTLSB, what digimode programs ask for.
func hamlibMode(snap bridge.RigSnapshot) (name string, pass int, ok bool) {
	return hamlibModeOf(snap.Mode, snap.Wire)
}

// hamlibModeOf names a slice mode (canonical mode plus the SmartSDR wire
// string) the way Hamlib does, with a passband in Hz.
func hamlibModeOf(mode, wire string) (name string, pass int, ok bool) {
	switch wire {
	case "DIGU":
		return "PKTUSB", defaultPass, true
	case "DIGL":
		return "PKTLSB", defaultPass, true
	}
	switch mode {
	case "usb":
		return "USB", defaultPass, true
	case "lsb":
		return "LSB", defaultPass, true
	case "cw":
		return "CW", cwPass, true
	case "am":
		return "AM", 6000, true
	case "fm":
		return "FM", 15000, true
	case "data":
		return "PKTUSB", defaultPass, true
	}
	return "", 0, false
}

// canonicalMode maps a Hamlib mode name to the mode name RigSetMode takes.
// PKTUSB/PKTLSB select the radio's digital modes (DIGU/DIGL); RTTY maps to
// them too, as SmartSDR has no separate RTTY slice mode. CWR is plain CW.
func canonicalMode(name string) (string, bool) {
	switch strings.ToUpper(name) {
	case "USB":
		return "usb", true
	case "LSB":
		return "lsb", true
	case "PKTUSB", "RTTY":
		return "digu", true
	case "PKTLSB", "RTTYR":
		return "digl", true
	case "CW", "CWR":
		return "cw", true
	case "AM", "SAM":
		return "am", true
	case "FM":
		return "fm", true
	}
	return "", false
}

func rprt(n int) string { return fmt.Sprintf("RPRT %d\n", n) }

// getReply formats a get command: bare values, or the labelled `+` form.
func getReply(ext bool, name string, kv [][2]string) string {
	var b strings.Builder
	if ext {
		b.WriteString(name + ":\n")
		for _, p := range kv {
			b.WriteString(p[0] + ": " + p[1] + "\n")
		}
		b.WriteString(rprt(rprtOK))
		return b.String()
	}
	for _, p := range kv {
		b.WriteString(p[1] + "\n")
	}
	return b.String()
}

// setReply formats a set command result.
func setReply(ext bool, name string, args []string, err error) string {
	code := rprtOK
	if err != nil {
		code = rprtFor(err)
	}
	if ext {
		return name + ": " + strings.Join(args, " ") + "\n" + rprt(code)
	}
	return rprt(code)
}

func errReply(ext bool, name string, code int) string {
	if ext {
		return name + ":\n" + rprt(code)
	}
	return rprt(code)
}

func rprtFor(err error) int {
	switch {
	case errors.Is(err, bridge.ErrRigOffline):
		return rprtEREJECT
	case errors.Is(err, bridge.ErrRigRange), errors.Is(err, bridge.ErrRigMode):
		return rprtEINVAL
	}
	return rprtEREJECT
}

// dumpState answers Hamlib's `\dump_state` (protocol 1) with the HF range and
// the modes the bridge can set (modeMaskHF, data modes included). The layout
// mirrors rigctld 4.x.
func (s *Server) dumpState() string {
	rng := fmt.Sprintf("%d.000000 %d.000000 %s -1 -1 0x17e00007 0x1f\n", hfRangeLowHz, hfRangeHiHz, modeMaskHF)
	var b strings.Builder
	b.WriteString("1\n") // protocol version
	b.WriteString("1\n") // rig model (dummy)
	b.WriteString("0\n") // ITU region
	b.WriteString(rng)   // rx range
	b.WriteString("0 0 0 0 0 0 0\n")
	b.WriteString(strings.Replace(rng, "-1 -1", "5000 100000", 1)) // tx range
	b.WriteString("0 0 0 0 0 0 0\n")
	b.WriteString(modeMaskHF + " 1\n") // tuning steps
	b.WriteString("0 0\n")
	b.WriteString("0xc1c 2400\n0x2 500\n0 0\n")     // filters: SSB, RTTY and PKT 2.4 kHz, CW 500 Hz
	b.WriteString("0\n0\n0\n0\n")                   // max rit, xit, ifshift, announces
	b.WriteString("0\n0\n")                         // preamp, attenuator lists (none)
	b.WriteString("0x0\n0x0\n0x0\n0x0\n0x0\n0x0\n") // get/set func, level, parm
	// Key=value section of protocol 1, closed by "done". No PTT: flexbridge
	// never transmits (ptt_type none), no VFO targeting.
	b.WriteString("vfo_ops=0x0\nptt_type=0x0\ntargetable_vfo=0x0\n")
	b.WriteString("has_set_vfo=1\nhas_get_vfo=1\nhas_set_freq=1\nhas_get_freq=1\n")
	b.WriteString("timeout=0\nrig_model=1\nrigctld_version=flexbridge\ndone\n")
	return b.String()
}

func isVFOName(s string) bool {
	switch s {
	case "currVFO", "VFOA", "VFOB", "VFOC", "Main", "Sub", "TX", "RX", "MainA", "MainB", "SubA", "SubB":
		return true
	}
	return false
}
