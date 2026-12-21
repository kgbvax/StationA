// SPDX-License-Identifier: AGPL-3.0-or-later

package preview

import (
	"io"
	"net"
	"testing"
	"time"
)

type nopLog struct{}

func (nopLog) Info(string, ...any) {}
func (nopLog) Warn(string, ...any) {}

// A client whose reader stalls must not stop the ticks to the other clients
// (review 2026-12-21 #73). net.Pipe has no buffer, so the stalled client's
// Write blocks from the first tick on.
func TestAudioFanoutStalledClientDoesNotBlockOthers(t *testing.T) {
	f := newAudioFanout(nopLog{})
	defer f.closeAll()

	stalledSrv, stalledCli := net.Pipe() // nobody reads stalledCli
	defer stalledCli.Close()
	fastSrv, fastCli := net.Pipe()
	defer fastCli.Close()
	f.add(stalledSrv)
	f.add(fastSrv)

	const ticks = 3 * clientQueue // well past the stalled client's queue
	done := make(chan error, 1)
	go func() {
		buf := make([]byte, tickBytes)
		for i := 0; i < ticks; i++ {
			if _, err := io.ReadFull(fastCli, buf); err != nil {
				done <- err
				return
			}
			if buf[0] != byte(i) {
				t.Errorf("tick %d: got marker %d", i, buf[0])
			}
		}
		done <- nil
	}()

	for i := 0; i < ticks; i++ {
		b := make([]byte, tickBytes)
		b[0] = byte(i)
		bcast := make(chan struct{})
		go func() { f.broadcast(b); close(bcast) }()
		select {
		case <-bcast:
		case <-time.After(time.Second):
			t.Fatalf("broadcast blocked at tick %d", i)
		}
		// Pace like the real ticker so the fast client's queue never
		// overflows; only the stalled client's does.
		time.Sleep(time.Millisecond)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("fast client read: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("fast client starved")
	}
}

// A full queue drops its oldest tick and keeps the newest.
func TestAudioFanoutDropsOldest(t *testing.T) {
	f := newAudioFanout(nopLog{})
	ch := make(chan []byte, 2)
	f.clients[nil] = ch // no writer: the queue fills
	for i := 0; i < 4; i++ {
		f.broadcast([]byte{byte(i)})
	}
	if a, b := (<-ch)[0], (<-ch)[0]; a != 2 || b != 3 {
		t.Fatalf("queue = [%d %d], want [2 3]", a, b)
	}
}

// After closeAll, a late client is closed at once.
func TestAudioFanoutAddAfterClose(t *testing.T) {
	f := newAudioFanout(nopLog{})
	f.closeAll()
	srv, cli := net.Pipe()
	f.add(srv)
	if _, err := cli.Read(make([]byte, 1)); err == nil {
		t.Fatal("late client not closed")
	}
}
