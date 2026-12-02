// Command winpc-power-bridge runs on the Windows shack PC (bwpc) and publishes
// the station integration-model slot muehle/power/shack-pc. It reports that
// the PC is awake plus the user-idle time, and on /cmd {"action":"sleep"} it
// puts the PC to sleep (S3) if nobody has used keyboard or mouse for
// min_user_idle_minutes. On /cmd {"action":"shutdown"} it shuts the PC down
// under the same guard. powerseq wakes it again with Wake-on-LAN. On
// /cmd ensure_program and stop_program it starts, checks and ends the station
// programs of the [[program]] list, and it holds a power request while a
// powerseq start chain runs or a 75auto session is active.
//
// It runs as a hidden logon Task Scheduler task in the interactive user
// session (GetLastInputInfo only sees that session), not as a service. See
// CLAUDE.md and docs/winpc-power-bridge-mqtt-api.md.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	pahomqtt "github.com/eclipse/paho.mqtt.golang"

	"codeberg.org/kgbvax/stationa/shared/logging"
	sharedmqtt "codeberg.org/kgbvax/stationa/shared/mqtt"
	schema "codeberg.org/kgbvax/stationa/shared/schema"

	"winpc-power-bridge/internal/bridge"
	"winpc-power-bridge/internal/config"
	"winpc-power-bridge/internal/programs"
	"winpc-power-bridge/internal/tailnet"
	"winpc-power-bridge/internal/winpower"
)

const component = "winpc-power-bridge"

const (
	// publishTimeout bounds every token Wait, so a stalled broker cannot park
	// the jobs worker (review S1b pattern).
	publishTimeout = 10 * time.Second
	// subTimeout bounds the OnConnect subscribe Wait (review S1f).
	subTimeout = 10 * time.Second
	// offlineTimeout bounds the explicit "offline" publish before suspend.
	offlineTimeout = 5 * time.Second
	// disconnectQuiesceMs lets paho flush in-flight packets on Disconnect.
	disconnectQuiesceMs = 500
	// logRotateBytes: a log file above this size is moved to <file>.1 at start.
	logRotateBytes = 5 << 20
	// shutdownGrace is how long the agent waits, offline, for Windows to end
	// it after a started shutdown. A process that is still alive then means
	// that a program or the user cancelled the shutdown: the agent reconnects
	// and reports the failure. powerseq's wait-pc-off step holds the offline
	// status longer than this (hold_ms 150000), so a cancelled shutdown can
	// never pass it and the PC mains stay on.
	shutdownGrace = 90 * time.Second
	// holdInterval is how often the power request is re-evaluated, so that a
	// 75auto heartbeat that stops releases it soon after the fresh window.
	holdInterval = 5 * time.Second
)

func main() {
	fs := flag.NewFlagSet(component, flag.ExitOnError)
	flags := config.RegisterFlags(fs)
	_ = fs.Parse(os.Args[1:])

	cfg, err := config.Load(flags)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: load config: %v\n", component, err)
		os.Exit(2)
	}
	if err := cfg.Validate(); err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", component, err)
		os.Exit(2)
	}

	logger, closeLog, err := newLogger(cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: open log file: %v\n", component, err)
		os.Exit(2)
	}
	defer closeLog()
	slog.SetDefault(logger)

	slotBase := schema.SlotBase(cfg.MQTT.Site, cfg.MQTT.Station, cfg.MQTT.Slot)
	log := logger.With("slot", slotBase)
	log.Info(component+" starting", "config", cfg.Path(), "broker", cfg.MQTT.Broker,
		"min_user_idle_minutes", cfg.Sleep.MinUserIdleMinutes)
	if cfg.MQTT.Password == "" && cfg.MQTT.User != "" {
		log.Warn("no MQTT password: set " + config.EnvPrefix + "MQTT_PASSWORD or [mqtt] password")
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	if err := run(ctx, cfg, log); err != nil && !logging.CleanStop(ctx, err) {
		log.Error(component+" exited", "err", err)
		closeLog()
		os.Exit(1)
	}
	log.Info(component + " stopped")
}

// run owns the jobs worker, the bridge and the MQTT session until ctx ends.
func run(ctx context.Context, cfg config.Config, log *slog.Logger) error {
	jobs := make(chan func(), 64)
	go sharedmqtt.RunJobs(ctx, jobs)

	act := &programs.Activity{}
	hold := programs.NewPowerHold(act,
		programs.NewSystemPowerRequest("winpc-power-bridge: 75auto start chain or session active"), log)
	nudge := make(chan struct{}, 1)
	go runPowerHold(ctx, hold, nudge)

	mgr := programs.New(ctx, programs.Options{
		Programs:      cfg.Programs,
		Proc:          programs.OSProc{},
		OwnedFile:     cfg.OwnedFilePath(),
		SessionActive: func() bool { return act.SessionActive(time.Now()) },
		Log:           log,
	})

	s := &session{cfg: cfg, log: log, jobs: jobs, act: act, nudge: nudge}
	s.statusTopic = schema.StatusTopic(cfg.MQTT.Site, cfg.MQTT.Station, cfg.MQTT.Slot)
	s.cmdTopic = schema.CmdTopic(cfg.MQTT.Site, cfg.MQTT.Station, cfg.MQTT.Slot)

	s.b = bridge.New(bridge.Config{
		Site:         cfg.MQTT.Site,
		Station:      cfg.MQTT.Station,
		Slot:         cfg.MQTT.Slot,
		Location:     cfg.Location,
		Host:         cfg.Host,
		DeviceModel:  cfg.Device.Model,
		DeviceSerial: cfg.Device.Serial,
		Link:         cfg.Device.Link,
		MinUserIdle:  time.Duration(cfg.Sleep.MinUserIdleMinutes) * time.Minute,
	}, s, winpower.UserIdle,
		func() error { return s.sleep(ctx) },
		func() error { return s.shutdown(ctx) },
		mgr, log)

	if err := s.connect(ctx); err != nil {
		return err
	}
	defer s.disconnect()

	interval := time.Duration(cfg.State.IntervalS) * time.Second
	tick := time.NewTicker(interval)
	defer tick.Stop()
	// A gap of more than 3 intervals between two ticks means that the PC slept.
	resume := tailnet.NewResumeDetector(3*interval, time.Now())
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case now := <-tick.C:
			sharedmqtt.Enqueue(jobs, s.b.Tick)
			if resume.Tick(now) && cfg.Tailscale.PingAfterResume {
				go pingTailnet(ctx, cfg.Tailscale.Path, log)
			}
		}
	}
}

// runPowerHold re-evaluates the power request on every activity message
// (nudge) and every holdInterval, on its own goroutine: a long ensure_program
// on the jobs worker must not delay the release or the hold.
func runPowerHold(ctx context.Context, hold *programs.PowerHold, nudge <-chan struct{}) {
	t := time.NewTicker(holdInterval)
	defer t.Stop()
	for {
		hold.Update(time.Now())
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-nudge:
		}
	}
}

// pingTailnet opens the Tailscale tunnels from this PC to its online peers
// after a resume from sleep (see package tailnet). It runs in its own
// goroutine: a `tailscale ping` can take seconds and must not delay /state.
func pingTailnet(ctx context.Context, exe string, log *slog.Logger) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	res, err := tailnet.PingPeers(ctx, tailnet.ExecRunner, exe)
	switch {
	case errors.Is(err, tailnet.ErrNoTailscale):
		log.Warn("resume: tailscale program not found, tunnels not refreshed", "path", exe)
	case err != nil:
		log.Warn("resume: tailscale tunnels not refreshed", "err", err)
	default:
		log.Info("resume: tailscale tunnels refreshed", "peers", res.Peers, "answered", res.Pinged)
	}
}

// session owns the current paho client. A paho client is not reused after
// Disconnect (paho warns that reuse may panic), so every connect — at start
// and after each resume from sleep — builds a fresh client from the same
// options. The bridge publishes through the session (bridge.Publisher), so it
// never holds a stale client.
type session struct {
	cfg         config.Config
	log         *slog.Logger
	jobs        chan func()
	b           *bridge.Bridge
	statusTopic string
	cmdTopic    string
	// act takes the powerseq and 75auto activity for the power request.
	act   *programs.Activity
	nudge chan struct{}

	mu     sync.Mutex
	client pahomqtt.Client
}

// Publish implements bridge.Publisher on the current client (QoS 1).
func (s *session) Publish(topic string, retained bool, payload []byte) error {
	c := s.current()
	if c == nil || !c.IsConnected() {
		return bridge.ErrNotConnected
	}
	tok := c.Publish(topic, 1, retained, payload)
	if !tok.WaitTimeout(publishTimeout) {
		return fmt.Errorf("publish %s: timed out after %s", topic, publishTimeout)
	}
	return tok.Error()
}

func (s *session) current() pahomqtt.Client {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.client
}

func (s *session) setClient(c pahomqtt.Client) {
	s.mu.Lock()
	s.client = c
	s.mu.Unlock()
}

// connect builds a fresh client and connects it. ConnectRetry keeps the
// connect token pending until the broker is reachable (network still coming
// up at logon or right after resume); sharedmqtt.Connect makes the wait
// ctx-aware.
func (s *session) connect(ctx context.Context) error {
	c := pahomqtt.NewClient(s.options())
	s.setClient(c)
	if err := sharedmqtt.Connect(ctx, c); err != nil {
		s.setClient(nil)
		return fmt.Errorf("mqtt connect: %w", err)
	}
	return nil
}

// disconnect publishes "offline" and closes the current client cleanly. A
// clean DISCONNECT suppresses the LWT, so the explicit "offline" is required.
func (s *session) disconnect() {
	c := s.current()
	if c == nil {
		return
	}
	if c.IsConnected() {
		tok := c.Publish(s.statusTopic, 1, true, []byte("offline"))
		if !tok.WaitTimeout(offlineTimeout) || tok.Error() != nil {
			s.log.Warn("publish offline before disconnect failed", "err", tok.Error())
		}
	}
	c.Disconnect(disconnectQuiesceMs)
	s.setClient(nil)
}

// sleep is the bridge's SuspendFunc. It runs on the jobs worker after the
// guard passed: check that the machine can suspend (refuse without a /status
// flap if not), go offline on the bus, disconnect, suspend, and — once
// SetSuspendState returns on resume — reconnect with a fresh client. The
// OnConnect of the new client republishes online + /meta + /state.
func (s *session) sleep(ctx context.Context) error {
	if err := winpower.CanSuspend(); err != nil {
		return err
	}
	s.disconnect()
	suspendErr := winpower.Suspend()
	if suspendErr != nil {
		s.log.Error("suspend failed; reconnecting", "err", suspendErr)
	}
	if err := s.connect(ctx); err != nil {
		return errors.Join(suspendErr, err)
	}
	return suspendErr
}

// shutdown is the bridge's ShutdownFunc. It runs on the jobs worker after the
// guard passed. ExitWindowsEx only starts the shutdown, so the agent asks
// for it first and goes offline on the bus only when Windows accepted it: a
// refused shutdown never shows /status offline (powerseq cuts the PC mains
// after the offline status). Then it waits for Windows to end the process.
// If it is still alive after shutdownGrace, the shutdown was cancelled: it
// reconnects and returns an error.
func (s *session) shutdown(ctx context.Context) error {
	if err := winpower.Shutdown(); err != nil {
		return err
	}
	s.disconnect()
	t := time.NewTimer(shutdownGrace)
	defer t.Stop()
	select {
	case <-ctx.Done():
		// The normal end of a shutdown that ends the process cleanly.
		return ctx.Err()
	case <-t.C:
	}
	s.log.Error("shutdown did not happen; reconnecting", "waited", shutdownGrace)
	cancelled := fmt.Errorf("Windows still running %s after the shutdown started (cancelled by a program or the user?)", shutdownGrace)
	if err := s.connect(ctx); err != nil {
		return errors.Join(cancelled, err)
	}
	return cancelled
}

func (s *session) options() *pahomqtt.ClientOptions {
	cfg := s.cfg.MQTT
	opts := pahomqtt.NewClientOptions()
	opts.AddBroker(cfg.Broker)
	opts.SetClientID(cfg.ClientID)
	if cfg.User != "" {
		opts.SetUsername(cfg.User)
		opts.SetPassword(cfg.Password)
	}
	// Clean session: /cmd is subscribed at QoS 0 and nothing may be queued for
	// this client while the PC sleeps — a sleep command must never be
	// delivered late, after a wake.
	opts.SetCleanSession(true)
	opts.SetAutoReconnect(true)
	opts.SetConnectRetry(true)
	opts.SetConnectRetryInterval(5 * time.Second)
	opts.SetMaxReconnectInterval(30 * time.Second)
	opts.SetKeepAlive(30 * time.Second)
	opts.SetWill(s.statusTopic, "offline", 1, true)

	opts.OnConnect = func(c pahomqtt.Client) {
		s.log.Info("MQTT (re)connected", "broker", cfg.Broker)
		c.Publish(s.statusTopic, 1, true, []byte("online")) // no Wait on the OnConnect goroutine
		sharedmqtt.Enqueue(s.jobs, func() {
			s.b.PublishMeta()
			s.b.PublishState()
		})
		// /cmd at QoS 0: one-shot, never queued. Retained replays are dropped
		// in bridge.HandleCommand (m.Retained()).
		tok := c.Subscribe(s.cmdTopic, 0, func(_ pahomqtt.Client, m pahomqtt.Message) {
			retained := m.Retained()
			payload := append([]byte(nil), m.Payload()...) // only valid during the handler
			sharedmqtt.Enqueue(s.jobs, func() { s.b.HandleCommand(retained, payload) })
		})
		if !tok.WaitTimeout(subTimeout) || tok.Error() != nil {
			s.log.Error("subscribe cmd failed", "topic", s.cmdTopic, "err", tok.Error())
		}
		s.subscribeActivity(c)
	}
	opts.OnConnectionLost = func(_ pahomqtt.Client, err error) {
		s.log.Warn("MQTT connection lost", "err", err)
	}
	return opts
}

// subscribeActivity subscribes the powerseq /state (chain) and /status and the 75auto
// /state and /beat. The handlers only parse and record (programs.Activity is
// cheap and locked) and nudge the power-hold goroutine; they never publish.
func (s *session) subscribeActivity(c pahomqtt.Client) {
	site := s.cfg.MQTT.Site
	poke := func() {
		select {
		case s.nudge <- struct{}{}:
		default:
		}
	}
	subs := map[string]pahomqtt.MessageHandler{
		schema.StateTopic(site, "hf", "power-seq"): func(_ pahomqtt.Client, m pahomqtt.Message) {
			s.act.PowerSeqState(m.Payload(), time.Now())
			poke()
		},
		schema.StatusTopic(site, "hf", "power-seq"): func(_ pahomqtt.Client, m pahomqtt.Message) {
			s.act.PowerSeqStatus(m.Payload())
			poke()
		},
		schema.StateTopic(site, "hf", "auto-op"): func(_ pahomqtt.Client, m pahomqtt.Message) {
			s.act.AutoOpState(m.Payload(), m.Retained(), time.Now())
			poke()
		},
		schema.SiblingTopic(site, "hf", "auto-op", "beat"): func(_ pahomqtt.Client, _ pahomqtt.Message) {
			s.act.AutoOpBeat(time.Now())
			poke()
		},
	}
	for topic, h := range subs {
		tok := c.Subscribe(topic, 0, h)
		if !tok.WaitTimeout(subTimeout) || tok.Error() != nil {
			s.log.Error("subscribe failed", "topic", topic, "err", tok.Error())
		}
	}
}

// newLogger builds the root slog logger (logging convention §1: text handler,
// constant component attr). Windows exception (CLAUDE.md): with [log] file set
// the output goes to that file only — the hidden GUI-subsystem process has no
// usable stderr. A file above logRotateBytes is moved to <file>.1 at start.
func newLogger(cfg config.Config) (*slog.Logger, func(), error) {
	var lv slog.Level
	switch cfg.Log.Level {
	case "debug":
		lv = slog.LevelDebug
	case "warn":
		lv = slog.LevelWarn
	case "error":
		lv = slog.LevelError
	default:
		lv = slog.LevelInfo
	}
	var w io.Writer = os.Stderr
	closeFn := func() {}
	if path := cfg.LogFilePath(); path != "" {
		if fi, err := os.Stat(path); err == nil && fi.Size() > logRotateBytes {
			_ = os.Rename(path, path+".1")
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return nil, nil, err
		}
		w = f
		var once sync.Once
		closeFn = func() { once.Do(func() { _ = f.Close() }) }
	}
	h := slog.NewTextHandler(w, &slog.HandlerOptions{Level: lv})
	return slog.New(h).With("component", component), closeFn, nil
}
