// Command shelly-power-bridge fronts one or more Shelly Gen2+ smart plugs that
// speak MQTT natively, translating their native topics into the station
// integration-model `power` slots. It runs one runtime goroutine per configured
// [[slot]] (Shelly), each with its own paho client + LWT, so a process death
// takes every fronted slot offline with no stale-online gap. See README.md and
// docs/shelly-power-bridge-mqtt-api.md.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	pahomqtt "github.com/eclipse/paho.mqtt.golang"

	"codeberg.org/kgbvax/stationa/shared/logging"
	sharedmqtt "codeberg.org/kgbvax/stationa/shared/mqtt"
	schema "codeberg.org/kgbvax/stationa/shared/schema"

	"shelly-power-bridge/internal/bridge"
	"shelly-power-bridge/internal/config"
	"shelly-power-bridge/internal/shelly"
)

func main() {
	fs := flag.NewFlagSet("shelly-power-bridge", flag.ExitOnError)
	flags := config.RegisterFlags(fs)
	_ = fs.Parse(os.Args[1:])

	cfg, err := config.Load(flags)
	if err != nil {
		fmt.Fprintf(os.Stderr, "shelly-power-bridge: load config: %v\n", err)
		os.Exit(2)
	}
	if err := cfg.Validate(); err != nil {
		fmt.Fprintf(os.Stderr, "shelly-power-bridge: %v\n", err)
		os.Exit(2)
	}

	logger := newLogger(cfg.Log.Level)
	logger.Info("shelly-power-bridge starting", "slots", len(cfg.Slots), "site", cfg.MQTT.Site)

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	if err := run(ctx, cfg, logger); err != nil {
		if logging.CleanStop(ctx, err) {
			logger.Info("shelly-power-bridge stopped")
			return
		}
		logger.Error("shelly-power-bridge exited", "err", err)
		os.Exit(1)
	}
	logger.Info("shelly-power-bridge stopped")
}

func run(ctx context.Context, cfg config.Config, log *slog.Logger) error {
	var wg sync.WaitGroup
	errCh := make(chan error, len(cfg.Slots))
	for _, sc := range cfg.Slots {
		sc := sc
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := runSlot(ctx, cfg, sc, log); err != nil && !errors.Is(err, context.Canceled) {
				errCh <- err
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		return err
	}
	return nil
}

// runSlot runs one Shelly → one canonical power slot. It owns a paho client
// (with the slot LWT), subscribes to the Shelly native status + online topics
// and the canonical /cmd, and translates between them. Returns ctx.Err() on
// shutdown.
func runSlot(ctx context.Context, cfg config.Config, sc config.SlotConfig, log *slog.Logger) error {
	slotBase := schema.SlotBase(cfg.MQTT.Site, sc.Station, sc.Slot)
	// Convention §2 (docs/conventions/logging.md): a multi-slot service gets one
	// child logger per slot, so every line — direct slog calls here and the
	// bridge's Logger-interface calls — carries the slot address. The adapter
	// wraps this slot's child logger, not the shared root.
	slotLog := log.With("slot", slotBase)
	adapter := &slogAdapter{l: slotLog}
	avail := schema.StatusTopic(cfg.MQTT.Site, sc.Station, sc.Slot)
	cmdTopic := schema.CmdTopic(cfg.MQTT.Site, sc.Station, sc.Slot)
	wire, err := shelly.WireFor(sc.Generation, sc.ShellyID)
	if err != nil {
		return err
	}
	nativeStatus := wire.StatusTopic
	nativeOnline := wire.OnlineTopic
	nativeRPC := wire.CmdTopic

	// The bounded wait keeps a broker that accepts the connection but stalls
	// its PUBACKs from parking the slot's single jobs worker (review S1b).
	pub := &sharedmqtt.PahoPublisher{WaitTimeout: 10 * time.Second}
	cmd := &shellyCommander{command: wire.Command}

	b := bridge.New(bridge.Config{
		Site:         cfg.MQTT.Site,
		Station:      sc.Station,
		Slot:         sc.Slot,
		Location:     sc.Location,
		Host:         cfg.Host,
		AvailTopic:   avail,
		DeviceModel:  sc.DeviceModel,
		DeviceSerial: sc.DeviceSerial,
		FailSafe:     sc.FailSafe,
		Feeds:        sc.Feeds,
		Commander:    cmd,
	}, pub, adapter)

	// Single worker goroutine for all bridge state mutations + publishing, so
	// the paho message handlers (which run on paho's goroutine) never block on a
	// publish. See the stationa memory: paho handlers must not call blocking
	// Publish (hadiscovery deadlocked live).
	//
	// The jobs worker's lifetime is tied to runSlot via a child ctx, not the
	// parent ctx: runSlot can return before the parent ctx is cancelled (e.g. on
	// a Connect failure), and cancelling slotCtx stops the worker cleanly. The
	// jobs channel is NOT closed — RunJobs exits on slotCtx.Done, and closing
	// the channel here would race the worker (a closed channel yields nil
	// closures; calling one panics).
	slotCtx, slotCancel := context.WithCancel(ctx)
	defer slotCancel()
	jobs := make(chan func(), 64)
	// The worker starts below, after pub.Client is set: it is the only reader
	// of pub.Client, so the go statement orders the write before every read.

	// device_online follows the Shelly's own "<id>/online": a Gen2+ Shelly
	// publishes "true" (retained) when it connects and sets "false" as its MQTT
	// last will. It does NOT repeat "true" periodically, so silence is not an
	// outage. A status announce also proves the link. The watcher only reports
	// a Shelly that has never been heard since startup (or said "false").
	link := &shellyLink{}
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	// adoptTick drives bridge.Tick: the confirmation delay of an outside relay
	// change, the retained /cmd rewrite (with retry) and the mismatch warning.
	adoptTick := time.NewTicker(2 * time.Second)
	defer adoptTick.Stop()
	// enqueueTick keeps at most one Tick in the queue. A Tick whose publish
	// waits for a stalled PUBACK must not let the ticker fill the queue, or
	// commands and Shelly announces would be dropped.
	var tickQueued atomic.Bool
	enqueueTick := func() {
		if !tickQueued.CompareAndSwap(false, true) {
			return
		}
		select {
		case jobs <- func() { tickQueued.Store(false); b.Tick() }:
		default:
			tickQueued.Store(false)
		}
	}
	const neverHeardAfter = 75 * time.Second
	started := time.Now()
	go func() {
		for {
			select {
			case <-slotCtx.Done():
				return
			case <-adoptTick.C:
				enqueueTick()
			case <-tick.C:
				if online, known := link.get(); known && !online {
					sharedmqtt.Enqueue(jobs, func() { b.MarkDeviceOffline("shelly online=false") })
				} else if !known && time.Since(started) > neverHeardAfter {
					sharedmqtt.Enqueue(jobs, func() { b.MarkDeviceOffline("shelly never heard") })
				}
			}
		}
	}()

	opts := pahomqtt.NewClientOptions()
	opts.AddBroker(cfg.MQTT.Broker)
	clientID := cfg.MQTT.ClientID
	if clientID == "" {
		clientID = cfg.MQTT.Site + "-" + sc.Station + "-" + sc.Slot
	}
	opts.SetClientID(clientID)
	if cfg.MQTT.User != "" {
		opts.SetUsername(cfg.MQTT.User)
		opts.SetPassword(cfg.MQTT.Password)
	}
	opts.SetAutoReconnect(true)
	opts.SetCleanSession(false)
	opts.SetWill(avail, "offline", 1, true)

	// subTimeout bounds OnConnect subscribe Waits (review S1f): a stalled
	// SUBACK parks paho's OnConnect goroutine and the remaining subscriptions
	// never run — a silent partial subscribe.
	const subTimeout = 10 * time.Second

	opts.OnConnect = func(c pahomqtt.Client) {
		slotLog.Info("MQTT (re)connected", "broker", cfg.MQTT.Broker)
		c.Publish(avail, 1, true, []byte("online"))
		// pub.Client is set once before Connect (c is that same client: paho
		// reuses it across auto-reconnects), so this goroutine never writes it.
		cmd.setClient(c, nativeRPC)
		b.SetConnected(true)
		// /meta goes through the jobs worker, the single publisher of the
		// slot: a blocking publish here would also delay the subscribes below
		// by up to the 10 s PUBACK wait.
		sharedmqtt.Enqueue(jobs, b.PublishMeta)
		// An adopted change whose /cmd rewrite is still outstanding goes out
		// early. HandleCommand keeps the relay if the broker replays the old
		// value first, in either handling order.
		enqueueTick()

		// Shelly native relay status → canonical power telemetry.
		if tok := c.Subscribe(nativeStatus, 1, func(_ pahomqtt.Client, m pahomqtt.Message) {
			power, err := wire.ParseStatus(m.Payload())
			if err != nil {
				slotLog.Warn("bad shelly status", "topic", m.Topic(), "err", err)
				return
			}
			var apower *float64
			if wire.ParseApower != nil {
				if w, ok := wire.ParseApower(m.Payload()); ok {
					apower = &w
				}
			}
			link.set(true)
			sharedmqtt.Enqueue(jobs, func() { b.HandleTelemetry(power, apower) })
		}); !tok.WaitTimeout(subTimeout) || tok.Error() != nil {
			slotLog.Warn("subscribe shelly status failed", "err", tok.Error())
		}

		// Shelly native online flag → device_online.
		if tok := c.Subscribe(nativeOnline, 1, func(_ pahomqtt.Client, m pahomqtt.Message) {
			if string(m.Payload()) == "true" {
				link.set(true)
				sharedmqtt.Enqueue(jobs, b.MarkDeviceOnline) // never sets power: this topic says nothing about the relay
				// A live (non-retained) "true" means the Shelly connected just now,
				// e.g. after a power cut with its relay back at the power-on
				// default. Re-send the intent: an RPC sent before it connected is
				// lost. A retained "true" is the replay on our own connect, and the
				// retained /cmd replay covers that case already.
				if !m.Retained() {
					sharedmqtt.Enqueue(jobs, b.ReassertIntent)
				}
			} else {
				link.set(false)
				sharedmqtt.Enqueue(jobs, func() { b.MarkDeviceOffline("shelly online=false") })
			}
		}); !tok.WaitTimeout(subTimeout) || tok.Error() != nil {
			slotLog.Warn("subscribe shelly online failed", "err", tok.Error())
		}

		// Canonical /cmd, subscribed at QoS 0 ON PURPOSE (the retained steady-state
		// replay — self-heal, model §8 — still works: retained delivery is independent
		// of subscription QoS). A QoS-1 subscription under the persistent session
		// (CleanSession=false above) would additionally make the broker QUEUE every
		// non-retained one-shot /cmd published while this bridge is offline and deliver
		// them late on reconnect — powerseq subscribes its own /cmd at QoS 0 for
		// exactly this reason; testui publishes power cmds non-retained.
		if tok := c.Subscribe(cmdTopic, 0, func(_ pahomqtt.Client, m pahomqtt.Message) {
			payload := append([]byte(nil), m.Payload()...) // copy; only valid during handler
			retained := m.Retained()
			sharedmqtt.Enqueue(jobs, func() { b.HandleCommand(payload, retained) })
		}); !tok.WaitTimeout(subTimeout) || tok.Error() != nil {
			slotLog.Warn("subscribe cmd failed", "err", tok.Error())
		}
	}
	opts.OnConnectionLost = func(_ pahomqtt.Client, err error) {
		slotLog.Warn("MQTT connection lost", "err", err)
		b.SetConnected(false)
	}

	client := pahomqtt.NewClient(opts)
	pub.Client = client
	go sharedmqtt.RunJobs(slotCtx, jobs)
	if err := sharedmqtt.Connect(ctx, client); err != nil {
		return fmt.Errorf("mqtt connect slot %s: %w", slotBase, err)
	}
	defer sharedmqtt.DisconnectOffline(client, avail, 500)

	<-ctx.Done()
	return ctx.Err()
}

// shellyCommander implements bridge.Commander by publishing the native relay
// command (Gen2+ Switch.Set RPC to "<id>/rpc", or Gen1 on/off to
// "shellies/<id>/relay/0/command"). Runs in the jobs
// worker (from HandleCommand), so blocking on the publish token is safe — it is
// never on a paho message-handler goroutine.
type shellyCommander struct {
	mu       sync.Mutex
	client   pahomqtt.Client
	rpcTopic string
	command  func(on bool) []byte // the generation's payload builder
}

// rpcPublishTimeout bounds the Shelly RPC publish Wait (review S1b; mirrors
// bridge.publishTimeout).
const rpcPublishTimeout = 10 * time.Second

func (s *shellyCommander) setClient(c pahomqtt.Client, rpcTopic string) {
	s.mu.Lock()
	s.client = c
	s.rpcTopic = rpcTopic
	s.mu.Unlock()
}

func (s *shellyCommander) SetPower(on bool) error {
	s.mu.Lock()
	c := s.client
	topic := s.rpcTopic
	s.mu.Unlock()
	if c == nil {
		return fmt.Errorf("mqtt client not connected")
	}
	tok := c.Publish(topic, 1, false, s.command(on))
	// Bounded Wait (review S1b): an unbounded Wait here parks the /cmd path
	// on a stalled broker forever.
	if !tok.WaitTimeout(rpcPublishTimeout) {
		return fmt.Errorf("publish %s: timed out after %s", topic, rpcPublishTimeout)
	}
	return tok.Error()
}

// shellyLink is the Shelly's last reported broker link ("<id>/online").
// Safe for concurrent set/get (paho handler vs watcher).
type shellyLink struct {
	mu     sync.Mutex
	known  bool
	online bool
}

func (l *shellyLink) set(online bool) {
	l.mu.Lock()
	l.known, l.online = true, online
	l.mu.Unlock()
}

func (l *shellyLink) get() (online, known bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.online, l.known
}

func newLogger(level string) *slog.Logger {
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
	h := logging.NewHandler(os.Stderr, &slog.HandlerOptions{Level: lv})
	// Convention §1 (docs/conventions/logging.md): one constant `component` attr
	// per service; slot-specific loggers are children of this root (§2).
	return slog.New(h).With("component", "shelly-power-bridge")
}

// slogAdapter bridges the legacy Logger{Infof,Warnf,Debugf} interface
// (internal/bridge) onto slog. Each instance wraps its own child logger, so
// callers can hand per-slot loggers (with the `slot` attr attached) to their
// bridges — convention §2/§5. Warnf maps to slog.Warn, never Info.
type slogAdapter struct{ l *slog.Logger }

func (s *slogAdapter) Infof(format string, args ...any)  { s.l.Info(fmt.Sprintf(format, args...)) }
func (s *slogAdapter) Warnf(format string, args ...any)  { s.l.Warn(fmt.Sprintf(format, args...)) }
func (s *slogAdapter) Debugf(format string, args ...any) { s.l.Debug(fmt.Sprintf(format, args...)) }
