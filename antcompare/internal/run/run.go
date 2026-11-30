package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	pahomqtt "github.com/eclipse/paho.mqtt.golang"

	"antcompare/internal/session"
)

// Config for one run.
type Config struct {
	Prefix   string // topic prefix, e.g. "muehle/hf"
	Band     string // e.g. "40m"
	A, B     session.Antenna
	Block    int
	Duration time.Duration
}

// bus holds the latest station state seen on the bus. Paho handlers only update it
// and record events; they never publish (a blocking publish in a handler deadlocks).
type bus struct {
	mu        sync.Mutex
	w         *session.Writer
	log       *slog.Logger
	radioOK   bool
	band      string
	tx        string
	txStart   time.Time // last rx->tx edge
	freq      int64
	port      string
	selSource string
	choice    *bandChoice
	seen      map[string]bool
}

type radioState struct {
	FreqHz       int64  `json:"freq_hz"`
	Band         string `json:"band"`
	TX           string `json:"tx"`
	DeviceOnline bool   `json:"device_online"`
}

type switchState struct {
	Selected string `json:"selected"`
}

type bandChoice struct {
	Band     string   `json:"band"`
	Options  []string `json:"options"`
	Selected string   `json:"selected"`
}

type selectState struct {
	Source     string      `json:"source"`
	BandChoice *bandChoice `json:"band_choice"`
}

func (b *bus) record(e session.Event) {
	if err := b.w.Write(e); err != nil {
		b.log.Error("write session", "err", err)
	}
}

func (b *bus) onRadio(payload []byte) {
	var s radioState
	if err := json.Unmarshal(payload, &s); err != nil {
		b.log.Warn("radio/state not JSON", "err", err)
		return
	}
	now := time.Now()
	b.mu.Lock()
	defer b.mu.Unlock()
	b.seen["radio"] = true
	b.radioOK = s.DeviceOnline
	b.band = s.Band
	if s.TX != "" && s.TX != b.tx {
		if s.TX == "tx" {
			b.txStart = now
		}
		b.tx = s.TX
		b.record(session.Event{T: now, Kind: session.KindTX, TX: s.TX})
	}
	if s.FreqHz != 0 && s.FreqHz != b.freq {
		b.freq = s.FreqHz
		b.record(session.Event{T: now, Kind: session.KindFreq, FreqHz: s.FreqHz})
	}
}

func (b *bus) onSwitch(payload []byte) {
	var s switchState
	if err := json.Unmarshal(payload, &s); err != nil {
		b.log.Warn("ant-switch/state not JSON", "err", err)
		return
	}
	now := time.Now()
	b.mu.Lock()
	defer b.mu.Unlock()
	b.seen["switch"] = true
	if s.Selected != "" && s.Selected != b.port {
		b.port = s.Selected
		b.record(session.Event{T: now, Kind: session.KindPort, Port: s.Selected})
	}
}

func (b *bus) onSelect(payload []byte) {
	var s selectState
	if err := json.Unmarshal(payload, &s); err != nil {
		b.log.Warn("antenna-select/state not JSON", "err", err)
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.seen["select"] = true
	if s.Source != b.selSource && b.selSource != "" {
		b.log.Info("antenna-select source changed", "from", b.selSource, "to", s.Source)
	}
	b.selSource = s.Source
	b.choice = s.BandChoice
}

type snapshot struct {
	radioOK   bool
	band, tx  string
	txStart   time.Time
	port      string
	selSource string
	choice    *bandChoice
	seenAll   bool
}

func (b *bus) snap() snapshot {
	b.mu.Lock()
	defer b.mu.Unlock()
	return snapshot{b.radioOK, b.band, b.tx, b.txStart, b.port, b.selSource, b.choice,
		b.seen["radio"] && b.seen["switch"] && b.seen["select"]}
}

// Run executes the schedule until the duration ends or ctx is cancelled, then
// restores the 40 m choice that was active at start.
func Run(ctx context.Context, client pahomqtt.Client, cfg Config, w *session.Writer, log *slog.Logger) error {
	b := &bus{w: w, log: log, seen: map[string]bool{}}
	subs := map[string]func([]byte){
		cfg.Prefix + "/radio/state":          b.onRadio,
		cfg.Prefix + "/ant-switch/state":     b.onSwitch,
		cfg.Prefix + "/antenna-select/state": b.onSelect,
	}
	for topic, h := range subs {
		h := h
		tok := client.Subscribe(topic, 1, func(_ pahomqtt.Client, m pahomqtt.Message) { h(m.Payload()) })
		if !tok.WaitTimeout(10*time.Second) || tok.Error() != nil {
			return fmt.Errorf("subscribe %s: %v", topic, tok.Error())
		}
	}

	// Wait for the retained snapshots, then check the preconditions.
	deadline := time.Now().Add(10 * time.Second)
	for !b.snap().seenAll {
		if time.Now().After(deadline) {
			return errors.New("no retained state from radio, ant-switch or antenna-select within 10 s")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	s := b.snap()
	switch {
	case !s.radioOK:
		return errors.New("radio is not online (radio/state.device_online false)")
	case s.band != cfg.Band:
		return fmt.Errorf("radio is on %q, not %s", s.band, cfg.Band)
	case s.selSource != "auto":
		return fmt.Errorf("antenna-select source is %q, not auto: release the operator hold / manual first", s.selSource)
	case s.choice == nil || s.choice.Band != cfg.Band:
		return fmt.Errorf("antenna-select offers no band choice on %s", cfg.Band)
	case !slices.Contains(s.choice.Options, cfg.A.Port) || !slices.Contains(s.choice.Options, cfg.B.Port):
		return fmt.Errorf("ports %s/%s not in the %s options %v", cfg.A.Port, cfg.B.Port, cfg.Band, s.choice.Options)
	}
	restore := s.choice.Selected
	b.record(session.Event{T: time.Now(), Kind: session.KindStart, Band: cfg.Band,
		A: &cfg.A, B: &cfg.B, Restore: restore, Block: cfg.Block})
	log.Info("run started", "band", cfg.Band, "a", cfg.A.Port, "b", cfg.B.Port,
		"block_slots", cfg.Block, "duration", cfg.Duration, "restore", restore, "port_now", s.port)

	choose := func(port string) {
		payload := fmt.Sprintf(`{"choose":{"band":%q,"port":%q}}`, cfg.Band, port)
		tok := client.Publish(cfg.Prefix+"/antenna-select/cmd", 1, false, payload)
		if !tok.WaitTimeout(5*time.Second) || tok.Error() != nil {
			log.Error("publish choose", "port", port, "err", tok.Error())
			return
		}
		b.record(session.Event{T: time.Now(), Kind: session.KindCmd, Port: port})
	}
	defer func() {
		choose(restore)
		b.record(session.Event{T: time.Now(), Kind: session.KindEnd})
		log.Info("run ended, choice restored", "port", restore)
	}()

	sched := Schedule{Block: cfg.Block}
	end := time.Now().Add(cfg.Duration)
	last := ""
	afterTX := 0
	var verify time.Time
	var verifyPort string
	for {
		at, slot := NextDecision(time.Now())
		if at.After(end) {
			return nil
		}
		timer := time.NewTimer(time.Until(at))
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
		s := b.snap()
		if !verify.IsZero() && time.Now().After(verify) && s.port != verifyPort {
			log.Warn("switch did not follow", "want", verifyPort, "selected", s.port,
				"antenna_select_source", s.selSource)
		}
		verify = time.Time{}
		if s.band != cfg.Band || !s.radioOK {
			log.Warn("radio not on the test band, switching paused", "band", s.band, "online", s.radioOK)
			last = ""
			continue
		}
		want := cfg.A.Port
		if sched.UseB(slot) {
			want = cfg.B.Port
		}
		if want == last && s.port == want {
			continue
		}
		if SwitchFollowsOwnTX(s.txStart, slot.Add(-SlotSeconds*time.Second)) {
			afterTX++
			if afterTX == 1 || afterTX%10 == 0 {
				log.Warn("switch comes right after your own TX: WSJT-X transmits in the slot that ends a block; set WSJT-X to Tx even/1st",
					"count", afterTX, "block_slots", cfg.Block)
			}
		}
		if s.tx == "tx" {
			log.Warn("still transmitting at the switch moment; antenna-select defers the change", "port", want)
		}
		choose(want)
		last = want
		verify, verifyPort = time.Now().Add(5*time.Second), want
		log.Info("antenna", "port", want, "from_slot", slot.UTC().Format("15:04:05"))
	}
}
