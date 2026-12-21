// Command wrc-rotator-bridge bridges the HF antenna rotator (Yaesu G-450DC
// steered via an AF6SA WRC controller) to MQTT using the station integration
// model (slot muehle/hf/rotator). It reads the WRC's WebSocket status stream,
// publishes a canonical rotator state snapshot, dispatches /cmd intent
// (set_az, stop, fwd, rev) back to the rotator, and optionally runs a GS-232B
// TCP server for legacy rotator-control software. See README.md and
// docs/wrc-rotator-bridge-mqtt-api.md for details.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	pahomqtt "github.com/eclipse/paho.mqtt.golang"

	"codeberg.org/kgbvax/stationa/shared/gs232"
	"codeberg.org/kgbvax/stationa/shared/logging"
	sharedmqtt "codeberg.org/kgbvax/stationa/shared/mqtt"
	"codeberg.org/kgbvax/stationa/shared/pstrotator"
	schema "codeberg.org/kgbvax/stationa/shared/schema"

	"wrc-rotator-bridge/internal/bridge"
	"wrc-rotator-bridge/internal/config"
	"wrc-rotator-bridge/internal/lock"
	"wrc-rotator-bridge/internal/rotor"
)

func main() {
	fs := flag.NewFlagSet("wrc-rotator-bridge", flag.ExitOnError)
	flags := config.RegisterFlags(fs)
	_ = fs.Parse(os.Args[1:])

	cfg, err := config.Load(flags)
	if err != nil {
		fmt.Fprintf(os.Stderr, "wrc-rotator-bridge: load config: %v\n", err)
		os.Exit(2)
	}
	if err := cfg.Validate(); err != nil {
		fmt.Fprintf(os.Stderr, "wrc-rotator-bridge: %v\n", err)
		os.Exit(2)
	}

	logger := newLogger(cfg.Log.Level)
	logger.Info("wrc-rotator-bridge starting", "wrc", cfg.Rotor.URL, "slot", cfg.MQTT.Slot)

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	if err := run(ctx, cfg, flags.Debug, logger); err != nil {
		// A SIGTERM/SIGINT cancels the root context; that's a clean shutdown,
		// not a failure — exit 0 so `systemctl stop` doesn't report FAILURE.
		if logging.CleanStop(ctx, err) {
			logger.Info("wrc-rotator-bridge stopped")
			return
		}
		logger.Error("wrc-rotator-bridge exited", "err", err)
		os.Exit(1)
	}
	logger.Info("wrc-rotator-bridge stopped")
}

func run(ctx context.Context, cfg config.Config, debug bool, log *slog.Logger) error {
	adapter := &slogAdapter{log}

	// Construct the publisher and bridge before connecting MQTT so the /cmd
	// handler is wired before OnConnect fires. pub.Client is assigned once the
	// paho client exists; bridge.New only needs the Publisher interface.
	pub := &sharedmqtt.PahoPublisher{}

	dev := rotor.New(cfg.Rotor.URL, debug, adapter)

	// The antenna-mode lock gate stands in for the device on every inbound
	// control path (MQTT /cmd, GS-232, PstRotator) and executes the park.
	var hold time.Duration
	if cfg.MQTT.AntModeSlot != "" {
		hold = 3 * time.Second
	}
	gate := lock.New(dev, log, nil, hold)
	gate.SetNudgeMax(cfg.MQTT.NudgeMaxDeg)
	if cfg.StateDir != "" {
		// A finished park survives a restart: the same lock seq is not parked
		// again (park once, no re-aim).
		gate.PersistTo(filepath.Join(cfg.StateDir, "park.json"))
	}
	kick := make(chan struct{}, 1)
	kickLock := func() {
		select {
		case kick <- struct{}{}:
		default:
		}
	}

	b := bridge.New(bridge.Config{
		Site:        cfg.MQTT.Site,
		Station:     cfg.MQTT.Station,
		Slot:        cfg.MQTT.Slot,
		Location:    cfg.MQTT.Location,
		Host:        cfg.Host,
		DeviceModel: cfg.Device.Model,
		DeviceLink:  cfg.Device.Link,
		Commander:   gate, // the rotator, behind the antenna-mode lock
	}, pub, adapter)

	// Wire the /cmd dispatch used by the OnConnect subscription callback.
	// Commands are funneled through a bounded channel to a single worker
	// goroutine, so the paho message handler never blocks (a set_az writes to
	// the WRC WebSocket) and commands serialize — no two moves interleave on
	// the wire. See the stationa memory on paho handlers: never do blocking
	// work in the message callback.
	cmdCh := make(chan []byte, 8)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case payload := <-cmdCh:
				b.HandleCommand(payload)
			}
		}
	}()
	cmdHandler = func(payload []byte) {
		select {
		case cmdCh <- payload:
		default:
			// Buffer full (command flooding): drop rather than block the paho
			// dispatch goroutine. The next /cmd re-arms once drained.
			log.Warn("/cmd queue full, dropping command")
		}
	}
	// Publish the retained /meta birth certificate on (re)connect. OnConnect
	// fires during the initial Connect() before pub.Client is wired, so publish
	// via the paho client the callback receives (PublishMetaVia), not via pub.
	metaPublisher = b.PublishMetaVia
	// ant-mode /state: parse + record under the gate mutex only (cheap, never
	// blocks or publishes on the paho goroutine); the lock loop below
	// publishes the label and runs the park.
	antModeHandler = func(payload []byte) {
		gate.Apply(payload)
		kickLock()
	}
	// The startup hold runs from the MQTT connect, not from process start: a
	// slow broker must not use it up before the retained lock can arrive.
	antModeConnected = gate.StartHold
	go func() {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			case <-kick:
			}
			gate.Step()
			b.SetLock(gate.Label())
		}
	}()

	// 1. Connect MQTT with LWT and a /cmd subscription.
	mqttClient, err := connectMQTT(ctx, cfg, log)
	if err != nil {
		return fmt.Errorf("mqtt connect: %w", err)
	}
	defer sharedmqtt.DisconnectOffline(mqttClient, availabilityTopic(cfg), 500)
	pub.Client = mqttClient
	log.Info("MQTT connected", "broker", cfg.MQTT.Broker)

	// 2. Start the GS-232B inbound server (optional legacy control path). It
	// drives the same device the bridge does; resulting motion surfaces in
	// /state. Runs in its own goroutines; ctx closes the listener on shutdown.
	if cfg.GS232.Enabled {
		srv := &gs232.Server{
			Bind: cfg.GS232.Bind,
			Port: cfg.GS232.Port,
			H:    gsHandler{ctrl: gate, log: log},
			Log:  log,
		}
		go func() {
			if err := srv.Run(ctx); err != nil {
				log.Error("GS-232 server ended", "err", err)
			}
		}()
	}

	// 3. Start the PSTRotator UDP listener (optional legacy control path). It
	// drives the same device the bridge does; resulting motion surfaces in
	// /state. Runs in its own goroutine; ctx closes the socket on shutdown.
	if cfg.PSTRotator.Enabled {
		srv := &pstrotator.Server{
			Bind:  cfg.PSTRotator.Bind,
			Port:  cfg.PSTRotator.Port,
			H:     pstHandler{ctrl: gate, log: log},
			Reply: pstrotator.ReplyXML,
			Log:   log,
		}
		go func() {
			if err := srv.Run(ctx); err != nil {
				log.Error("PSTRotator UDP server ended", "err", err)
			}
		}()
	}

	// 4. Run the WRC WebSocket connection loop until ctx is cancelled.
	telemetry := func(st rotor.State) {
		b.HandleTelemetry(st)
		gate.Observe(st)
		kickLock()
	}
	offline := func() { gate.Observe(rotor.State{}) }
	return wsLoop(ctx, cfg, b, dev, telemetry, offline, log)
}

// cmdHandler is set by run() so the paho /cmd subscription callback (wired in
// connectMQTT's OnConnect, before the bridge reference is otherwise in scope)
// can dispatch into the bridge. Package var rather than a closure to keep
// connectMQTT's signature independent of bridge construction order.
var cmdHandler = func(payload []byte) {}

// metaPublisher is set by run() to b.PublishMetaVia so connectMQTT's OnConnect
// callback can publish the retained /meta birth certificate using the paho
// client it receives (before pub.Client is wired). Same package-var pattern as
// cmdHandler, for the same reason: OnConnect is wired inside connectMQTT,
// before the bridge reference is otherwise in scope there.
var metaPublisher = func(c pahomqtt.Client) {}

// antModeHandler is set by run() to feed the lock gate (same package-var
// pattern as cmdHandler).
var antModeHandler = func(payload []byte) {}

// antModeConnected is set by run() to start the lock gate's startup hold; the
// OnConnect callback calls it before subscribing to the ant-mode state.
var antModeConnected = func() {}

// subTimeout bounds each OnConnect subscribe Wait (review S1f).
const subTimeout = 10 * time.Second

// connectMQTT establishes the MQTT connection with a Last Will that marks the
// bridge offline, and subscribes to the /cmd topic on (re)connect. The initial
// Connect is ctx-aware: paho's Connect()/Wait() blocks ignoring our context, so
// without this a SIGTERM while the broker is unreachable (or auth is failing)
// can't interrupt the connect and systemd must SIGKILL after TimeoutStopSec.
func connectMQTT(ctx context.Context, cfg config.Config, log *slog.Logger) (pahomqtt.Client, error) {
	clientID := cfg.MQTT.ClientID
	if clientID == "" {
		// Derived from the slot address (model §8), so a duplicate connection
		// is diagnosable on the broker.
		clientID = cfg.MQTT.Site + "-" + cfg.MQTT.Station + "-" + slotName(cfg)
	}
	avail := availabilityTopic(cfg)
	cmd := cmdTopic(cfg)
	opts := sharedmqtt.Options(cfg.MQTT.Broker, clientID, avail, 5*time.Second, log)
	if cfg.MQTT.User != "" {
		opts.SetUsername(cfg.MQTT.User)
		opts.SetPassword(cfg.MQTT.Password)
	}
	opts.OnConnect = func(c pahomqtt.Client) {
		sharedmqtt.PublishOnline(c, avail)
		log.Info("MQTT (re)connected, published online LWT")
		// Publish the retained /meta birth certificate on every (re)connect so
		// hadiscovery (and any consumer) always sees a fresh certificate.
		metaPublisher(c)
		// The antenna-mode lock first, so its retained state lands before
		// any /cmd can (the gate also holds motion for a few seconds).
		if am := antModeTopic(cfg); am != "" {
			antModeConnected()
			sharedmqtt.Subscribe(c, am, 1, func(_ pahomqtt.Client, m pahomqtt.Message) {
				antModeHandler(m.Payload())
			}, subTimeout, log)
		}
		// /cmd is not retained; resubscribe on every reconnect. CmdHandler drops
		// a retained replay (e.g. a HA az write, which hadiscovery publishes
		// retained), so a reconnect never turns the rotator unattended (model
		// §8 rule 1). cmdHandler runs in paho's goroutine and only enqueues for
		// the /cmd worker, which reaches the WRC through the lock gate.
		sharedmqtt.Subscribe(c, cmd, 1, sharedmqtt.CmdHandler(log, func(p []byte) { cmdHandler(p) }), subTimeout, log)
	}

	client := pahomqtt.NewClient(opts)
	// Context-aware connect: paho's Connect().Wait() blocks ignoring ctx, so a
	// SIGTERM while the broker is unreachable (or auth is failing) can't
	// interrupt it and systemd must SIGKILL after TimeoutStopSec. sharedmqtt.Connect
	// bridges the wait through a goroutine + select on ctx.Done (see the
	// stationa memory on paho connect).
	if err := sharedmqtt.Connect(ctx, client); err != nil {
		return nil, err
	}
	return client, nil
}

// wsLoop dials the WRC, runs the status read loop, and restarts on failure with
// exponential backoff until ctx is cancelled.
func wsLoop(ctx context.Context, cfg config.Config, b *bridge.Bridge, dev *rotor.Device,
	telemetry func(rotor.State), offline func(), log *slog.Logger) error {
	backoff := initialBackoff

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		runStart := time.Now()
		runErr := dev.Run(ctx, telemetry)
		ran := time.Since(runStart) // run duration only, not the backoff sleep
		if ctx.Err() != nil {
			return ctx.Err()
		}
		log.Warn("WRC run ended", "err", runErr)
		b.SetDeviceOnline(false, fmt.Sprintf("wrc: %v", runErr))
		offline()
		// Reset before the sleep, so the reconnect after a healthy run is fast.
		backoff = resetBackoffAfterHealthyRun(backoff, ran)
		if !sleepCtx(ctx, backoff) {
			return ctx.Err()
		}
		backoff = scaleBackoff(backoff, maxBackoff)
	}
}

const (
	initialBackoff     = 2 * time.Second
	maxBackoff         = 60 * time.Second
	healthyRunForReset = time.Minute
)

// resetBackoffAfterHealthyRun returns initialBackoff when the run lasted at
// least healthyRunForReset, else cur. A run that lasted a while was a healthy
// episode; without the reset the backoff sits at maxBackoff after a few short
// drops over the days, and every later blip leaves the rotator offline (and a
// pending park waiting) for a full minute. A link that keeps failing fast
// still escalates to maxBackoff (same rule as acom1200s-pa-bridge).
func resetBackoffAfterHealthyRun(cur, ran time.Duration) time.Duration {
	if ran >= healthyRunForReset {
		return initialBackoff
	}
	return cur
}

// availabilityTopic returns the LWT topic: <site>/<station>/<slot>/status.
// slotName returns the configured slot, default "rotator".
func slotName(cfg config.Config) string {
	if cfg.MQTT.Slot == "" {
		return "rotator"
	}
	return cfg.MQTT.Slot
}

func availabilityTopic(cfg config.Config) string {
	return schema.StatusTopic(cfg.MQTT.Site, cfg.MQTT.Station, slotName(cfg))
}

// antModeTopic returns the antenna-mode slot's /state topic, or "" when the
// lock is disabled.
func antModeTopic(cfg config.Config) string {
	if cfg.MQTT.AntModeSlot == "" {
		return ""
	}
	return schema.StateTopic(cfg.MQTT.Site, cfg.MQTT.Station, cfg.MQTT.AntModeSlot)
}

// cmdTopic returns the /cmd topic: <site>/<station>/<slot>/cmd.
func cmdTopic(cfg config.Config) string {
	return schema.CmdTopic(cfg.MQTT.Site, cfg.MQTT.Station, slotName(cfg))
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func scaleBackoff(cur, max time.Duration) time.Duration {
	next := time.Duration(float64(cur) * 1.5)
	if next > max {
		next = max
	}
	return next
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
	return slog.New(h)
}

type slogAdapter struct{ l *slog.Logger }

func (s *slogAdapter) Infof(format string, args ...any)  { s.l.Info(fmt.Sprintf(format, args...)) }
func (s *slogAdapter) Warnf(format string, args ...any)  { s.l.Warn(fmt.Sprintf(format, args...)) }
func (s *slogAdapter) Errorf(format string, args ...any) { s.l.Error(fmt.Sprintf(format, args...)) }
func (s *slogAdapter) Debugf(format string, args ...any) { s.l.Debug(fmt.Sprintf(format, args...)) }
