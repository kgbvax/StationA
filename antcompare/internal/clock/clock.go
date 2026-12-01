// Package clock is the time source of the orchestrator. The real clock sleeps; the
// fake clock advances virtual time in small steps and calls its hooks after each
// step, so a test runs a 90 minute test in milliseconds, deterministically.
package clock

import (
	"context"
	"sync"
	"time"
)

// Clock gives the time and sleeps. Everything that waits in the orchestrator waits
// through Sleep, so a fake clock drives it.
type Clock interface {
	Now() time.Time
	Sleep(ctx context.Context, d time.Duration) error
}

// Real is the wall clock.
type Real struct{}

// Now is time.Now.
func (Real) Now() time.Time { return time.Now() }

// Sleep waits d or until ctx is done.
func (Real) Sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Fake is a virtual clock. Sleep advances time by up to Step at a time and calls
// every hook after each step (the simulated station moves with the clock).
type Fake struct {
	mu    sync.Mutex
	now   time.Time
	step  time.Duration
	hooks []func(time.Time)
}

// NewFake starts a fake clock at start with a 100 ms step.
func NewFake(start time.Time) *Fake { return &Fake{now: start, step: 100 * time.Millisecond} }

// Now is the virtual time.
func (f *Fake) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

// OnAdvance registers a hook that runs after every step, in registration order.
func (f *Fake) OnAdvance(h func(now time.Time)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hooks = append(f.hooks, h)
}

// Sleep advances the virtual time by d (step by step) unless ctx is done.
func (f *Fake) Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	for d > 0 {
		s := min(d, f.step)
		f.mu.Lock()
		f.now = f.now.Add(s)
		now := f.now
		hooks := append([]func(time.Time){}, f.hooks...)
		f.mu.Unlock()
		for _, h := range hooks {
			h(now)
		}
		d -= s
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	return nil
}
