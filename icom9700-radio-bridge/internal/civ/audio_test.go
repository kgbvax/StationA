// SPDX-License-Identifier: AGPL-3.0-or-later

package civ

import (
	"io"
	"log/slog"
	"net"
	"sync"
	"testing"
	"time"
)

func TestOpenAudioReceivesPCM(t *testing.T) {
	f := NewFakeRadio(t)
	audio := NewFakeAudio(t)

	o := fastOptions(f)
	o.AudioPort = audio.Port()
	cli := dialFake(t, f, o)

	if err := cli.OpenAudio(); err != nil {
		t.Fatalf("OpenAudio: %v", err)
	}
	// Idempotent open.
	if err := cli.OpenAudio(); err != nil {
		t.Fatalf("second OpenAudio: %v", err)
	}

	pcm1 := make([]byte, 556)
	for i := range pcm1 {
		pcm1[i] = byte(i)
	}
	pcm2 := make([]byte, 1364)
	audio.Send(1, pcm1)
	audio.Send(2, pcm2)

	for i, want := range [][]byte{pcm1, pcm2} {
		select {
		case got := <-cli.AudioFrames():
			if string(got) != string(want) {
				t.Errorf("pcm chunk %d: %d bytes, want %d", i, len(got), len(want))
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for pcm chunk %d", i)
		}
	}

	// A gap (seq 3 dropped, 4 arrives) must trigger a retransmit request and
	// still deliver after the buffer's lock timeout.
	audio.Send(4, pcm1)
	select {
	case got := <-cli.AudioFrames():
		if string(got) != string(pcm1) {
			t.Error("post-gap chunk content")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for post-gap chunk")
	}

	// CloseAudio closes the frames channel; AudioFrames reports not-open.
	cli.CloseAudio()
	if ch := cli.AudioFrames(); ch != nil {
		select {
		case _, ok := <-ch:
			if ok {
				t.Error("AudioFrames still delivering after CloseAudio")
			}
		default:
			t.Error("AudioFrames open (not closed) after CloseAudio")
		}
	}
	if cli.audio != nil {
		t.Error("audio stream not cleared after CloseAudio")
	}
}

func TestOpenAudioFailureLeavesSessionAlive(t *testing.T) {
	// AudioPort pointing at a closed socket: OpenAudio fails (handshake
	// timeout), and the control session keeps working.
	f := NewFakeRadio(t)
	o := fastOptions(f)
	o.AudioPort = 1 // nothing listens on port 1
	cli := dialFake(t, f, o)

	if err := cli.OpenAudio(); err == nil {
		t.Fatal("OpenAudio succeeded against a dead port")
	}

	// The control session survives the audio failure.
	select {
	case err := <-cli.Lost:
		t.Fatalf("session lost after audio failure: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
}

// openFakeAudio dials the fake radio and opens the audio stream against a
// fake audio port.
func openFakeAudio(t *testing.T) (*Client, *FakeAudio) {
	t.Helper()
	f := NewFakeRadio(t)
	audio := NewFakeAudio(t)
	o := fastOptions(f)
	o.AudioPort = audio.Port()
	cli := dialFake(t, f, o)
	if err := cli.OpenAudio(); err != nil {
		t.Fatalf("OpenAudio: %v", err)
	}
	return cli, audio
}

// waitPCM reads n PCM chunks from the client or fails after d.
func waitPCM(t *testing.T, cli *Client, n int, d time.Duration) [][]byte {
	t.Helper()
	var out [][]byte
	deadline := time.After(d)
	for len(out) < n {
		select {
		case pcm, ok := <-cli.AudioFrames():
			if !ok {
				t.Fatal("AudioFrames closed")
			}
			out = append(out, pcm)
		case <-deadline:
			t.Fatalf("timed out waiting for %d chunks, got %d", n, len(out))
		}
	}
	return out
}

// TestAudioGapHealed: the fake withholds a datagram; the client must detect
// the gap and request retransmission, after which the chunks arrive in
// order (the plan's packet-loss scenario, rx side).
func TestAudioGapHealed(t *testing.T) {
	cli, audio := openFakeAudio(t)

	chunk := func(b byte) []byte {
		p := make([]byte, 556)
		for i := range p {
			p[i] = b
		}
		return p
	}
	audio.Send(1, chunk(1))
	audio.Withhold(2, chunk(2)) // logged but not sent: the gap
	audio.Send(3, chunk(3))

	got := waitPCM(t, cli, 3, 3*time.Second)
	for i, want := range []byte{1, 2, 3} {
		if got[i][0] != want {
			t.Errorf("chunk %d = %d, want %d (retransmit did not heal the gap in order)", i, got[i][0], want)
		}
	}
	if audio.RetransmitRequests() == 0 {
		t.Error("the client sent no retransmit request for the gap")
	}
}

// TestAudioFloodBounded: a datagram flood must not wedge delivery, grow the
// queues unboundedly or end the session — after the flood the client still
// delivers fresh audio.
//
// The flood overruns the socket and the read queue (more so under -race),
// so any single datagram may be lost for good, and draining the resulting
// gaps takes a while. The test therefore keeps sending fresh marked chunks
// after the flood until one arrives, and asserts boundedness (no session
// loss, delivery resumes) rather than the arrival of one specific datagram
// (review 2026-12-21 #70: the old single-datagram version was flaky under
// -race).
func TestAudioFloodBounded(t *testing.T) {
	cli, audio := openFakeAudio(t)

	pcm := make([]byte, 556)
	for i := 1; i <= 3000; i++ {
		audio.Send(uint16(i), pcm)
	}
	fresh := make([]byte, 556)
	fresh[0] = 0x42
	seq := uint16(3001)
	audio.Send(seq, fresh)
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	deadline := time.After(15 * time.Second)
	for {
		select {
		case got := <-cli.AudioFrames():
			if got[0] == 0x42 {
				select {
				case err := <-cli.Lost:
					t.Fatalf("session lost under flood: %v", err)
				default:
				}
				return
			}
		case err := <-cli.Lost:
			t.Fatalf("session lost under flood: %v", err)
		case <-tick.C:
			seq++
			audio.Send(seq, fresh)
		case <-deadline:
			t.Fatalf("no fresh chunk arrived after the flood (sent up to seq %d)", seq)
		}
	}
}

// TestDeliverAudioRacesCloseAudio: the audio pump delivers while the Run
// goroutine closes and reopens the stream (audio_off, holder TTL expiry).
// deliverAudio must never send on a channel closeAudioLocked just closed:
// a send on a closed channel panics even inside a select with a default
// branch, and the pump has no recover, so the whole bridge would crash.
func TestDeliverAudioRacesCloseAudio(t *testing.T) {
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	c := &Client{log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	a := &udpStream{cli: c, name: "audio", conn: conn, closed: make(chan struct{})}
	c.audio = a
	c.audioFrames = make(chan []byte, 64)

	stop := make(chan struct{})
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pcm := make([]byte, 16)
			for {
				select {
				case <-stop:
					return
				default:
				}
				c.deliverAudio(a, pcm)
			}
		}()
	}
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		c.CloseAudio()
		c.wmu.Lock()
		a.closed = make(chan struct{})
		c.audio = a
		c.audioFrames = make(chan []byte, 64)
		c.wmu.Unlock()
	}
	close(stop)
	wg.Wait()
}
