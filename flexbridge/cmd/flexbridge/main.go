// Command flexbridge observes a FlexRadio 6000-series radio and mirrors its
// state to MQTT using the station integration model. See README.md for details.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	pahomqtt "github.com/eclipse/paho.mqtt.golang"

	"codeberg.org/kgbvax/stationa/shared/logging"
	sharedmqtt "codeberg.org/kgbvax/stationa/shared/mqtt"
	schema "codeberg.org/kgbvax/stationa/shared/schema"

	"flexbridge/internal/bridge"
	"flexbridge/internal/config"
	"flexbridge/internal/flexradio"
	"flexbridge/internal/ha"
	"flexbridge/internal/rigctld"
)

func main() {
	fs := flag.NewFlagSet("flexbridge", flag.ExitOnError)
	flags := config.RegisterFlags(fs)
	_ = fs.Parse(os.Args[1:])

	cfg, err := config.Load(flags)
	if err != nil {
		fmt.Fprintf(os.Stderr, "flexbridge: load config: %v\n", err)
		os.Exit(2)
	}
	if cfg.MQTT.Site == "" || cfg.MQTT.Station == "" {
		// Station-model addressing is mandatory (model §2/§8.1): without site
		// and station the slot topics would be malformed.
		fmt.Fprintln(os.Stderr, "flexbridge: mqtt site and station must be configured for station-model addressing")
		os.Exit(2)
	}

	// Logging convention §2: constant component attr on the root logger (also the
	// slog default, which device adapters log through) and the slot address.
	logger := newLogger(cfg.Log.Level).With("component", "flexbridge",
		"slot", cfg.MQTT.Site+"/"+cfg.MQTT.Station+"/"+cfg.MQTT.Slot)
	slog.SetDefault(logger)
	logger.Info("flexbridge starting")

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	if err := run(ctx, cfg, logger); err != nil {
		// A SIGTERM/SIGINT cancels the root context; that's a clean shutdown,
		// not a failure — exit 0 so `systemctl stop` doesn't report FAILURE.
		if logging.CleanStop(ctx, err) {
			logger.Info("flexbridge stopped")
			return
		}
		logger.Error("flexbridge exited", "err", err)
		os.Exit(1)
	}
	logger.Info("flexbridge stopped")
}

func run(ctx context.Context, cfg config.Config, log *slog.Logger) error {
	// Construct the publisher and bridge BEFORE connecting MQTT so the /cmd
	// handler is wired before OnConnect fires (OnConnect subscribes to /cmd and
	// dispatches into the bridge). pub.Client is assigned before the connect
	// (step 1).
	pub := &sharedmqtt.PahoPublisher{}
	b := bridge.New(bridge.Config{
		Site:                cfg.MQTT.Site,
		Station:             cfg.MQTT.Station,
		Slot:                cfg.MQTT.Slot,
		Location:            cfg.MQTT.Location,
		DiscoveryPrefix:     cfg.MQTT.DiscoveryPrefix,
		AvailTopic:          availabilityTopic(cfg),
		PublishHADiscovery:  cfg.MQTT.PublishHADiscovery,
		PowerLimitMechanism: cfg.PowerLimit.Mechanism,
		PAOperateLimitW:     cfg.PowerLimit.PAOperateW,
		AllowCrossBandSplit: cfg.Split.AllowCrossBand,
		BandTargetStation:   cfg.BandTargetStation,
	}, pub, &slogAdapter{log})

	// /cmd dispatch: paho runs message handlers on its own goroutine, and a DVK
	// command writes to the radio TCP socket (a blocking write with a deadline),
	// so the handler must not call the bridge inline. Funnel commands through a
	// bounded channel to a single sharedmqtt.RunJobs worker: the handler Enqueues
	// non-blocking, the worker runs HandleCommand serially. See the stationa
	// memory on paho handlers: never do blocking work in the message callback.
	jobs := make(chan func(), 32)
	go sharedmqtt.RunJobs(ctx, jobs)
	cmdHandler = func(payload []byte) {
		// paho reuses the message buffer after the handler returns; copy it.
		p := append([]byte(nil), payload...)
		sharedmqtt.Enqueue(jobs, func() { b.HandleCommand(p) })
	}

	paStateHandler = func(payload []byte) {
		p := append([]byte(nil), payload...)
		sharedmqtt.Enqueue(jobs, func() { b.HandlePAState(p) })
	}
	paStatusHandler = func(payload []byte) {
		p := append([]byte(nil), payload...)
		sharedmqtt.Enqueue(jobs, func() { b.HandlePAStatus(p) })
	}

	// 1. Connect MQTT with LWT and a /cmd subscription. pub.Client is assigned
	// BEFORE the connect: OnConnect subscribes /cmd on paho's goroutine while
	// Connect is still returning, and a /cmd arriving in that window runs
	// HandleCommand (which publishes /state through pub) on the jobs worker.
	// Assigned after Connect, that was a data race and a nil-interface panic.
	mqttClient := newMQTTClient(cfg, log)
	pub.Client = mqttClient
	if err := sharedmqtt.Connect(ctx, mqttClient); err != nil {
		return fmt.Errorf("mqtt connect: %w", err)
	}
	defer sharedmqtt.DisconnectOffline(mqttClient, availabilityTopic(cfg), 500)
	log.Info("MQTT connected", "broker", cfg.MQTT.Broker)

	// 2. Periodic /state heartbeat while the radio link is live: every other
	// /state publisher here is change-gated, so a quiet RX band would otherwise
	// produce no publishes and recency-based consumers would starve. The
	// heartbeat self-suspends whenever device_online=false. See
	// Bridge.StateHeartbeat.
	go b.StateHeartbeat(ctx, bridge.DefaultStateHeartbeat)

	// 2b. RF power-ceiling enforcer (set_rf_power_limit from tx-guard): clamps
	// against the radio's transmit status bridge-locally. Process lifetime, like
	// the heartbeat; it no-ops while the radio is offline or no ceiling is known.
	go b.RunPowerLimit(ctx)
	log.Info("rf power limit enforcer started", "mechanism", cfg.PowerLimit.Mechanism, "pa_operate_w", cfg.PowerLimit.PAOperateW)

	// 2c. Hamlib rigctld emulation for loggers / digimode programs (optional).
	if cfg.Rigctld.Listen != "" {
		srv := rigctld.New(b, "flexbridge FlexRadio rigctld emulation", log)
		// Bind before going on: a taken port must fail the start (systemd
		// restarts, the journal shows why), not leave CAT silently dead.
		ln, err := srv.Listen(cfg.Rigctld.Listen)
		if err != nil {
			return fmt.Errorf("rigctld listen %s: %w", cfg.Rigctld.Listen, err)
		}
		go func() {
			if err := srv.Serve(ctx, ln); err != nil && ctx.Err() == nil {
				log.Error("rigctld listener stopped", "err", err)
			}
		}()
		log.Info("rigctld emulation listening", "addr", ln.Addr().String())
	}

	// 3. Run the radio-connection loop until ctx is cancelled.
	_, err := radioLoop(ctx, cfg, b, pub, log)
	return err
}

// cmdHandler is set by run() so the paho /cmd subscription callback (wired in
// newMQTTClient's OnConnect, before the bridge reference is otherwise in scope)
// can dispatch into the bridge. Package var rather than a closure to keep
// newMQTTClient's signature independent of bridge construction order.
var cmdHandler = func(payload []byte) {}

// paStateHandler and paStatusHandler are set by run() like cmdHandler; they
// feed the PA slot's /state and /status to the PA power rule.
var (
	paStateHandler  = func(payload []byte) {}
	paStatusHandler = func(payload []byte) {}
)

// paSlot is the PA slot of the same station (power_limit.pa_operate_w).
const paSlot = "pa"

// subTimeout bounds each OnConnect subscribe Wait (review S1f).
const subTimeout = 10 * time.Second

// newMQTTClient builds the paho client with a Last Will that marks the bridge
// offline and an OnConnect that publishes online and subscribes /cmd. It does
// not connect.
func newMQTTClient(cfg config.Config, log *slog.Logger) pahomqtt.Client {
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
		// /cmd is not retained (DVK is one-shot); resubscribe on every reconnect.
		// CmdHandler drops a retained delivery (an old intent, e.g. a HA select
		// write or a set_rf_power): never re-executed on a reconnect (model §8 rule 1).
		sharedmqtt.Subscribe(c, cmd, 1, sharedmqtt.CmdHandler(log, func(p []byte) { cmdHandler(p) }), subTimeout, log)
		if cfg.PowerLimit.PAOperateW > 0 {
			// Retained state, not intent: the retained delivery sets the ceiling
			// right after a start.
			sharedmqtt.Subscribe(c, schema.StatusTopic(cfg.MQTT.Site, cfg.MQTT.Station, paSlot), 1,
				func(_ pahomqtt.Client, m pahomqtt.Message) { paStatusHandler(m.Payload()) }, subTimeout, log)
			sharedmqtt.Subscribe(c, schema.StateTopic(cfg.MQTT.Site, cfg.MQTT.Station, paSlot), 1,
				func(_ pahomqtt.Client, m pahomqtt.Message) { paStateHandler(m.Payload()) }, subTimeout, log)
		}
	}

	// Not connected here: run() assigns the publisher's client first, then
	// connects with sharedmqtt.Connect. That connect is context-aware: paho's
	// Connect().Wait() blocks ignoring ctx, so a SIGTERM while the broker is
	// unreachable (or auth is failing) could not interrupt it and systemd
	// would SIGKILL after TimeoutStopSec.
	return pahomqtt.NewClient(opts)
}

// availabilityTopic returns the LWT topic: <site>/<station>/<slot>/status.
// Site and station are validated non-empty at startup.
// slotName returns the configured slot, default "radio".
func slotName(cfg config.Config) string {
	if cfg.MQTT.Slot == "" {
		return "radio"
	}
	return cfg.MQTT.Slot
}

func availabilityTopic(cfg config.Config) string {
	return schema.StatusTopic(cfg.MQTT.Site, cfg.MQTT.Station, slotName(cfg))
}

// cmdTopic returns the /cmd topic: <site>/<station>/<slot>/cmd.
func cmdTopic(cfg config.Config) string {
	return schema.CmdTopic(cfg.MQTT.Site, cfg.MQTT.Station, slotName(cfg))
}

// radioLoop connects to the radio, runs the bridge, and reconnects on
// failure until ctx is cancelled.
func radioLoop(ctx context.Context, cfg config.Config, b *bridge.Bridge, pub *sharedmqtt.PahoPublisher, log *slog.Logger) (string, error) {
	const maxBackoff = 60 * time.Second
	const backoffResetAfter = time.Minute // a connection that lived this long was healthy
	backoff := 2 * time.Second
	var lost logging.Streak // one Warn per outage, not per retry (radio powered off)

	for {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}

		host, serial, err := resolveRadio(ctx, cfg, log)
		if err != nil {
			lost.Fail(log, "radio discovery failed", "err", err)
			if !sleepCtx(ctx, backoff) {
				return "", ctx.Err()
			}
			backoff = scaleBackoff(backoff, maxBackoff)
			continue
		}
		// NOTE: do NOT call SetDevice here. The serial returned by resolveRadio
		// may be a placeholder ("flexradio") when discovery failed but a host is
		// configured — publishing /meta now would clobber the real retained
		// birth certificate with a bogus FLEX-6000/flexradio identity on every
		// retry while the radio is off. SetDevice is called only from runOnce
		// after a successful handshake, so /meta is (re)written solely with the
		// radio's real identity (or left untouched when the radio is unreachable).
		log.Info("radio resolved", "host", host, "serial", serial)

		start := time.Now()
		runErr := runOnce(ctx, cfg, host, b, log)

		if ctx.Err() != nil {
			return serial, ctx.Err()
		}
		// A connection that lived a while was genuinely healthy — re-arm the
		// fast path. Without this the backoff only ever grows: after one long
		// outage, every later reconnect (even hours later) waits the full 60 s.
		if time.Since(start) >= backoffResetAfter {
			backoff = 2 * time.Second
			lost.Reset()
		}
		lost.Fail(log, "radio connection lost", "err", runErr)
		b.Reset()
		if !sleepCtx(ctx, backoff) {
			return serial, ctx.Err()
		}
		backoff = scaleBackoff(backoff, maxBackoff)
	}
}

// resolveRadio returns the radio host (and serial) to connect to.
func resolveRadio(ctx context.Context, cfg config.Config, log *slog.Logger) (host, serial string, err error) {
	if cfg.RadioHost != "" {
		if cfg.RadioSerial != "" {
			return cfg.RadioHost, cfg.RadioSerial, nil
		}
		dctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		if d, derr := flexradio.Discover(dctx, ""); derr == nil && d != nil {
			return cfg.RadioHost, d.Serial, nil
		}
		return cfg.RadioHost, defaultSerial(cfg), nil
	}
	dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	d, err := flexradio.Discover(dctx, cfg.RadioSerial)
	if err != nil {
		return "", "", err
	}
	if d.IP == nil {
		return "", "", fmt.Errorf("discovery reply had no IP")
	}
	return d.IP.String(), d.Serial, nil
}

// runOnce performs one full connect/handshake/run cycle against the radio.
func runOnce(ctx context.Context, cfg config.Config, host string, b *bridge.Bridge, log *slog.Logger) error {
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()

	client, err := flexradio.Dial(cctx, host)
	if err != nil {
		return fmt.Errorf("dial radio: %w", err)
	}
	defer client.Close()
	go func() { <-cctx.Done(); client.Close() }()
	log.Info("TCP connected to radio", "host", host)

	client.SetHandler(func(f flexradio.Frame) {
		if f.Kind == flexradio.FrameStatus {
			b.HandleStatus(f)
		}
	})

	// Replies to the commands the bridge sends: a refused command is logged
	// with the radio's error code instead of vanishing.
	client.SetReplyHandler(b.HandleReply)

	info, err := client.Handshake(cctx)
	if err != nil {
		return fmt.Errorf("handshake: %w", err)
	}
	if info.Serial != "" {
		b.SetDevice(ha.Device{
			Serial:   info.Serial,
			Model:    info.Model,
			Name:     "FlexRadio " + info.Model,
			Firmware: info.Firmware,
		})
		log.Info("radio identified", "model", info.Model, "serial", info.Serial, "firmware", info.Firmware)
	} else {
		// No identity: /meta and HA discovery need the serial and stay
		// unpublished, but the link is up and the radio takes commands.
		log.Warn("radio did not report a serial in the info reply; /meta not published")
	}
	b.MarkOnline()
	// The *Client implements flexradio.Commander. Install it so /cmd intent
	// reaches the radio and the power-ceiling enforcer re-applies a held
	// ceiling; Reset() clears it on disconnect.
	b.SetCommander(client)
	log.Info("handshake complete; observing")

	return client.Run(cctx)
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

func defaultSerial(cfg config.Config) string {
	if cfg.RadioSerial != "" {
		return cfg.RadioSerial
	}
	return "flexradio"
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

func (s *slogAdapter) Infof(format string, args ...any) {
	s.l.Info(fmt.Sprintf(format, args...))
}
func (s *slogAdapter) Warnf(format string, args ...any) {
	s.l.Warn(fmt.Sprintf(format, args...))
}
func (s *slogAdapter) Errorf(format string, args ...any) {
	s.l.Error(fmt.Sprintf(format, args...))
}
func (s *slogAdapter) Debugf(format string, args ...any) {
	s.l.Debug(fmt.Sprintf(format, args...))
}
