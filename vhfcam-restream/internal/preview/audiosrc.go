// SPDX-License-Identifier: AGPL-3.0-or-later

// Radio-audio source for the preview: receives the IC-9700's demodulated
// audio (S16LE 48 kHz mono UDP datagrams from icom9700-radio-bridge) and
// re-publishes it on loopback TCP for the preview ffmpeg.
//
// The silence fill is load-bearing: ffmpeg interleaves inputs, so a quiet
// UDP feed would stall the whole preview (video included) whenever the radio
// session is down. This source therefore ALWAYS writes at a 10 ms cadence —
// real PCM when datagrams arrive, zeros otherwise — making the radio audio
// a constant-rate input the muxer can rely on.
package preview

import (
	"context"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// tickBytes is 10 ms of S16LE mono at 48 kHz.
	audioSampleRate = 48000
	tickInterval    = 10 * time.Millisecond
	tickBytes       = audioSampleRate * 2 / 100
	// maxBuffer bounds the jitter buffer (500 ms); older bytes are dropped —
	// a preview prefers fresh silence over stale audio.
	maxBuffer = audioSampleRate * 2 / 2
)

// AudioSourceStatus tracks whether real radio PCM is arriving (silence-fill
// does not count — zeros are written locally without touching this).
type AudioSourceStatus struct {
	lastRx atomic.Int64 // unix nanos of the last received datagram
}

// Alive reports whether a radio-audio datagram arrived recently.
func (s *AudioSourceStatus) Alive() bool {
	ts := s.lastRx.Load()
	return ts != 0 && time.Since(time.Unix(0, ts)) < 3*time.Second
}

// StartAudioSource binds udpAddr (bridge PCM in), listens on tcpAddr (ffmpeg
// inputs — multiple allowed: every sink ffmpeg gets its own connection) and
// pumps a constant-rate stream to each. Runs until ctx is done; UDP errors
// are logged and retried. status (may be nil) is stamped on every real
// datagram.
func StartAudioSource(ctx context.Context, udpAddr, tcpAddr string, status *AudioSourceStatus, log interface {
	Info(string, ...any)
	Warn(string, ...any)
}) error {
	udp, err := net.ListenPacket("udp", udpAddr)
	if err != nil {
		return err
	}
	defer udp.Close()
	ln, err := net.Listen("tcp", tcpAddr)
	if err != nil {
		return err
	}
	defer ln.Close()
	log.Info("radio audio source listening", "udp", udpAddr, "tcp", tcpAddr)

	// PCM inbox: datagrams land here; the writer drains at its cadence.
	var mu sync.Mutex
	var buf []byte

	go func() {
		buf2 := make([]byte, 2048)
		for {
			n, _, err := udp.ReadFrom(buf2)
			if err != nil {
				select {
				case <-ctx.Done():
					return
				default:
				}
				log.Warn("radio audio udp read", "err", err)
				time.Sleep(time.Second)
				continue
			}
			mu.Lock()
			buf = append(buf, buf2[:n]...)
			if len(buf) > maxBuffer {
				buf = buf[len(buf)-maxBuffer:]
			}
			mu.Unlock()
			if status != nil {
				status.lastRx.Store(time.Now().UnixNano())
			}
		}
	}()

	// Accept loop: multiple ffmpeg inputs are clients here (the YouTube sink
	// and the preview both read the radio audio) — each connection is
	// registered and fanned out to.
	fan := newAudioFanout(log)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				select {
				case <-ctx.Done():
					return
				default:
				}
				time.Sleep(time.Second)
				continue
			}
			fan.add(c)
			log.Info("radio audio client connected", "remote", c.RemoteAddr().String())
		}
	}()

	silence := make([]byte, tickBytes) // zeros
	t := time.NewTicker(tickInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			fan.closeAll()
			return nil
		case <-t.C:
			mu.Lock()
			n := len(buf)
			if n > tickBytes {
				n = tickBytes
			}
			// A fresh slice per tick: client queues hold it after this
			// iteration ends, so it must not alias buf.
			out := make([]byte, 0, tickBytes)
			out = append(out, buf[:n]...)
			buf = buf[n:]
			mu.Unlock()
			out = append(out, silence[:tickBytes-n]...)
			fan.broadcast(out)
		}
	}
}

// clientQueue bounds each client's backlog to 500 ms of ticks. A client that
// falls further behind loses its oldest ticks (an audio gap), never blocks
// the others.
const clientQueue = 50

// audioFanout delivers each tick to every connected ffmpeg input. Each
// client has its own writer goroutine and a bounded queue, so one sink whose
// ffmpeg stops reading (blocked kernel send buffer) cannot stall the
// constant-rate feed of the other sinks. Ticks are queued whole, so a dropped
// tick never splits a sample.
type audioFanout struct {
	log interface {
		Info(string, ...any)
		Warn(string, ...any)
	}
	mu      sync.Mutex
	clients map[net.Conn]chan []byte
	closed  bool
}

func newAudioFanout(log interface {
	Info(string, ...any)
	Warn(string, ...any)
}) *audioFanout {
	return &audioFanout{log: log, clients: make(map[net.Conn]chan []byte)}
}

// add registers c and starts its writer. After closeAll, c is closed at once.
func (f *audioFanout) add(c net.Conn) {
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		c.Close()
		return
	}
	ch := make(chan []byte, clientQueue)
	f.clients[c] = ch
	f.mu.Unlock()
	go f.writer(c, ch)
}

// writer sends queued ticks to c until a write fails or the queue is closed.
func (f *audioFanout) writer(c net.Conn, ch chan []byte) {
	for b := range ch {
		if _, err := c.Write(b); err != nil {
			f.remove(c)
			return
		}
	}
}

// remove drops c after a write error. The queue is left for the garbage
// collector: broadcast only does non-blocking sends to it.
func (f *audioFanout) remove(c net.Conn) {
	f.mu.Lock()
	_, ok := f.clients[c]
	delete(f.clients, c)
	f.mu.Unlock()
	c.Close()
	if ok {
		f.log.Info("radio audio client disconnected", "remote", c.RemoteAddr().String())
	}
}

// broadcast queues b for every client. It never blocks: a full queue drops
// its oldest tick to make room.
func (f *audioFanout) broadcast(b []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, ch := range f.clients {
		select {
		case ch <- b:
			continue
		default:
		}
		select { // full: drop the oldest tick, then retry once
		case <-ch:
		default:
		}
		select {
		case ch <- b:
		default:
		}
	}
}

// closeAll closes every client and stops the writers. Later adds are closed
// at once.
func (f *audioFanout) closeAll() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	for c, ch := range f.clients {
		close(ch)
		c.Close()
		delete(f.clients, c)
	}
}
