package mqtt

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sharedmqtt "codeberg.org/kgbvax/stationa/shared/mqtt"

	"hadiscovery/internal/engine"
)

// fakeMessage is a minimal paho.Message for handler tests that never touch a real client.
type fakeMessage struct {
	topic   string
	payload []byte
}

func (m fakeMessage) Duplicate() bool   { return false }
func (m fakeMessage) Qos() byte         { return 0 }
func (m fakeMessage) Retained() bool    { return false }
func (m fakeMessage) Topic() string     { return m.topic }
func (m fakeMessage) MessageID() uint16 { return 0 }
func (m fakeMessage) Payload() []byte   { return m.payload }
func (m fakeMessage) Ack()              {}

// blockingPub blocks every Publish on its release channel, and signals `reached` the first
// time it is entered. It stands in for a slow broker: its Publish blocks indefinitely until
// the test releases it, which is the exact condition that deadlocked paho's inline dispatch
// before the worker fix (the engine publishes synchronously; an inline onMeta would block
// paho's matchAndDispatch goroutine waiting for the PUBACK that the stalled read loop can
// never deliver).
type blockingPub struct {
	release chan struct{}
	reached chan struct{}
	once    sync.Once
	calls   int32
}

func (b *blockingPub) Publish(string, byte, bool, []byte) error {
	atomic.AddInt32(&b.calls, 1)
	b.once.Do(func() { close(b.reached) })
	<-b.release
	return nil
}

// TestOnMetaDefersEngineWork is the regression guard for the live-bus deadlock. onMeta runs
// on paho's matchAndDispatch goroutine (OrderMatters is the default) and must NOT run the
// engine inline, because the engine publishes synchronously and that blocks dispatch after
// the first message. Against the pre-fix code (`c.eng.OnMeta(...)` called directly inside
// onMeta) this test hangs at the first select and fails on timeout; with the worker it
// returns immediately and the deferred publish later runs on the worker goroutine.
func TestOnMetaDefersEngineWork(t *testing.T) {
	pub := &blockingPub{release: make(chan struct{}), reached: make(chan struct{})}
	eng := engine.NewEngine("homeassistant", "")
	eng.SetPub(pub)

	c := &Client{
		eng:  eng,
		site: "s", station: "st", slot: "sl",
		jobs: make(chan func(), 256),
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.ctx, c.cancel = ctx, cancel

	meta := []byte(`{"schema":"1.0","role":"x","expose":{"fields":[{"key":"f","name":"F","type":"string"}]}}`)
	msg := fakeMessage{topic: "s/st/sl/meta", payload: meta}

	// Phase 1 — onMeta must return without waiting for the (blocked) engine publish.
	returned := make(chan struct{})
	go func() {
		c.onMeta(nil, msg)
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(time.Second):
		t.Fatal("onMeta blocked: engine work ran inline on the caller (paho-dispatch) goroutine")
	}
	if got := atomic.LoadInt32(&pub.calls); got != 0 {
		t.Fatalf("engine published during onMeta (%d call(s)); work ran inline, not deferred", got)
	}

	// Phase 2 — the worker drains the queue and runs the deferred engine publish.
	workerDone := make(chan struct{})
	go func() {
		sharedmqtt.RunJobs(ctx, c.jobs)
		close(workerDone)
	}()
	select {
	case <-pub.reached: // worker reached the blocking publish
	case <-time.After(time.Second):
		t.Fatal("worker never reached the deferred engine publish")
	}
	close(pub.release) // let the publish complete
	cancel()           // tell the worker to exit (cancels its ctx)
	select {
	case <-workerDone:
	case <-time.After(time.Second):
		t.Fatal("worker did not exit after ctx cancel")
	}
	if got := atomic.LoadInt32(&pub.calls); got < 1 {
		t.Fatalf("deferred engine work never ran on the worker (publishes=%d)", got)
	}
}

// TestOnHAStatusDefersEngineWork mirrors the above for the homeassistant/status handler:
// it too must not run the engine inline. (OnHAStatus only publishes when slots are known,
// so this asserts the weaker but still-deadlock-relevant property that the handler returns
// promptly and never blocks the caller even with a blocking publisher wired up.)
func TestOnHAStatusDefersEngineWork(t *testing.T) {
	pub := &blockingPub{release: make(chan struct{}), reached: make(chan struct{})}
	eng := engine.NewEngine("homeassistant", "")
	eng.SetPub(pub)

	c := &Client{
		eng:  eng,
		site: "s", station: "st", slot: "sl",
		jobs: make(chan func(), 256),
	}

	returned := make(chan struct{})
	go func() {
		c.onHAStatus(nil, fakeMessage{topic: "homeassistant/status", payload: []byte("online")})
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(time.Second):
		t.Fatal("onHAStatus blocked the caller goroutine")
	}
}

// TestOnConfigFiltersNodePrefix: only discovery configs under this deployment's node ids
// are queued for the engine; the rest of the shared HA tree is dropped on the paho
// goroutine without a job.
func TestOnConfigFiltersNodePrefix(t *testing.T) {
	c := &Client{eng: engine.NewEngine("homeassistant", ""), site: "muehle", jobs: make(chan func(), 8)}
	for _, topic := range []string{
		"homeassistant/sensor/0x00158d0005442fc6/temperature/config", // zigbee2mqtt
		"homeassistant/sensor/flexradio-flexradio/band/config",       // legacy embedded discovery
		"homeassistant/sensor/muehle-hf-radio/config",                // wrong depth
	} {
		c.onConfig(nil, fakeMessage{topic: topic, payload: []byte(`{}`)})
	}
	if n := len(c.jobs); n != 0 {
		t.Fatalf("queued %d jobs for foreign configs, want 0", n)
	}
	c.onConfig(nil, fakeMessage{topic: "homeassistant/select/muehle-power-master/power/config", payload: []byte(`{}`)})
	if n := len(c.jobs); n != 1 {
		t.Fatalf("queued %d jobs for a station config, want 1", n)
	}
}

// recPub records publishes (no blocking).
type recPub struct {
	mu    sync.Mutex
	calls []string
}

func (r *recPub) Publish(topic string, _ byte, _ bool, _ []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, topic)
	return nil
}

// TestEndSyncSkipsUntrustedReplay: the sync pass must not sweep when the meta-filter
// subscription failed or a job was dropped during the pass; a missing /meta then means
// "not delivered", not "gone". With a clean pass the sweep runs and removes the slot.
func TestEndSyncSkipsUntrustedReplay(t *testing.T) {
	paMeta := []byte(`{"schema":"1.0","role":"pa","expose":{"fields":[{"key":"temp_c","name":"T","type":"number"}]}}`)
	ownMeta := []byte(`{"schema":"1.0","role":"discovery"}`)
	for _, tc := range []struct {
		name        string
		metaOK      bool
		dropInPass  bool
		wantCleared bool
	}{
		{"meta subscribe failed", false, false, false},
		{"job dropped", true, true, false},
		{"clean pass", true, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pub := &recPub{}
			eng := engine.NewEngine("homeassistant", "")
			eng.SetPub(pub)
			eng.OnMeta("muehle/hf/pa/meta", paMeta)
			c := &Client{eng: eng, site: "muehle", jobs: make(chan func(), 1)}

			gen := make(chan uint64, 1)
			before := c.dropped.Load()
			gen <- eng.BeginSync()
			eng.OnMeta("muehle/hf/discovery/meta", ownMeta) // pa's /meta not replayed
			if tc.dropInPass {
				c.enqueue(func() {})
				c.enqueue(func() {}) // queue of 1 is full: dropped
			}
			pub.calls = nil
			c.endSync(gen, tc.metaOK, before)

			cleared := false
			for _, topic := range pub.calls {
				if topic == "homeassistant/sensor/muehle-hf-pa/temp_c/config" {
					cleared = true
				}
			}
			if cleared != tc.wantCleared {
				t.Errorf("pa cleared = %v, want %v (calls %v)", cleared, tc.wantCleared, pub.calls)
			}
		})
	}
}
