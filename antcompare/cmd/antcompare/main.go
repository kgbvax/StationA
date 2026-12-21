// Command antcompare runs an FT8 antenna A/B test on the station and exports the
// result for the HB9HIT FT8 Antenna Comparator.
//
//	antcompare test   -call DL9ET -call-a DL9ET -call-b DC2W  # two-call test through 75auto, analysis at the end
//	antcompare test   -preflight-only                       # the checks only, nothing is sent
//	antcompare run    -out session.jsonl          # alternate the antennas, record the bus
//	antcompare export -session session.jsonl -call DL9ET -out hb9hit.json
//	antcompare analyze -session session.jsonl -call DL9ET   # store the run, statistics, HTML report
//	antcompare analyze -run 20261130-1905-40m               # redo a stored run
//	antcompare pool -since 2026-11-01 -band 40m             # pool stored runs into one report
//	antcompare runs                                         # list stored runs
//
// run and export need one callsign: every PSKReporter spot is labelled with the
// antenna that was on the air in its FT8 slot. test uses two (DL9ET on antenna A,
// DC2W on antenna B, DL9ET before and after), changed through 75auto together
// with the antenna.
//
// test and analyze take RX (who I hear) from the WSJT-X decodes that 75auto records on
// the shack PC (copied with ssh/scp, or -recording for a local copy); without them RX
// comes from the PSKReporter spots.
//
// analyze, pool and runs keep every run in a store directory (-dir, $ANTCOMPARE_DIR,
// $XDG_DATA_HOME/antcompare or ~/.local/share/antcompare): the session, the fetched
// spots, the HB9HIT file, the statistics, the HTML report and a summary.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	pahomqtt "github.com/eclipse/paho.mqtt.golang"

	"codeberg.org/kgbvax/stationa/shared/logging"
	sharedmqtt "codeberg.org/kgbvax/stationa/shared/mqtt"

	"antcompare/internal/autoop"
	"antcompare/internal/export"
	"antcompare/internal/run"
	"antcompare/internal/session"
)

func main() {
	log := slog.New(logging.NewHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo})).
		With("component", "antcompare")
	slog.SetDefault(log)
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	switch os.Args[1] {
	case "run":
		err = cmdRun(os.Args[2:], log)
	case "export":
		err = cmdExport(os.Args[2:], log)
	case "test":
		err = cmdTest(os.Args[2:], log)
	case "analyze":
		err = cmdAnalyze(os.Args[2:], log)
	case "pool":
		err = cmdPool(os.Args[2:], log)
	case "runs":
		err = cmdRuns(os.Args[2:], log)
	default:
		usage()
	}
	if err != nil {
		log.Error(os.Args[1]+" failed", "err", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: antcompare test|run|export|analyze|pool|runs [flags]  (-h for flags)")
	os.Exit(2)
}

func parseAntenna(s string) (session.Antenna, error) {
	port, label, ok := strings.Cut(s, ":")
	if !ok || port == "" || label == "" {
		return session.Antenna{}, fmt.Errorf("antenna %q: want port:label, e.g. port3:Vertical", s)
	}
	return session.Antenna{Port: port, Label: label}, nil
}

// busOptions are the paho options of the run and test commands, with the Paho
// transport that goes with them. The session is clean, so the broker forgets the
// subscriptions when the link drops: pah.OnConnect renews them after every
// reconnect. Set pah.C to the client made from opts.
func busOptions(broker, clientID, user, pw string, log *slog.Logger) (*pahomqtt.ClientOptions, *autoop.Paho) {
	pah := &autoop.Paho{}
	opts := pahomqtt.NewClientOptions().AddBroker(broker).SetClientID(clientID).
		SetCleanSession(true).SetAutoReconnect(true).SetOnConnectHandler(pah.OnConnect).
		SetConnectionLostHandler(func(_ pahomqtt.Client, err error) { log.Warn("mqtt connection lost", "err", err) })
	if user != "" {
		opts.SetUsername(user)
	}
	if pw != "" {
		opts.SetPassword(pw)
	}
	return opts, pah
}

func password(file string) (string, error) {
	if p := os.Getenv("MQTT_PASSWORD"); p != "" {
		return p, nil
	}
	if file == "" {
		return "", nil
	}
	b, err := os.ReadFile(file)
	if os.IsNotExist(err) {
		return "", nil
	}
	return strings.TrimSpace(string(b)), err
}

func cmdRun(args []string, log *slog.Logger) error {
	home, _ := os.UserHomeDir()
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	broker := fs.String("broker", "tcp://scmino:1883", "station MQTT broker")
	user := fs.String("user", "hf", "MQTT user (password: env MQTT_PASSWORD or -password-file)")
	pwFile := fs.String("password-file", filepath.Join(home, ".config/stationa/mqtt-password"), "file with the MQTT password (used when MQTT_PASSWORD is unset)")
	prefix := fs.String("prefix", "muehle/hf", "topic prefix")
	band := fs.String("band", "40m", "test band (must have an antenna-select band choice)")
	a := fs.String("a", "port3:Vertical", "reference antenna port:label")
	b := fs.String("b", "port6:Fan dipole", "compared antenna port:label")
	block := fs.Int("block", 20, "FT8 slots per antenna before switching, 20 = 5 min (even number keeps both slot parities)")
	dur := fs.Duration("duration", 90*time.Minute, "run length")
	out := fs.String("out", "antcompare-"+time.Now().UTC().Format("20060102-1504")+".jsonl", "session file (new; an existing file is refused)")
	_ = fs.Parse(args)

	cfg := run.Config{Prefix: *prefix, Band: *band, Block: *block, Duration: *dur}
	var err error
	if cfg.A, err = parseAntenna(*a); err != nil {
		return err
	}
	if cfg.B, err = parseAntenna(*b); err != nil {
		return err
	}
	if cfg.Block < 1 {
		return fmt.Errorf("block must be >= 1")
	}
	pw, err := password(*pwFile)
	if err != nil {
		return err
	}
	w, err := session.CreateNew(*out)
	if err != nil {
		return err
	}
	defer w.Close()

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	host, _ := os.Hostname()
	opts, pah := busOptions(*broker, fmt.Sprintf("antcompare-%s-%d", host, os.Getpid()), *user, pw, log)
	client := pahomqtt.NewClient(opts)
	pah.C = client
	if err := sharedmqtt.Connect(ctx, client); err != nil {
		return fmt.Errorf("mqtt connect: %w", err)
	}
	defer client.Disconnect(500)
	log.Info("recording", "session", *out)
	return run.Run(ctx, pah, cfg, w, log)
}

func cmdExport(args []string, log *slog.Logger) error {
	fs := flag.NewFlagSet("export", flag.ExitOnError)
	sess := fs.String("session", "", "session file from antcompare run")
	call := fs.String("call", "", "own callsign as sent to PSKReporter")
	loc := fs.String("loc", "JO32WE", "own 6-character locator")
	mode := fs.String("mode", "FT8", "mode label in the export")
	out := fs.String("out", "", "HB9HIT import file (default: session name with .hb9hit.json)")
	horst := fs.String("horst", export.DefaultHorstURL, "horstreporter base URL")
	_ = fs.Parse(args)
	if *sess == "" || *call == "" {
		return fmt.Errorf("-session and -call are required")
	}
	f, err := os.Open(*sess)
	if err != nil {
		return err
	}
	evs, err := session.Read(f)
	f.Close()
	if err != nil {
		return err
	}
	tl := export.NewTimeline(evs)
	if tl.A.Port == "" {
		return fmt.Errorf("%s has no start event (the run never passed its checks)", *sess)
	}
	if tl.HasCalls() && tl.CallB != "" {
		return fmt.Errorf("%s is a two-call test (%s, %s): use antcompare analyze -session, which also writes the HB9HIT file", *sess, tl.CallA, tl.CallB)
	}
	t0, t1 := tl.Start.Add(-time.Minute), tl.End.Add(10*time.Minute)
	if age := time.Since(tl.End); age < 10*time.Minute {
		log.Warn("run ended only recently; PSKReporter uploads still arrive for about 10 min", "ended_ago", age.Round(time.Second))
	}
	if t1.After(time.Now()) {
		t1 = time.Now()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	spots, err := export.FetchHistory(ctx, &http.Client{}, strings.TrimRight(*horst, "/"), strings.ToUpper(*call), t0, t1)
	if err != nil && spots == nil {
		return err
	}
	if err != nil {
		log.Warn("partial history", "err", err)
	}
	hb, st := export.Build(tl, spots, export.Options{Call: *call, Loc: strings.ToUpper(*loc), Mode: *mode})
	if *out == "" {
		*out = strings.TrimSuffix(*sess, filepath.Ext(*sess)) + ".hb9hit.json"
	}
	b, err := json.MarshalIndent(hb, "", " ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(*out, b, 0o644); err != nil {
		return err
	}
	export.WriteSummary(os.Stdout, tl, hb, st)
	fmt.Printf("\nWrote %d spots to %s (import it at https://hb9hit.com/ft8-compare/en/ with ⬆ Import)\n", len(hb.Spots), *out)
	return nil
}
