package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	pahomqtt "github.com/eclipse/paho.mqtt.golang"

	sharedmqtt "codeberg.org/kgbvax/stationa/shared/mqtt"

	"antcompare/internal/abtest"
	"antcompare/internal/autoop"
	"antcompare/internal/clock"
	"antcompare/internal/export"
	"antcompare/internal/session"
	"antcompare/internal/store"
)

// horstFetcher is the real horstreporter for the orchestrator.
type horstFetcher struct{ h export.Horst }

func (f horstFetcher) Ping(ctx context.Context) error { return f.h.Ping(ctx) }

func (f horstFetcher) Fetch(ctx context.Context, calls []string, expectB bool, t0, t1 time.Time) ([]export.HorstSpot, error) {
	return f.h.Calls(ctx, calls, expectB, t0, t1)
}

// cmdTest runs the two-call antenna A/B test through 75auto, then waits for the
// PSKReporter uploads and runs the analysis.
func cmdTest(args []string, log *slog.Logger) error {
	home, _ := os.UserHomeDir()
	fs := flag.NewFlagSet("test", flag.ExitOnError)
	primary := fs.String("call", "DL9ET", "configured call of WSJT-X for regular operation; the test starts and ends on it")
	callA := fs.String("call-a", "DL9ET", "test call on antenna A (the configured call or base call + suffix, in [remote] my_calls)")
	callB := fs.String("call-b", "DL9ET/P", "test call on antenna B; empty = one call (call A on both antennas)")
	control := fs.String("control", "", "\"calls\": the antenna stays on A and only the calls alternate (control run)")
	a := fs.String("a", "port3:Vertical", "reference antenna port:label")
	b := fs.String("b", "port6:Fan dipole", "compared antenna port:label")
	band := fs.String("band", "40m", "test band (must have an antenna-select band choice)")
	block := fs.Int("block", 8, "FT8 slots per block: even, at least 6 (8 = 2 min)")
	dur := fs.Duration("duration", 90*time.Minute, "length of the block loop (after the warm-up)")
	warmup := fs.Duration("warmup", 3*time.Minute, "warm-up on call A before the first block")
	uploadWait := fs.Duration("upload-wait", 12*time.Minute, "longest wait for the PSKReporter uploads after the run (0 = none)")
	mode := fs.String("mode", "auto", "auto = 75auto calls CQ; observe = call changes and switching without TX")
	noAutoop := fs.Bool("no-autoop", false, "no 75auto: only switch the antenna (RX run; you transmit yourself or not at all)")
	preflightOnly := fs.Bool("preflight-only", false, "run the checks and stop; nothing is sent")
	wake := fs.Bool("wake", false, "wake the shack PC (TCP poke) when auto-op is offline")
	wakeAddr := fs.String("wake-addr", "192.168.1.197:3389", "address the -wake poke connects to")
	tag := fs.String("tag", "", "tag stored with the run")
	dir := fs.String("dir", "", "store directory (default $ANTCOMPARE_DIR, $XDG_DATA_HOME/antcompare, ~/.local/share/antcompare)")
	keyFile := fs.String("key", filepath.Join(home, ".config/stationa/auto-op.key"), "auto-op signing key file (64 hex digits)")
	autoPrefix := fs.String("autoop-prefix", "muehle/hf/auto-op", "topic prefix of the auto-op slot")
	ruleSet := fs.String("rule-set", abtest.DefaultRuleSet, "75auto rule set of the test")
	broker := fs.String("broker", "tcp://scmino:1883", "station MQTT broker")
	user := fs.String("user", "hf", "MQTT user (password: env MQTT_PASSWORD or -password-file)")
	pwFile := fs.String("password-file", filepath.Join(home, ".config/stationa/mqtt-password"), "file with the MQTT password (used when MQTT_PASSWORD is unset)")
	prefix := fs.String("prefix", "muehle/hf", "topic prefix of the station")
	horst := fs.String("horst", export.DefaultHorstURL, "horstreporter base URL")
	loc := fs.String("loc", "JO32WE", "own 6-character locator")
	wire := fs.Float64("wire-az", 135, "azimuth of the B antenna's wire in degrees for the polar plot, negative = not drawn")
	open := fs.Bool("open", false, "open the report afterwards (macOS open)")
	out := fs.String("out", "", "session file (default <dir>/incoming/test-<time>.jsonl)")
	rec := addRecFlags(fs, false)
	_ = fs.Parse(args)

	cfg := abtest.Config{
		Prefix: *prefix, Band: *band, CallA: strings.ToUpper(*callA), CallB: strings.ToUpper(*callB), Primary: strings.ToUpper(*primary),
		Block: *block, Duration: *dur, Warmup: *warmup, Control: *control,
		Mode: *mode, NoAutoop: *noAutoop, RuleSet: *ruleSet, PreflightOnly: *preflightOnly,
	}
	var err error
	if cfg.A, err = parseAntenna(*a); err != nil {
		return err
	}
	if cfg.B, err = parseAntenna(*b); err != nil {
		return err
	}
	if cfg.NoAutoop {
		cfg.CallA, cfg.CallB = cfg.Primary, "" // no call changes without 75auto: WSJT-X keeps its configured call
		if cfg.Control != "" {
			return errors.New("-control needs 75auto (not -no-autoop)")
		}
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	var key []byte
	if !cfg.NoAutoop {
		if key, err = autoop.LoadKey(*keyFile); err != nil {
			return fmt.Errorf("auto-op key: %w", err)
		}
	}
	pw, err := password(*pwFile)
	if err != nil {
		return err
	}
	st, err := store.Open(store.ResolveDir(*dir))
	if err != nil {
		return err
	}
	if *out == "" {
		*out = filepath.Join(st.Root, "incoming", "test-"+time.Now().UTC().Format("20060102-150405")+".jsonl")
	}
	// The session file is appended to: never mix two runs in one file (and never
	// remove an earlier run's file after a preflight).
	if _, err := os.Stat(*out); err == nil {
		return fmt.Errorf("session file %s exists: choose another -out", *out)
	}
	if err := os.MkdirAll(filepath.Dir(*out), 0o755); err != nil {
		return err
	}

	// First Ctrl-C: stop the test and clean up, then go on with the analysis.
	// Second Ctrl-C: skip the upload wait and the analysis. The cleanup always runs.
	runCtx, cancelRun := context.WithCancel(context.Background())
	defer cancelRun()
	anaCtx, cancelAna := context.WithCancel(context.Background())
	defer cancelAna()
	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		for n := 1; ; n++ {
			<-sigs
			if n == 1 {
				log.Warn("stopping: the cleanup runs (call back, session ended, antenna restored); Ctrl-C again skips the analysis")
				cancelRun()
			} else {
				log.Warn("skipping the upload wait and the analysis; the cleanup still runs")
				cancelAna()
			}
		}
	}()

	if runtime.GOOS == "darwin" && !cfg.PreflightOnly {
		// Keep the Mac awake for as long as this process lives.
		cmd := exec.Command("caffeinate", "-i", "-w", strconv.Itoa(os.Getpid()))
		if err := cmd.Start(); err != nil {
			log.Warn("caffeinate not started", "err", err)
		} else {
			defer func() { _ = cmd.Process.Kill() }()
		}
	}

	host, _ := os.Hostname()
	pah := &autoop.Paho{}
	opts := pahomqtt.NewClientOptions().AddBroker(*broker).
		SetClientID(fmt.Sprintf("antcompare-test-%s-%d", host, os.Getpid())).
		SetCleanSession(true).SetAutoReconnect(true).SetOnConnectHandler(pah.OnConnect).
		SetConnectionLostHandler(func(_ pahomqtt.Client, err error) { log.Warn("mqtt connection lost", "err", err) })
	if *user != "" {
		opts.SetUsername(*user)
	}
	if pw != "" {
		opts.SetPassword(pw)
	}
	client := pahomqtt.NewClient(opts)
	pah.C = client
	if err := sharedmqtt.Connect(runCtx, client); err != nil {
		return fmt.Errorf("mqtt connect: %w", err)
	}
	defer client.Disconnect(500)

	w, err := session.Create(*out)
	if err != nil {
		return err
	}
	ac := autoop.New(pah, key, *autoPrefix, clock.Real{}, log)
	if !cfg.NoAutoop {
		if err := ac.Subscribe(); err != nil {
			w.Close()
			return err
		}
	}
	hf := horstFetcher{h: export.Horst{HC: &http.Client{Timeout: 45 * time.Second}, Base: strings.TrimRight(*horst, "/")}}
	if *wake && !cfg.NoAutoop {
		cfg.Wake = func(ctx context.Context) error {
			for i := 0; i < 3; i++ {
				c, err := net.DialTimeout("tcp", *wakeAddr, 3*time.Second)
				if err == nil {
					c.Close()
				}
				if err := (clock.Real{}).Sleep(ctx, 10*time.Second); err != nil {
					return err
				}
			}
			return nil
		}
	}
	deps := abtest.Deps{Clock: clock.Real{}, Auto: ac, Bus: pah, Fetch: hf, Writer: w, Log: log, Out: os.Stdout}
	log.Info("test", "call_a", cfg.CallA, "call_b", cfg.CallB, "block_slots", cfg.Block, "duration", cfg.Duration,
		"warmup", cfg.Warmup, "mode", cfg.Mode, "control", cfg.Control, "session", *out)
	outcome, runErr := abtest.Test(runCtx, deps, cfg)
	w.Close()

	if cfg.PreflightOnly {
		_ = os.Remove(*out)
		if runErr != nil {
			return runErr
		}
		fmt.Println("preflight ok; nothing was sent")
		return nil
	}
	if len(outcome.Cleanup) > 0 {
		log.Info("cleanup", "steps", strings.Join(outcome.Cleanup, ", "))
	}
	if errors.Is(runErr, context.Canceled) {
		runErr = nil // the operator stopped it
	}
	if runErr != nil {
		log.Error("the test ended early", "err", runErr)
	}

	evs, err := readSession(*out)
	if err != nil {
		return errors.Join(runErr, err)
	}
	tl := export.NewTimeline(evs)
	if tl.A.Port == "" {
		_ = os.Remove(*out)
		return runErr // nothing was recorded
	}
	if !outcome.Compared() {
		log.Warn("the test stopped before both antennas had a block: upload wait and analysis skipped",
			"session", *out)
		return runErr
	}
	// The RX decodes first: powerseq may put the shack PC to sleep during the wait.
	if !cfg.NoAutoop && anaCtx.Err() == nil {
		fetchSidecar(anaCtx, rec.remote(), tl, *out, log)
	}
	calls := export.QueryCalls(tl, cfg.CallA, cfg.CallB)
	if *uploadWait > 0 && anaCtx.Err() == nil {
		t0, t1 := tl.Start.Add(-time.Minute), tl.End.Add(10*time.Minute)
		if t1.After(time.Now()) {
			t1 = time.Now()
		}
		log.Info("waiting for the PSKReporter uploads", "max", *uploadWait)
		if _, err := abtest.WaitUploads(anaCtx, clock.Real{}, hf, calls, cfg.CallB != "", t0, t1, *uploadWait, log); err != nil {
			log.Warn("upload wait ended", "err", err)
		}
	}
	if anaCtx.Err() != nil {
		fmt.Printf("\nAnalysis skipped. Later: antcompare analyze -session %s -call %s -call-b %s -tag %q\n", *out, cfg.CallA, cfg.CallB, *tag)
		return runErr
	}
	path, err := doAnalyze(st, realPipeline(*horst, rec.remote(), log), analyzeInput{
		Session: *out, Call: cfg.CallA, CallB: cfg.CallB, Loc: *loc, Tag: *tag, WireAz: *wire,
	}, os.Stdout)
	if err != nil {
		return errors.Join(runErr, err)
	}
	if *open {
		openFile(path)
	}
	return runErr
}
