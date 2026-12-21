package main

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"

	"codeberg.org/kgbvax/stationa/shared/gs232"

	"wrc-rotator-bridge/internal/lock"
)

// gsSession starts the shared GS-232 server with the wrc adapter and returns
// a send function over one client connection.
func gsSession(t *testing.T, ctrl controller) func(cmd string) string {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := &gs232.Server{Bind: "127.0.0.1", H: gsHandler{ctrl: ctrl, log: log}, Log: log}
	ln, err := srv.Listen()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _ = srv.Serve(ctx, ln) }()
	t.Cleanup(cancel)
	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	r := bufio.NewReader(conn)
	return func(cmd string) string {
		t.Helper()
		if _, err := conn.Write([]byte(cmd + "\r")); err != nil {
			t.Fatal(err)
		}
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		b, err := r.ReadBytes('\r')
		if err != nil {
			t.Fatalf("read reply to %q: %v", cmd, err)
		}
		return string(b)
	}
}

// The HF rotator is azimuth-only: W drives the azimuth and ignores the
// elevation, C reports el 000.
func TestGS232AzimuthOnly(t *testing.T) {
	dev := &fakeController{az: 270}
	send := gsSession(t, dev)
	_ = send("W180 045")
	_ = send("M090")
	if sets := dev.Sets(); len(sets) != 2 || sets[0] != 180 || sets[1] != 90 {
		t.Errorf("sets = %v, want [180 90]", sets)
	}
	if got := send("C2"); got != "+0270+0000\r" {
		t.Errorf("C2 = %q, want +0270+0000\\r", got)
	}
}

// Through the antenna-mode lock gate (as main wires it): in storm, M and W
// never reach the device (the client still gets its ack), while S and C still
// work.
func TestGS232LockedRefusesMovePassesStopAndQuery(t *testing.T) {
	dev := &fakeController{az: 175}
	gate := lock.New(dev, slog.New(slog.NewTextHandler(io.Discard, nil)), nil, 0)
	gate.Apply([]byte(`{"ant_mode":"storm","lock":{"seq":1,"ground":true,"retract":true}}`))
	send := gsSession(t, gate)

	for _, cmd := range []string{"M090", "W180 000"} {
		if got := send(cmd); got != "\r" {
			t.Errorf("%s ack = %q, want \\r", cmd, got)
		}
	}
	if sets := dev.Sets(); len(sets) != 0 {
		t.Errorf("locked M/W reached the device: %v", sets)
	}
	_ = send("S")
	if n := dev.Stops(); n != 1 {
		t.Errorf("S while locked -> stops = %d, want 1 (stop is never refused)", n)
	}
	if got := send("C"); got != "+0175+0000\r" {
		t.Errorf("C while locked = %q, want +0175+0000\\r", got)
	}

	gate.Apply([]byte(`{"ant_mode":"normal"}`))
	_ = send("M090")
	if sets := dev.Sets(); len(sets) != 1 || sets[0] != 90 {
		t.Errorf("M090 after unlock -> sets = %v, want [90]", sets)
	}
}

// Without a valid WRC readback, C reports 000 (the shared server's contract),
// never a fabricated or frozen azimuth.
func TestGS232InvalidReadbackReportsZero(t *testing.T) {
	send := gsSession(t, &fakeController{az: 270, noAz: true})
	if got := send("C2"); got != "+0000+0000\r" {
		t.Errorf("C2 with invalid readback = %q, want +0000+0000\\r", got)
	}
}
