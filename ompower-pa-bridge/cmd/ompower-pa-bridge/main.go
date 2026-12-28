// Command ompower-pa-bridge bridges an OM Power amplifier (OM2000A+) to MQTT
// using the station integration model (PA slot, same contract as
// acom1200s-pa-bridge). It speaks the amplifier's LAN protocol over the XPort
// data tunnel (TCP 10001). See ../../docs/ompower-device-protocol.md.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	pahomqtt "github.com/eclipse/paho.mqtt.golang"

	"codeberg.org/kgbvax/stationa/shared/logging"
	sharedmqtt "codeberg.org/kgbvax/stationa/shared/mqtt"
	schema "codeberg.org/kgbvax/stationa/shared/schema"

	"ompower-pa-bridge/internal/bridge"
	"ompower-pa-bridge/internal/config"
	"ompower-pa-bridge/internal/om"
)

func main() {
	fs := flag.NewFlagSet("ompower-pa-bridge", flag.ExitOnError)
	flags := config.RegisterFlags(fs)
	_ = fs.Parse(os.Args[1:])

	cfg, err := config.Load(flags)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ompower-pa-bridge: load config: %v\n", err)
		os.Exit(2)
	}
	if err := cfg.Validate(); err != nil {
		fmt.Fprintf(os.Stderr, "ompower-pa-bridge: %v\n", err)
		os.Exit(2)
	}

	logger := newLogger(cfg.Log.Level).With("component", "ompower-pa-bridge",
		"slot", cfg.MQTT.Site+"/"+cfg.MQTT.Station+"/"+cfg.MQTT.Slot)
	slog.SetDefault(logger)
	addr := net.JoinHostPort(cfg.Amp.Address, strconv.Itoa(cfg.Amp.Port))
	logger.Info("ompower-pa-bridge starting", "amp", addr, "allow_mode", cfg.Control.AllowMode, "allow_power", cfg.Control.AllowPower)

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	if err := run(ctx, cfg, addr, flags.Debug, logger); err != nil {
		if logging.CleanStop(ctx, err) {
			logger.Info("ompower-pa-bridge stopped")
			return
		}
		logger.Error("ompower-pa-bridge exited", "err", err)
		os.Exit(1)
	}
	logger.Info("ompower-pa-bridge stopped")
}

func run(ctx context.Context, cfg config.Config, addr string, debug bool, log *slog.Logger) error {
	adapter := &slogAdapter{log}
	pub := &sharedmqtt.PahoPublisher{}
	dev := om.New(addr, cfg.Control.AllowMode, debug, adapter)
	dev.AllowPower = cfg.Control.AllowPower

	b := bridge.New(bridge.Config{
		Site:          cfg.MQTT.Site,
		Station:       cfg.MQTT.Station,
		Slot:          cfg.MQTT.Slot,
		Location:      cfg.MQTT.Location,
		Host:          cfg.Host,
		DeviceModel:   cfg.Device.Model,
		DeviceSerial:  cfg.Device.Serial,
		DeviceLink:    cfg.Device.Link,
		MaxPowerW:     cfg.Device.MaxPowerW,
		Bands:         cfg.Device.Bands,
		ModeWritable:  cfg.Control.AllowMode,
		PowerWritable: cfg.Control.AllowPower,
		Commander:     dev,
	}, pub, adapter)

	// /cmd runs on one worker goroutine: the paho handler must never block.
	cmdCh := make(chan []byte, 8)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case p := <-cmdCh:
				b.HandleCommand(p)
			}
		}
	}()
	onCmd := func(p []byte) {
		select {
		case cmdCh <- p:
		default:
			log.Warn("/cmd queue full, dropping command")
		}
	}

	client, err := connectMQTT(ctx, cfg, onCmd, log)
	if err != nil {
		return fmt.Errorf("mqtt connect: %w", err)
	}
	status := schema.StatusTopic(cfg.MQTT.Site, cfg.MQTT.Station, cfg.MQTT.Slot)
	defer sharedmqtt.DisconnectOffline(client, status, 500)
	pub.Client = client
	log.Info("MQTT connected", "broker", cfg.MQTT.Broker)

	b.PublishMeta()
	return ampLoop(ctx, b, dev, log)
}

// ampLoop runs amplifier sessions until ctx ends, with exponential backoff
// between failed sessions. /status stays online throughout; the link state is
// /state.device_online.
func ampLoop(ctx context.Context, b *bridge.Bridge, dev *om.Device, log *slog.Logger) error {
	const initialBackoff, maxBackoff = 2 * time.Second, 60 * time.Second
	const healthyRun = time.Minute
	backoff := initialBackoff
	var lost logging.Streak
	b.SetDeviceOnline(false, "connecting")
	for {
		start := time.Now()
		err := dev.Run(ctx, func(st om.Status) {
			lost.Reset()
			b.HandleStatus(st)
		})
		if ctx.Err() != nil {
			return ctx.Err()
		}
		ran := time.Since(start)
		if errors.Is(err, om.ErrPassword) {
			log.Error("amplifier login impossible", "err", err)
		} else {
			lost.Fail(log, "amplifier session ended", "err", err)
		}
		b.SetDeviceOnline(false, err.Error())
		if ran >= healthyRun {
			backoff = initialBackoff
		} else if backoff = backoff * 3 / 2; backoff > maxBackoff {
			backoff = maxBackoff
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(backoff):
		}
	}
}

const subTimeout = 10 * time.Second

func connectMQTT(ctx context.Context, cfg config.Config, onCmd func([]byte), log *slog.Logger) (pahomqtt.Client, error) {
	clientID := cfg.MQTT.ClientID
	if clientID == "" {
		clientID = cfg.MQTT.Site + "-" + cfg.MQTT.Station + "-" + cfg.MQTT.Slot
	}
	status := schema.StatusTopic(cfg.MQTT.Site, cfg.MQTT.Station, cfg.MQTT.Slot)
	cmd := schema.CmdTopic(cfg.MQTT.Site, cfg.MQTT.Station, cfg.MQTT.Slot)
	opts := sharedmqtt.Options(cfg.MQTT.Broker, clientID, status, 5*time.Second, log)
	if cfg.MQTT.User != "" {
		opts.SetUsername(cfg.MQTT.User)
		opts.SetPassword(cfg.MQTT.Password)
	}
	opts.OnConnect = func(c pahomqtt.Client) {
		sharedmqtt.PublishOnline(c, status)
		log.Info("MQTT (re)connected, published online LWT")
		// CmdHandler drops retained /cmd deliveries (a stale retained
		// set_mode must not replay at a restart).
		sharedmqtt.Subscribe(c, cmd, 1, sharedmqtt.CmdHandler(log, onCmd), subTimeout, log)
	}
	client := pahomqtt.NewClient(opts)
	if err := sharedmqtt.Connect(ctx, client); err != nil {
		return nil, err
	}
	return client, nil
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
	return slog.New(logging.NewHandler(os.Stderr, &slog.HandlerOptions{Level: lv}))
}

type slogAdapter struct{ l *slog.Logger }

func (s *slogAdapter) Infof(format string, args ...any)  { s.l.Info(fmt.Sprintf(format, args...)) }
func (s *slogAdapter) Warnf(format string, args ...any)  { s.l.Warn(fmt.Sprintf(format, args...)) }
func (s *slogAdapter) Errorf(format string, args ...any) { s.l.Error(fmt.Sprintf(format, args...)) }
func (s *slogAdapter) Debugf(format string, args ...any) { s.l.Debug(fmt.Sprintf(format, args...)) }
