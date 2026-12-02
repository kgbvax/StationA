// SPDX-License-Identifier: AGPL-3.0-or-later

package restream

import (
	"sync"
	"time"
)

// Demand tracks whether anyone wants a demand-driven sink to run. A sink has
// demand while a holder (for example a recording) is set, or for ttl after the
// last Touch (a page or HLS request). A ttl of zero or less means always on,
// which is the behavior before the preview became demand-driven.
type Demand struct {
	ttlFn func() time.Duration
	now   func() time.Time

	mu      sync.Mutex
	last    time.Time
	holders map[string]bool
	wake    chan struct{}
}

// NewDemand builds a Demand. ttlFn is read on every check, so a config reload
// takes effect at once.
func NewDemand(ttlFn func() time.Duration) *Demand {
	return &Demand{ttlFn: ttlFn, now: time.Now, wake: make(chan struct{}, 1)}
}

func (d *Demand) activeLocked() bool {
	ttl := d.ttlFn()
	if ttl <= 0 || len(d.holders) > 0 {
		return true
	}
	return !d.last.IsZero() && d.now().Sub(d.last) < ttl
}

// Active reports whether the sink should run now.
func (d *Demand) Active() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.activeLocked()
}

// Touch records one request and wakes the supervisor when demand starts.
func (d *Demand) Touch() {
	d.mu.Lock()
	was := d.activeLocked()
	d.last = d.now()
	d.mu.Unlock()
	if !was {
		d.signal()
	}
}

// Hold adds (on) or removes a holder that keeps the sink running.
func (d *Demand) Hold(holder string, on bool) {
	d.mu.Lock()
	was := d.activeLocked()
	if d.holders == nil {
		d.holders = map[string]bool{}
	}
	if on {
		d.holders[holder] = true
	} else {
		delete(d.holders, holder)
		// Releasing a holder starts the idle timer, so the sink does not
		// stop in the same second the recording ends.
		d.last = d.now()
	}
	d.mu.Unlock()
	if on && !was {
		d.signal()
	}
}

// Wake delivers a token when demand goes from absent to present.
func (d *Demand) Wake() <-chan struct{} { return d.wake }

func (d *Demand) signal() {
	select {
	case d.wake <- struct{}{}:
	default:
	}
}
