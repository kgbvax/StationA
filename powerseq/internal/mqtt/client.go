// Package mqtt wires the powerseq sequencer to the station bus. It subscribes
// the /status of every slot the configured sequence references (plus the /state
// of every wait_state target) and the sequencer's own /cmd, feeds each
// observation to the sequencer, dispatches the operator one-button /cmd
// (start|stop, NOT retained), and publishes the sequencer's own
// /meta /state /status. The sequencer state machine lives in package seq; this
// layer is deliberately thin.
//
// Subscriptions are DATA-DRIVEN: the set is derived from the configured
// sequence (seq.Subscriptions()), so adding a wait or cmd target in TOML extends
// the subscriptions with no Go change.
//
// The paho message handlers run on paho's dispatch goroutine and only do a
// quick mutex update + (for /cmd) a non-blocking send to the sequencer's cmd
// channel — they never publish, so they never block (the stationa memory: a
// paho handler must not call a blocking Publish). The sequencer's runner
// goroutine does all the /cmd emission + /state publishing.
package mqtt

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	pahomqtt "github.com/eclipse/paho.mqtt.golang"

	"codeberg.org/kgbvax/stationa/shared/logging"
	sharedmqtt "codeberg.org/kgbvax/stationa/shared/mqtt"

	"powerseq/internal/config"
	"powerseq/internal/seq"
)

// publishTimeout bounds a paho Publish's Wait so a broker outage surfaces as an
// error instead of stalling the runner on a never-completing QoS-1 token. A
// var so a test can shorten it.
var publishTimeout = 10 * time.Second

// Publisher adapts a paho client to the seq.Publisher interface (QoS 1). Its
// Wait is bounded so a disconnect mid-sequence cannot wedge the runner. Client
// is guarded by a mutex: OnConnect writes it on paho's callback goroutine while
// Publish reads it on the sequencer's runner goroutine, so the two need a
// happens-before relation (a bare field would be a data race).
type Publisher struct {
	mu     sync.RWMutex
	Client pahomqtt.Client
}

// setClient swaps the paho client under the lock (called from OnConnect).
func (p *Publisher) setClient(c pahomqtt.Client) {
	p.mu.Lock()
	p.Client = c
	p.mu.Unlock()
}

func (p *Publisher) Publish(topic string, retained bool, payload []byte) error {
	p.mu.RLock()
	cl := p.Client
	p.mu.RUnlock()
	if cl == nil {
		return fmt.Errorf("publish %s: mqtt client not connected", topic)
	}
	tok := cl.Publish(topic, 1, retained, payload)
	if !tok.WaitTimeout(publishTimeout) {
		// Not "not sent": paho keeps the QoS-1 packet in its outbound store
		// and resends it after an auto-reconnect (clean session or not), so
		// the slot can still get this /cmd after the sequence faulted.
		return fmt.Errorf("publish %s unconfirmed: no PUBACK after %s, it may still be delivered after a reconnect", topic, publishTimeout)
	}
	return tok.Error()
}

// Client owns the paho connection and routes observations to the sequencer.
type Client struct {
	client pahomqtt.Client
	seq    *seq.Sequencer
	cfg    config.Config
	log    *slog.Logger

	mu        sync.Mutex
	connected bool
}

// New constructs the sequencer, connects to the broker (ctx-aware), and returns
// the wired Client. The caller starts the sequencer's runner with Run(ctx).
func New(ctx context.Context, cfg config.Config, log *slog.Logger) (*Client, *seq.Sequencer, error) {
	publisher := &Publisher{}
	s, err := seq.New(seq.Config{
		Site:            cfg.MQTT.Site,
		Station:         cfg.MQTT.Station,
		Slot:            cfg.MQTT.Slot,
		Location:        cfg.Location,
		Host:            cfg.Host,
		Startup:         toSeqSteps(cfg.Startup),
		Shutdown:        toSeqSteps(cfg.Shutdown),
		Standby:         toSeqSteps(cfg.Standby),
		Wake:            toSeqSteps(cfg.Wake),
		IdleShutdown:    toSeqSteps(cfg.IdleShutdown),
		AutoStart:       toSeqSteps(cfg.AutoStart),
		AutoOpSlot:      cfg.MQTT.AutoOpSlot,
		PASlot:          cfg.MQTT.PASlot,
		AutoOpBeatAge:   time.Duration(cfg.MQTT.AutoOpBeatS) * time.Second,
		ActivitySlot:    cfg.Idle.ActivitySlot,
		IdleTimeout:     time.Duration(cfg.Idle.TimeoutMinutes) * time.Minute,
		ShutdownTimeout: time.Duration(cfg.Idle.ShutdownMinutes) * time.Minute,
		WatchSettle:     watchSettle(cfg.Idle.SettleSeconds),
		Watches:         toSeqWatches(cfg.Idle.Watches),
		AntModeSlot:     cfg.MQTT.AntModeSlot,
		StateFile:       cfg.StateFile,
		NetworkDelay:    time.Duration(cfg.Timing.NetworkDelayS) * time.Second,
		StepTimeout:     time.Duration(cfg.Timing.StepTimeoutS) * time.Second,
		ShutdownStagger: time.Duration(cfg.Timing.ShutdownStaggerS) * time.Second,
		PollInterval:    time.Duration(cfg.Timing.PollIntervalMs) * time.Millisecond,
		DefaultHold:     time.Duration(cfg.Timing.DefaultHoldMs) * time.Millisecond,
	}, publisher, &slogAdapter{log})
	if err != nil {
		return nil, nil, fmt.Errorf("sequencer: %w", err)
	}

	c := &Client{seq: s, cfg: cfg, log: log}

	opts := pahomqtt.NewClientOptions()
	opts.AddBroker(cfg.MQTT.Broker)
	clientID := cfg.MQTT.ClientID
	if clientID == "" {
		clientID = cfg.MQTT.Site + "-" + cfg.MQTT.Station + "-" + cfg.MQTT.Slot
	}
	opts.SetClientID(clientID)
	if cfg.MQTT.User != "" {
		opts.SetUsername(cfg.MQTT.User)
	}
	if cfg.MQTT.Password != "" {
		opts.SetPassword(cfg.MQTT.Password)
	}
	opts.SetAutoReconnect(true)
	// Clean session on every connect. Every input powerseq reads is retained
	// and the broker re-sends retained values on each SUBSCRIBE, so a
	// persistent session buys nothing. It cost a lot: on 2026-10-18 the HA
	// broker stopped delivering every QoS-1 message to the resumed session
	// (only the PLC's QoS-0 bridged topics still arrived), so hf/radio and
	// hf/pa were never seen and every cold start timed out. A clean session
	// also drops subscriptions left over from an older config.
	opts.SetCleanSession(true)
	opts.SetWill(s.SelfBase()+"/status", "offline", 1, true)

	opts.OnConnect = func(cl pahomqtt.Client) {
		log.Info("MQTT (re)connected", "broker", cfg.MQTT.Broker, "slot", s.SelfBase())
		cl.Publish(s.SelfBase()+"/status", 1, true, []byte("online"))
		publisher.setClient(cl)
		// Online before subscribeAll: the sequencer holds its idle logic until
		// the re-delivered ant-mode /state arrives (or its window passes).
		s.SetBrokerOnline(true)
		c.setConnected(true)
		// Publish the birth certificate on every (re)connect (fire-and-forget,
		// no Wait — OnConnect must not block).
		cl.Publish(s.SelfBase()+"/meta", 1, true, s.MetaPayload())
		// Ask the runner to re-publish the retained /state. We must NOT call a
		// blocking Publish from this paho callback (the stationa memory: a paho
		// handler that Publishes deadlocks); the runner owns all /state
		// publishing. After a broker wipe that drops retained messages this
		// restores an idle sequencer's /state instead of leaving it absent.
		s.RequestRepublish()
		c.subscribeAll(cl)
	}
	opts.OnConnectionLost = func(_ pahomqtt.Client, err error) {
		log.Warn("MQTT connection lost", "err", err)
		s.SetBrokerOnline(false)
		c.setConnected(false)
	}

	client := pahomqtt.NewClient(opts)
	if err := sharedmqtt.Connect(ctx, client); err != nil {
		return nil, nil, fmt.Errorf("mqtt connect: %w", err)
	}
	// OnConnect may fire just before or after the connect token resolves; set
	// the publisher + broker-online explicitly so the runner (started next) can
	// never observe a nil client / offline state at boot.
	publisher.setClient(client)
	s.SetBrokerOnline(true)
	c.client = client
	return c, s, nil
}

// Close disconnects cleanly (publishes offline first if connected).
func (c *Client) Close() {
	if c == nil || c.client == nil {
		return
	}
	sharedmqtt.DisconnectOffline(c.client, c.seq.SelfBase()+"/status", 250)
}

func (c *Client) setConnected(v bool) {
	c.mu.Lock()
	c.connected = v
	c.mu.Unlock()
}

// ---------------------------------------------------------------------------
// subscriptions
// ---------------------------------------------------------------------------

func (c *Client) subscribeAll(cl pahomqtt.Client) {
	// Antenna-mode power hold first, so the retained hold is known before the
	// watch /state replays arrive. The handler only parses + updates under the
	// sequencer mutex (never publishes).
	if topic := c.seq.AntModeStateTopic(); topic != "" {
		c.subscribe(cl, topic, func(_ pahomqtt.Client, m pahomqtt.Message) {
			c.log.Debug("observed ant-mode state", "topic", m.Topic(), "bytes", len(m.Payload()), "retained", m.Retained())
			c.seq.SetAntMode(m.Payload())
		})
	}
	// 75auto session: /state (session.state; a live one is a beat) and
	// /beat. The /state handler also feeds the generic snapshot, because a
	// wait_status on the slot reads its device_online, and a second
	// subscription of the same topic would replace this handler.
	autoOp := c.seq.AutoOpSlot()
	if topic := c.seq.AutoOpStateTopic(); topic != "" {
		c.subscribe(cl, topic, func(_ pahomqtt.Client, m pahomqtt.Message) {
			c.log.Debug("observed auto-op state", "topic", m.Topic(), "bytes", len(m.Payload()), "retained", m.Retained())
			c.seq.SetAutoOpState(m.Payload(), m.Retained())
			if len(m.Payload()) > 0 {
				c.seq.SetState(autoOp, m.Payload())
			}
		})
		c.subscribe(cl, c.seq.AutoOpBeatTopic(), func(_ pahomqtt.Client, _ pahomqtt.Message) {
			c.seq.AutoOpBeat()
		})
	}
	statusSlots, stateSlots := c.seq.Subscriptions()
	// Liveness + control observability: /status of every slot the sequence
	// references (model §7.1 — subscribe is for observability, not only waits).
	for _, slot := range statusSlots {
		topic := slot + "/status"
		c.subscribe(cl, topic, func(_ pahomqtt.Client, m pahomqtt.Message) {
			online := strings.EqualFold(strings.TrimSpace(string(m.Payload())), "online")
			c.log.Debug("observed status", "topic", m.Topic(), "online", online, "retained", m.Retained())
			c.seq.SetStatus(slot, online)
		})
	}
	// wait_state confirmation: <slot>/state (whole JSON snapshot).
	for _, slot := range stateSlots {
		if slot == autoOp {
			continue // subscribed above
		}
		topic := slot + "/state"
		c.subscribe(cl, topic, func(_ pahomqtt.Client, m pahomqtt.Message) {
			c.log.Debug("observed state", "topic", m.Topic(), "bytes", len(m.Payload()), "retained", m.Retained())
			c.seq.SetState(slot, m.Payload())
		})
	}
	// Operator one-button command. NOT retained (one-shot). Subscribed at QoS 0
	// ON PURPOSE: should the session ever be persistent again, a QoS-1
	// subscription would let the broker QUEUE a /cmd published while powerseq
	// is offline and replay it on reconnect — re-energizing the station, the
	// exact case the "own /cmd NOT retained" rule guards against. A /cmd issued
	// while we are down is simply lost (correct for a one-shot operator
	// command). /status + /state replay as retained values on each subscribe.
	c.subscribeQoS(cl, c.seq.CmdTopic(), 0, func(_ pahomqtt.Client, m pahomqtt.Message) {
		var cmd struct {
			Action string `json:"action"`
			// auto_start: {"requester": "<device id>"} under value.
			Value json.RawMessage `json:"value"`
		}
		if err := json.Unmarshal(m.Payload(), &cmd); err != nil {
			c.log.Warn("bad /cmd", "err", err)
			return
		}
		// Info, always: an unexplained stop shut the station down on
		// 2026-10-18 and nothing recorded it.
		c.log.Info("cmd received", "action", cmd.Action, "retained", m.Retained(), "payload", string(m.Payload()))
		switch cmd.Action {
		case "start":
			c.seq.Start()
		case "stop":
			c.seq.Stop()
		case "auto_start":
			var v struct {
				Requester string `json:"requester"`
			}
			if len(cmd.Value) > 0 && json.Unmarshal(cmd.Value, &v) != nil {
				c.log.Warn("auto_start: value is not {\"requester\": ...}, requester left empty", "value", string(cmd.Value))
			}
			c.seq.AutoStart(v.Requester)
		default:
			c.log.Warn("unknown /cmd action", "action", cmd.Action)
		}
	})
}

func (c *Client) subscribe(cl pahomqtt.Client, topic string, h pahomqtt.MessageHandler) {
	c.subscribeQoS(cl, topic, 1, h)
}

func (c *Client) subscribeQoS(cl pahomqtt.Client, topic string, qos byte, h pahomqtt.MessageHandler) {
	// Bounded Wait (review S1f): a stalled SUBACK parks paho's OnConnect
	// goroutine and later subscriptions never run — silent partial subscribe.
	if tok := cl.Subscribe(topic, qos, h); !tok.WaitTimeout(publishTimeout) || tok.Error() != nil {
		c.log.Warn("subscribe failed", "topic", topic, "err", tok.Error())
		return
	}
	c.log.Debug("subscribed", "topic", topic, "qos", qos)
}

// toSeqSteps converts the config (TOML) step list to the seq (site-relative)
// step list. Field names match 1:1; resolution to absolute addresses happens
// in seq.New.
func toSeqSteps(cs []config.Step) []seq.Step {
	out := make([]seq.Step, len(cs))
	for i, st := range cs {
		out[i] = seq.Step{
			Name:      st.Name,
			Kind:      st.Kind,
			Slot:      st.Slot,
			Action:    st.Action,
			Value:     st.Value,
			Retain:    st.Retain,
			Slots:     st.Slots,
			State:     st.State,
			Field:     st.Field,
			Fresh:     st.Fresh,
			FailValue: st.FailValue,
			Below:     st.Below,
			AbsentOK:  st.AbsentOK,
			HoldMs:    st.HoldMs,
			TimeoutS:  st.TimeoutS,
			DurationS: st.DurationS,
			Duration:  st.Duration,
			MAC:       st.MAC,
			Broadcast: st.Broadcast,
			Poke:      st.Poke,
		}
		if c := st.SkipIfState; c != nil {
			out[i].SkipIfState = &seq.StateCond{Slot: c.Slot, Field: c.Field, Value: c.Value}
		}
	}
	return out
}

// watchSettle resolves [idle] settle_s (0 = the default).
func watchSettle(secs int) time.Duration {
	if secs == 0 {
		secs = config.DefaultSettleSeconds
	}
	return time.Duration(secs) * time.Second
}

// toSeqWatches converts the [[idle.watch]] list to seq watches.
func toSeqWatches(ws []config.Watch) []seq.Watch {
	out := make([]seq.Watch, len(ws))
	for i, w := range ws {
		out[i] = seq.Watch{Slot: w.Slot, Field: w.Field, MinDelta: w.MinDelta}
	}
	return out
}

// slogAdapter adapts *slog.Logger to the seq.Logger interface.
type slogAdapter struct{ l *slog.Logger }

func (s *slogAdapter) Infof(f string, a ...any)  { s.l.Info(fmt.Sprintf(f, a...)) }
func (s *slogAdapter) Warnf(f string, a ...any)  { s.l.Warn(fmt.Sprintf(f, a...)) }
func (s *slogAdapter) Errorf(f string, a ...any) { s.l.Error(fmt.Sprintf(f, a...)) }
func (s *slogAdapter) Debugf(f string, a ...any) { s.l.Debug(fmt.Sprintf(f, a...)) }

// NewLogger builds the slog logger from a level string (shared with main).
func NewLogger(level string) *slog.Logger {
	var lv slog.Level
	switch level {
	case "debug":
		lv = slog.LevelDebug
	case "warn":
		lv = slog.LevelWarn
	case "error":
		lv = slog.LevelError
	default:
		lv = slog.LevelInfo
	}
	return slog.New(logging.NewHandler(os.Stderr, &slog.HandlerOptions{Level: lv}))
}
