// Package memopub holds a recording mqtt.Publisher for unit tests: every
// Publish call is kept in order so a test can assert what a bridge emitted.
package memopub

import "sync"

// Msg is one recorded publish.
type Msg struct {
	Topic    string
	Retained bool
	Payload  []byte
}

// Recorder records every Publish call. It is safe for concurrent use. The
// zero value is ready to use.
type Recorder struct {
	mu   sync.Mutex
	msgs []Msg
}

// New returns an empty Recorder.
func New() *Recorder { return &Recorder{} }

// Publish records the message.
func (r *Recorder) Publish(topic string, retained bool, payload []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.msgs = append(r.msgs, Msg{Topic: topic, Retained: retained, Payload: payload})
	return nil
}

// IsConnected always returns true.
func (r *Recorder) IsConnected() bool { return true }

// Messages returns a copy of the recorded messages.
func (r *Recorder) Messages() []Msg {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Msg, len(r.msgs))
	copy(out, r.msgs)
	return out
}

// Reset clears the recorded messages.
func (r *Recorder) Reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.msgs = nil
}
