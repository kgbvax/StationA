package civ

import (
	"encoding/binary"
	"net"
	"sync"
	"testing"
	"time"
)

// FakeRadio is an in-process UDP server speaking the IC-9700's control
// stream grammar (kappanhang's controlstream from the radio side), scripted
// per test: refuse logins, stop answering, answer renewals late. It records
// every received packet for byte-exact wire assertions. The client never
// opens the CI-V data stream, so the fake has none.
//
// It lives in the production package (not a _test file) so the radio
// session's tests (internal/radio) drive the same grammar — the spid
// package's in-package Mock is the stationa precedent. Nothing in the
// bridge references it; the linker drops it from release binaries.
type FakeRadio struct {
	t testing.TB

	ctrl *net.UDPConn

	mu          sync.Mutex
	cliCtrl     *net.UDPAddr
	radioSID    uint32
	loginCount  int
	auth02Count int
	renewed     int

	refuseLogin bool          // answer 0x60 with ff ff ff fe
	busyLogin   bool          // answer the login with the 20-byte 81 ff ff ff busy reject
	refuseSess  bool          // answer the stream request with 0x50 ff ff ff
	silent      bool          // stop answering entirely (session-loss rehearsal)
	renewDelay  time.Duration // answer 0x05 token renewals this late (slow-radio rehearsal)

	ctrlPackets [][]byte // every control datagram the client sent
}

func NewFakeRadio(t testing.TB) *FakeRadio {
	t.Helper()
	f := &FakeRadio{t: t, radioSID: 0x11223344}
	var err error
	f.ctrl, err = net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("listen ctrl: %v", err)
	}
	go f.serve()
	t.Cleanup(func() { _ = f.ctrl.Close() })
	return f
}

// Addr returns the fake's control address for Dial.
func (f *FakeRadio) Addr() *net.UDPAddr { return f.ctrl.LocalAddr().(*net.UDPAddr) }

func (f *FakeRadio) serve() {
	buf := make([]byte, 2048)
	for {
		n, from, err := f.ctrl.ReadFromUDP(buf)
		if err != nil {
			return
		}
		pkt := make([]byte, n)
		copy(pkt, buf[:n])
		f.handle(from, pkt)
	}
}

func (f *FakeRadio) ctrlLog() [][]byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([][]byte, len(f.ctrlPackets))
	copy(out, f.ctrlPackets)
	return out
}

// SetRenewDelay makes the fake answer 0x05 token renewals d late (the other
// traffic is unaffected) — a slow or loaded radio.
func (f *FakeRadio) SetRenewDelay(d time.Duration) {
	f.mu.Lock()
	f.renewDelay = d
	f.mu.Unlock()
}

// SetSilent stops (or resumes) every answer — the session-loss rehearsal.
func (f *FakeRadio) SetSilent(v bool) {
	f.mu.Lock()
	f.silent = v
	f.mu.Unlock()
}

// SetRadioSID changes the fake's session ID — the "radio rebooted" script
// (a fresh full re-login must succeed against the new identity).
func (f *FakeRadio) SetRadioSID(sid uint32) {
	f.mu.Lock()
	f.radioSID = sid
	f.mu.Unlock()
}

func (f *FakeRadio) handle(from *net.UDPAddr, pkt []byte) {
	f.mu.Lock()
	f.ctrlPackets = append(f.ctrlPackets, pkt)
	f.cliCtrl = from
	if f.silent {
		f.mu.Unlock()
		return
	}
	radioSID := f.radioSID
	refuseLogin := f.refuseLogin
	refuseSess := f.refuseSess

	var reply []byte
	var replyDelay time.Duration // >0: send reply asynchronously this late
	var posts [][]byte           // datagrams sent right after reply (0xa8 + conninfo)
	switch {
	case prefixEqual(pkt, sigAreYouThere):
		reply = header(sigIAmHere, radioSID, binary.BigEndian.Uint32(pkt[8:12]))
	case prefixEqual(pkt, sigReady):
		reply = header(sigReady, radioSID, binary.BigEndian.Uint32(pkt[8:12]))
	case len(pkt) == 128 && pkt[0] == 0x80:
		// Login answer (wfview form): the tokrequest echo plus the session
		// token — or the explicit ff ff ff fe credential rejection.
		f.loginCount++
		if f.busyLogin {
			// The real radio's stale-login reject (bench 2026-09-20):
			// 20 bytes, type 0x0001, body 81 ff ff ff — then the radio
			// keeps the control connection and pings.
			busy := make([]byte, 20)
			copy(busy, sigBusyReject)
			binary.BigEndian.PutUint32(busy[8:12], radioSID)
			binary.BigEndian.PutUint32(busy[12:16], binary.BigEndian.Uint32(pkt[12:16]))
			copy(busy[16:20], sigBusyBody)
			reply = busy
			break
		}
		ans := make([]byte, 96)
		copy(ans, sigLoginAnswer)
		binary.BigEndian.PutUint32(ans[8:12], radioSID)
		binary.BigEndian.PutUint32(ans[12:16], binary.BigEndian.Uint32(pkt[12:16]))
		if refuseLogin {
			ans[48], ans[49], ans[50], ans[51] = 0xff, 0xff, 0xff, 0xfe
		} else {
			copy(ans[tokRequestOffset:tokRequestOffset+2], pkt[tokRequestOffset:tokRequestOffset+2])
			binary.LittleEndian.PutUint32(ans[tokenOffset:tokenOffset+tokenLen], 0x0badf00d)
		}
		reply = ans
	case len(pkt) == 64 && pkt[0] == 0x40:
		// Auth (first 0x02, renewal/deauth 0x05 / 0x01). Real IC-9700
		// firmware answers the 0x02 with the 0xa8 capabilities packet
		// (echoing the auth fields) — there is no 0x40 auth answer — and
		// then volunteers the 0x90 conninfo. Renewals keep the 0x40 form.
		magic := pkt[21]
		switch magic {
		case 0x02:
			f.auth02Count++
		case 0x05:
			f.renewed++
		}
		if magic == 0x02 && !refuseLogin {
			a8 := make([]byte, 168)
			a8[0] = 0xa8
			copy(a8[0x10:0x14], []byte{0x00, 0x00, 0x00, 0x98})
			a8[0x14] = 0x02
			a8[0x15] = 0x02
			binary.BigEndian.PutUint32(a8[8:12], radioSID)
			binary.BigEndian.PutUint32(a8[12:16], binary.BigEndian.Uint32(pkt[12:16]))
			copy(a8[a8NameOffset:a8NameOffset+32], []byte("IC-9700\x00"))
			posts = append(posts, a8)
			conninfo := make([]byte, 144)
			conninfo[0] = 0x90
			binary.BigEndian.PutUint32(conninfo[8:12], radioSID)
			binary.BigEndian.PutUint32(conninfo[12:16], binary.BigEndian.Uint32(pkt[12:16]))
			posts = append(posts, conninfo)
			break
		}
		ans := make([]byte, 64)
		copy(ans, sigAuthAnswer)
		binary.BigEndian.PutUint32(ans[8:12], radioSID)
		binary.BigEndian.PutUint32(ans[12:16], binary.BigEndian.Uint32(pkt[12:16]))
		ans[21] = magic
		binary.LittleEndian.PutUint32(ans[48:52], 0)
		reply = ans
		if magic == 0x05 {
			replyDelay = f.renewDelay
		}
	case pkt[0] == 0x90 && prefixEqual(pkt, sigRequestAnswer):
		// Request-stream: the radio answers with the 0x50 status (error 0
		// = granted, carrying the CI-V/audio ports; 0xffffffff = refused).
		ans := make([]byte, 80)
		copy(ans, sigStatus)
		binary.BigEndian.PutUint32(ans[8:12], radioSID)
		binary.BigEndian.PutUint32(ans[12:16], binary.BigEndian.Uint32(pkt[12:16]))
		if refuseSess {
			binary.LittleEndian.PutUint32(ans[48:52], 0xffffffff)
		} else {
			binary.LittleEndian.PutUint32(ans[48:52], 0)
			binary.BigEndian.PutUint16(ans[0x42:0x44], uint16(pkt[0x7c+2])<<8|uint16(pkt[0x7c+3]))
			binary.BigEndian.PutUint16(ans[0x46:0x48], uint16(pkt[0x80+2])<<8|uint16(pkt[0x80+3]))
		}
		reply = ans
	case isPing(pkt) && pkt[16] == pingRequest:
		ans := make([]byte, pingLen)
		copy(ans, []byte{0x15, 0x00, 0x00, 0x00, pingFamily, 0x00})
		binary.BigEndian.PutUint32(ans[8:12], radioSID)
		binary.BigEndian.PutUint32(ans[12:16], binary.BigEndian.Uint32(pkt[8:12]))
		binary.LittleEndian.PutUint16(ans[6:8], binary.LittleEndian.Uint16(pkt[6:8]))
		ans[16] = pingReplyFlg
		copy(ans[17:21], pkt[17:21])
		reply = ans
	}
	f.mu.Unlock()

	if reply != nil && replyDelay > 0 {
		r := reply
		time.AfterFunc(replyDelay, func() { _ = f.sendTo(from, r) })
	} else if reply != nil {
		_ = f.sendTo(from, reply)
	}
	for _, p := range posts {
		_ = f.sendTo(from, p)
	}
}

func (f *FakeRadio) sendTo(to *net.UDPAddr, pkt []byte) error {
	if to == nil {
		return nil
	}
	_, err := f.ctrl.WriteToUDP(pkt, to)
	return err
}

// SetRefuseLogin scripts the credential rejection (ff ff ff fe login
// answer) — the wfview-holds / wrong-password rehearsal.
func (f *FakeRadio) SetRefuseLogin(v bool) {
	f.mu.Lock()
	f.refuseLogin = v
	f.mu.Unlock()
}

// SetBusyLogin scripts the 20-byte 81 ff ff ff login rejection real
// IC-9700 firmware sends while its single LAN session is held (bench
// 2026-09-20; undocumented in wfview/kappanhang).
func (f *FakeRadio) SetBusyLogin(v bool) {
	f.mu.Lock()
	f.busyLogin = v
	f.mu.Unlock()
}

// SendControl sends pkt to the client's control socket as is (unsolicited
// radio traffic, e.g. a stray success status mid-session). The SIDs are the
// caller's business.
func (f *FakeRadio) SendControl(pkt []byte) error {
	f.mu.Lock()
	to := f.cliCtrl
	f.mu.Unlock()
	return f.sendTo(to, pkt)
}

// Counts returns the scripted-traffic tallies: logins and 0x05 token
// renewals.
func (f *FakeRadio) Counts() (logins, renewals int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.loginCount, f.renewed
}

// FakeAudio is the radio's audio stream (port 50003): it answers the
// stream's start handshake and pings, remembers the client's audio socket,
// and streams PCM datagrams to it on demand. It keeps every datagram it
// built and serves the client's retransmit requests from that log (the
// radio-side behavior the client's gap healing depends on). A reopened
// stream (CloseAudio + OpenAudio) handshakes again from a new socket; Send
// always targets the latest one.
type FakeAudio struct {
	conn *net.UDPConn

	mu       sync.Mutex
	peer     *net.UDPAddr
	tx       map[uint16][]byte // every datagram built, by seq
	retxReqs int               // retransmit requests received
}

// NewFakeAudio starts the fake audio stream on a loopback port.
func NewFakeAudio(t testing.TB) *FakeAudio {
	t.Helper()
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	a := &FakeAudio{conn: conn, tx: map[uint16][]byte{}}
	go a.serve()
	return a
}

// Port is the audio port to configure on the client.
func (a *FakeAudio) Port() int { return a.conn.LocalAddr().(*net.UDPAddr).Port }

func (a *FakeAudio) serve() {
	buf := make([]byte, 1500)
	for {
		n, from, err := a.conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		pkt := buf[:n]
		var replies [][]byte
		switch {
		case prefixEqual(pkt, sigAreYouThere):
			a.mu.Lock()
			a.peer = from
			a.mu.Unlock()
			replies = append(replies, header(sigIAmHere, 0x1234, binary.BigEndian.Uint32(pkt[8:12])))
		case prefixEqual(pkt, sigReady):
			replies = append(replies, header(sigReady, 0x1234, binary.BigEndian.Uint32(pkt[8:12])))
		case isPing(pkt) && pkt[16] == pingRequest:
			seq, id := parsePingRequest(pkt)
			replies = append(replies, buildPing(0x1234, binary.BigEndian.Uint32(pkt[12:16]), seq, id))
		case prefixEqual(pkt, sigRetransmitSingle):
			replies = a.retransmit(binary.LittleEndian.Uint16(pkt[6:8]), binary.LittleEndian.Uint16(pkt[6:8]))
		case prefixEqual(pkt, sigRetransmitRange) && len(pkt) >= headerLen+4:
			body := pkt[headerLen:]
			replies = a.retransmit(binary.LittleEndian.Uint16(body[0:2]), binary.LittleEndian.Uint16(body[2:4]))
		}
		for _, r := range replies {
			_, _ = a.conn.WriteToUDP(r, from)
		}
	}
}

// retransmit returns the logged datagrams for seqs from..to.
func (a *FakeAudio) retransmit(from, to uint16) [][]byte {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.retxReqs++
	var out [][]byte
	for seq := from; ; seq++ {
		if p, ok := a.tx[seq]; ok {
			out = append(out, p)
		}
		if seq == to {
			return out
		}
	}
}

// Send streams one audio datagram to the client's current audio socket;
// false when no client has opened the stream yet.
func (a *FakeAudio) Send(seq uint16, pcm []byte) bool { return a.send(seq, pcm, false) }

// Withhold logs one audio datagram without sending it: the client sees a
// gap, and only its retransmit request delivers the datagram.
func (a *FakeAudio) Withhold(seq uint16, pcm []byte) bool { return a.send(seq, pcm, true) }

// RetransmitRequests reports how many retransmit requests the fake served.
func (a *FakeAudio) RetransmitRequests() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.retxReqs
}

func (a *FakeAudio) send(seq uint16, pcm []byte, withhold bool) bool {
	p := make([]byte, audioHeaderLen+len(pcm))
	copy(p, sigAudioMain)
	binary.LittleEndian.PutUint16(p[6:8], seq)
	p[16] = 0x80
	binary.BigEndian.PutUint16(p[18:20], seq-1)
	binary.BigEndian.PutUint16(p[22:24], uint16(len(pcm)))
	copy(p[audioHeaderLen:], pcm)
	a.mu.Lock()
	dst := a.peer
	a.tx[seq] = p
	a.mu.Unlock()
	if dst == nil {
		return false
	}
	if !withhold {
		_, _ = a.conn.WriteToUDP(p, dst)
	}
	return true
}
