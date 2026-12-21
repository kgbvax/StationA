// Package mqtt wires the reconciler to the station bus: it subscribes to the radio,
// station, ant-switch, antenna-mode, and operator topics, feeds each update into the reconciler, and
// emits the resulting intents (ant-switch select, controller band-follow) plus its own
// state. All decision logic lives in package reconcile; this layer is deliberately thin.
package mqtt

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"time"

	paho "github.com/eclipse/paho.mqtt.golang"

	"codeberg.org/kgbvax/stationa/shared/antmode"
	sharedmqtt "codeberg.org/kgbvax/stationa/shared/mqtt"
	schema "codeberg.org/kgbvax/stationa/shared/schema"

	"antennaselect/internal/config"
	"antennaselect/internal/reconcile"
)

// Canonical sibling slot names on the same site/station. The reconciler binds to roles,
// not devices; these are the role addresses defined by the integration model §4, §7.1.
// The band-follow controller slot is NOT listed here — it comes from config
// (band_follow.slot), because which antenna follows the radio is site configuration.
const (
	slotRadio     = "radio"
	slotAntSwitch = "ant-switch"
)

// idleCheckInterval is how often the idle loop re-checks the walk-away timeout. Coarse
// enough to be negligible, fine enough that the antenna grounds within a few seconds of
// the configured [idle].timeout_minutes.
const idleCheckInterval = 5 * time.Second

// selectResendInterval rate-limits the re-command of a switch that reports a
// position other than the target. A new target, or a new position reported by
// the switch, is still commanded at once. Without the limit an offline switch
// whose retained /state is stale got a retained select (and a log line) on every
// idle tick (5 s).
const selectResendInterval = 30 * time.Second

// reextendStallGrace is how long the band-follow controller may report itself
// online, retracted and unlocked after an unlock before the frequency is
// re-sent once (checkReextendStall). ultrabridge clears the retracted latch
// as soon as it accepts a frequency, so a normal unlock confirms within a
// second; the grace only has to outlast that.
const reextendStallGrace = 15 * time.Second

// Tuner in-line check: the reconciler sends set_inline once per intent, and the TGXL
// can miss it (a bypass during TX, or the tuner following the radio to a new band
// right after the bypass; seen 2026-12-07, the ATU stayed in line on the vertical).
// So after an intent the reconciler compares it with <tuner>/state.inline and re-sends
// it while the two differ: at most tunerRetryMax times, tunerRetryGap apart, and only
// within tunerVerifyWindow after the intent. After the window the observed state
// stands, so an operator INLINE/BYPASS press in hf_console is not reverted later.
const (
	tunerRetryGap     = 3 * time.Second
	tunerRetryMax     = 3
	tunerVerifyWindow = 2 * time.Minute
)

type Client struct {
	client  paho.Client
	cfg     config.Config
	rec     *reconcile.Reconciler
	site    string
	station string
	slot    string

	mu             sync.Mutex
	in             reconcile.Inputs
	lastDecision   reconcile.Decision
	haveDecision   bool
	lastSelect     string
	lastFollowFreq int64
	// lastSelectAt is when lastSelect was last commanded, lastSelectSeen the
	// position the switch reported at that time, selectWarned the one Warn per
	// streak of a switch that does not follow (see selectResendInterval).
	lastSelectAt    time.Time
	lastSelectSeen  string
	selectWarned    bool
	lastPaBand      string
	lastTunerInline *bool

	// Tuner in-line check (tunerRetry*, see checkTunerInline). tunerSeen is true once
	// a <tuner>/state arrived; tunerInline / tunerOnline / tunerBusy are its last
	// inline, device_online and ptt||settling. inlineIntentAt is when the current
	// intent was first sent, inlineSentAt the last send (first or retry),
	// inlineRetries the re-sends for this intent, inlineGaveUp the one Warn after
	// the last retry. now is the clock (nil = time.Now; tests set it).
	tunerSeen      bool
	tunerInline    bool
	tunerOnline    bool
	tunerBusy      bool
	inlineIntentAt time.Time
	inlineSentAt   time.Time
	inlineRetries  int
	inlineGaveUp   bool
	now            func() time.Time

	// antLock is the last known hf/ant-mode lock label ("" = unlocked), kept
	// for the lock-change log line. A malformed ant-mode/state never reaches
	// it (the handler drops it, so the last known lock stays in force).
	antLock string
	// reextendPending is set on unlock and cleared once the band-follow
	// controller (<band_follow.slot>/state) reports the elements out
	// (device_online && !retracted). While it is set, a device_online
	// false→true edge with the elements still retracted resets the follow
	// dedup: ultrabridge drops a frequency it cannot deliver (RCU-06 off, e.g.
	// antenna power still off after a powerseq standby wake) and does not
	// re-apply it when the controller returns, so the one re-extend after a
	// lock would otherwise be lost until the VFO moves. followSeen /
	// followDevOnline are the last reported device_online, for the edge.
	reextendPending bool
	followSeen      bool
	followDevOnline bool
	// followRetracted / followLock are the controller's last reported
	// retracted latch and antenna-mode lock label ("" = unlocked, or a
	// controller that publishes none). reextendStallSince is when the
	// controller was first seen online, retracted and unlocked with an unlock
	// re-extend pending and a frequency sent (zero = not stalled);
	// reextendStallRetried caps the stall re-send at one per unlock. See
	// checkReextendStall.
	followRetracted      bool
	followLock           string
	reextendStallSince   time.Time
	reextendStallRetried bool

	// lastActivity is the wall-clock time of the last radio activity (a VFO/frequency
	// change or a transmit). It drives the idle timeout (config [idle].timeout_minutes): when
	// time.Since(lastActivity) exceeds the timeout the reconciler grounds the antenna.
	// Only touched on the jobs worker (under c.mu), so no cross-goroutine race.
	lastActivity time.Time
	// activitySeen is true once real activity was observed in this process (a VFO
	// change / TX after the first radio/state, or an operator hold). Until then /state
	// carries no last_activity: lastActivity is only the process start time, and
	// publishing it would read as fresh activity to powerseq (a restart would wake a
	// station in standby). seenRadio marks the first radio/state as the baseline.
	activitySeen bool
	seenRadio    bool
	// liveFreqHz is the freq_hz of the last radio/state from a live radio link
	// (device_online=true, freq_hz>0); 0 = none yet. A VFO change is measured
	// against it, never against a link-down sample, so a radio power-off or a
	// link drop and its reconnect (freq_hz → 0 → back) is not activity. A
	// freq_hz 0 sample clears it: flexbridge publishes 0 while its slice/pan
	// tracking resets (a SmartSDR client connecting, link up), and the slice it
	// then reports may sit elsewhere — a new baseline, not a VFO turn (that
	// woke a powerseq standby 2026-10-19 16:38 with nobody at the shack PC).
	liveFreqHz int64
	// pubActivity / pubHasLast are what the last published /state carried, so /state
	// is re-published when the activity flips (not only when the decision changes —
	// in manual mode the decision never changes) and when last_activity first appears.
	pubActivity string
	pubHasLast  bool
	// pubChoice is "<band>=<port>" of the band_choice in the last /state ("" = none).
	pubChoice string

	// holds are the [idle].hold_slots consumers' station holds (see hold.go);
	// held is whether one was live at the last evaluation (transition logs).
	holds map[string]*stationHold
	held  bool

	// RadioOnline (in.RadioOnline) is the AND of the two radio-liveness signals below;
	// both are recomputed in onRadioStatus/onRadioState under c.mu.
	//   radioBridgeOnline — from radio/status (broker LWT): the flexbridge process is up
	//     and publishing, so radio/state is being maintained rather than a frozen retained
	//     snapshot. This is the §10 "never trust retained state for safety" freshness gate.
	//   radioDeviceOnline — from radio/state.device_online: the FLEX radio link itself is
	//     up (handshake done). /status stays online while the radio link is down, so /status
	//     alone cannot tell the two apart — device_online can. flexbridge always publishes
	//     device_online (its statePayload comment says: "so consumers can distinguish a live
	//     radio from a frozen snapshot … /status is the MQTT/LWT bridge liveness, not the
	//     radio link").
	// Trusting radio-derived fields requires BOTH: bridge up (fresh state) AND radio link up.
	radioBridgeOnline bool
	radioDeviceOnline bool

	// cmdPending gates every emit (state, select, follow, PA, tuner) after a
	// (re)subscribe until this slot's own retained /cmd is known: its first
	// message, or cmdSettleWindow with none (no retained hold). Without it the
	// retained radio/state replay resolved an auto decision and moved the
	// antenna before the retained {"request":"manual"} arrived, so a restart
	// in manual switched ports (seen live 2026-12-04). Inputs still update
	// while gated; the first emit runs once the gate opens. cmdGen discards a
	// settle timer from an earlier connect. The zero value is "not gated".
	cmdPending bool
	cmdGen     int

	// jobs serializes reconcile+publish work on a single goroutine that is NOT one of
	// paho's dispatch goroutines. paho delivers message handlers INLINE on its
	// matchAndDispatch goroutine when OrderMatters is true (the default — see the paho
	// Subscribe docs: "callback must not block or call functions within this package that
	// may block (e.g. Publish) other than in a new go routine"). update() publishes
	// synchronously (publishJSON -> token.Wait()); running that inline stalls dispatch
	// after the first message: the handler blocks waiting for the outgoing PUBACK while
	// the read loop blocks pushing the next retained PUBLISH into the now-full message
	// channel the stalled dispatcher is no longer draining. This subscribes to five
	// topics, so a retained burst on connect deadlocked it after the first message — the
	// same live bug hadiscovery had. Routing the work here lets each handler return
	// immediately, unblocking paho, while keeping the reconciler single-threaded (its
	// decision/idempotency logic depends on sequential, ordered updates). The queue +
	// worker live in shared/mqtt (Enqueue/RunJobs) so the same fix is shared with every
	// other stationa consumer.
	//
	// ctx governs this client's lifecycle: a child of the ctx passed to New, so a SIGTERM
	// cancels it and Close cancels it directly to stop the worker before disconnecting.
	ctx    context.Context
	cancel context.CancelFunc
	jobs   chan func()
}

// New connects to the broker, registers the last-will, and subscribes to all inputs. ctx
// governs the connect (a SIGTERM while the broker is unreachable interrupts it — paho's
// Connect().Wait() alone ignores ctx) and the worker lifecycle.
func New(ctx context.Context, cfg config.Config, rec *reconcile.Reconciler) (*Client, error) {
	c := &Client{
		cfg:     cfg,
		rec:     rec,
		site:    cfg.MQTT.Site,
		station: cfg.MQTT.Station,
		slot:    cfg.MQTT.Slot,
		jobs:    make(chan func(), 256),
	}
	c.ctx, c.cancel = context.WithCancel(ctx)
	c.lastActivity = time.Now()
	c.in.BandChoice = loadChoices(cfg.StateDir)
	if len(c.in.BandChoice) > 0 {
		slog.Info("[choice] stored band choices loaded", "choices", c.in.BandChoice)
	}
	go sharedmqtt.RunJobs(c.ctx, c.jobs)
	go c.idleLoop()

	opts := paho.NewClientOptions().
		AddBroker(cfg.MQTT.Broker).
		// Client ID derives from the slot address (model §8) so a duplicate
		// connection is diagnosable on the broker.
		SetClientID(orDefault(cfg.MQTT.ClientID, c.site+"-"+c.station+"-"+c.slot)).
		SetAutoReconnect(true).
		// Clean session (not persistent). On every (re)connect the broker drops any prior
		// session and creates fresh subscriptions, which is what re-delivers the retained
		// radio/state, radio/status, and ant-switch/state the reconciler seeds its inputs
		// from. A persistent session (CleanSession=false) resumes on reconnect and does
		// NOT replay retained for existing subscriptions — the reconciler wakes with empty
		// inputs, never resolves, and never follows the radio. That breaks the very
		// self-heal-from-retained behavior the PA/tuner follow bindings below depend on
		// (they re-emit on the retained radio/state replay at reconnect). The reconciler is
		// stateless and re-derives from retained state, so dropping messages published
		// during a brief offline window is acceptable. (Model §8 rule 2 solves the same
		// offline-backlog hazard differently for persistent sessions: /cmd consumers
		// subscribe their command topic at QoS 0 so the broker cannot queue a replay
		// backlog; this reconciler instead takes a fresh session and re-derives its
		// inputs from retained state — either is compliant, but never a QoS-1 /cmd
		// subscription under a persistent session.)
		SetCleanSession(true).
		SetWill(c.selfTopic("status"), "offline", 1, true)
	if cfg.MQTT.User != "" {
		opts.SetUsername(cfg.MQTT.User)
	}
	if cfg.MQTT.Password != "" {
		opts.SetPassword(cfg.MQTT.Password)
	}
	opts.SetConnectionLostHandler(func(_ paho.Client, err error) {
		slog.Warn("[mqtt] connection lost", "err", err)
	})
	opts.SetOnConnectHandler(func(_ paho.Client) {
		slog.Info("[mqtt] connected", "broker", cfg.MQTT.Broker, "slot", c.selfBase())
		c.publishString(c.selfTopic("status"), "online", 1, true)
		c.publishMeta()
		c.subscribeAll()
	})

	c.client = paho.NewClient(opts)
	if err := sharedmqtt.Connect(c.ctx, c.client); err != nil {
		c.cancel()
		return nil, err
	}
	return c, nil
}

func (c *Client) Close() {
	if c == nil {
		return
	}
	// Stop the worker first so no reconcile/publish work races with shutdown.
	c.cancel()
	sharedmqtt.DisconnectOffline(c.client, c.selfTopic("status"), 250)
}

// idleLoop periodically re-checks the idle timeout so the antenna grounds even when the
// radio is silent (no radio/state updates to trigger onRadioState). The actual check runs
// on the jobs worker (via Enqueue) so lastActivity is only read under c.mu.
func (c *Client) idleLoop() {
	ticker := time.NewTicker(idleCheckInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			sharedmqtt.Enqueue(c.jobs, c.checkIdle)
		case <-c.ctx.Done():
			return
		}
	}
}

// checkIdle marks the station inactive when the idle timeout has elapsed since the last
// activity. It re-checks time.Since(lastActivity) under lock so a late activity that
// arrived after the tick but before this job ran does not get clobbered.
func (c *Client) checkIdle() {
	c.update(func(in *reconcile.Inputs) {
		c.applyHolds(in, time.Now())
		if time.Since(c.lastActivity) >= time.Duration(c.cfg.Idle.TimeoutMinutes)*time.Minute {
			in.StationActivity = "inactive"
		}
		c.checkReextendStall(in, true)
	})
}

// --- subscriptions ----------------------------------------------------------

// cmdSettleWindow is how long the first decision waits for this slot's
// retained /cmd after the subscriptions. The retained message normally comes
// right after its SUBACK; the window covers the case with no retained /cmd.
const cmdSettleWindow = 2 * time.Second

func (c *Client) subscribeAll() {
	c.mu.Lock()
	c.cmdPending = true
	c.cmdGen++
	gen := c.cmdGen
	c.mu.Unlock()

	// The antenna-mode lock first: its retained state is then delivered — and,
	// over the single FIFO worker, applied — before the retained radio/state
	// can resolve a select or a band-follow the lock would forbid. (subscribe
	// waits for each SUBACK, and mosquitto sends a subscription's retained
	// messages right after its SUBACK, so the retained ant-mode/state is queued
	// ahead of the later subscriptions' replays.) No startup hold beyond that
	// ordering: should a broker ever reorder, the worst case is one select and
	// one band-follow before the lock lands, and ultrabridge refuses the
	// frequency itself while locked.
	if c.cfg.MQTT.AntModeSlot != "" {
		c.subscribe(c.siblingTopic(c.cfg.MQTT.AntModeSlot, "state"), c.onAntModeState)
	}
	c.subscribe(c.siblingTopic(slotRadio, "state"), c.onRadioState)
	c.subscribe(c.siblingTopic(slotRadio, "status"), c.onRadioStatus)
	c.subscribe(c.siblingTopic(slotAntSwitch, "state"), c.onAntSwitchState)
	if c.cfg.MQTT.AntModeSlot != "" && c.cfg.BandFollow.Slot != "" && c.cfg.BandFollow.Resource != "" {
		c.subscribe(c.siblingTopic(c.cfg.BandFollow.Slot, "state"), c.onFollowState)
	}
	if c.cfg.TunerFollow.Enabled && c.cfg.TunerFollow.Slot != "" {
		c.subscribe(c.siblingTopic(c.cfg.TunerFollow.Slot, "state"), c.onTunerState)
	}
	c.subscribeHolds()
	c.subscribe(c.selfTopic("cmd"), c.onOperatorCmd)
	time.AfterFunc(cmdSettleWindow, func() {
		sharedmqtt.Enqueue(c.jobs, func() { c.settleCmd(gen) })
	})
}

// settleCmd opens the startup gate when no /cmd arrived within
// cmdSettleWindow, and runs the decision the gate held back.
func (c *Client) settleCmd(gen int) {
	c.mu.Lock()
	open := gen == c.cmdGen && c.cmdPending
	if open {
		c.cmdPending = false
	}
	c.mu.Unlock()
	if open {
		slog.Info("[reconcile] no retained operator /cmd; deciding", "window", cmdSettleWindow)
		c.update(func(*reconcile.Inputs) {})
	}
}

// cmdKnown opens the startup gate: the slot's /cmd state is known. It runs on
// the worker before the job that applies that /cmd, and must not call update.
func (c *Client) cmdKnown() {
	c.mu.Lock()
	c.cmdPending = false
	c.mu.Unlock()
}

func (c *Client) onRadioState(_ paho.Client, msg paho.Message) {
	var s struct {
		Band         string `json:"band"`
		FreqHz       int64  `json:"freq_hz"`
		TX           string `json:"tx"`
		DeviceOnline bool   `json:"device_online"`
	}
	if err := json.Unmarshal(msg.Payload(), &s); err != nil {
		slog.Error("[mqtt] bad radio/state; dropping message", "err", err)
		return
	}
	sharedmqtt.Enqueue(c.jobs, func() {
		c.update(func(in *reconcile.Inputs) {
			c.radioDeviceOnline = s.DeviceOnline
			// Activity = a VFO/frequency change or a transmit. Either marks the station
			// active and resets the idle clock (walk-away safety, §10). The first
			// radio/state after start (the retained replay) is the baseline, not
			// activity: the idle clock already starts at process start. Only a live
			// radio link counts: a link drop publishes freq_hz 0 and the reconnect the
			// real frequency again — counted, that read as activity and woke a
			// station in standby (powerseq) after any radio/client disconnect.
			live := s.DeviceOnline && s.FreqHz > 0
			vfo := live && c.liveFreqHz != 0 && s.FreqHz != c.liveFreqHz
			tx := c.seenRadio && s.DeviceOnline && s.TX == reconcile.TXTransmit
			if vfo || tx {
				c.markActive(in)
			}
			if live || s.FreqHz == 0 {
				c.liveFreqHz = s.FreqHz
			}
			c.seenRadio = true
			in.RadioBand = s.Band
			in.RadioFreqHz = s.FreqHz
			in.RadioTX = s.TX
			in.RadioOnline = c.radioBridgeOnline && c.radioDeviceOnline
		})
	})
}

func (c *Client) onRadioStatus(_ paho.Client, msg paho.Message) {
	online := strings.EqualFold(strings.TrimSpace(string(msg.Payload())), "online")
	sharedmqtt.Enqueue(c.jobs, func() {
		c.update(func(in *reconcile.Inputs) {
			c.radioBridgeOnline = online
			in.RadioOnline = c.radioBridgeOnline && c.radioDeviceOnline
		})
	})
}

// onTunerState reads the tuner's /state for the in-line check (checkTunerInline):
// inline, device_online, and ptt/settling (busy: no re-send while the tuner keys
// or tunes). An empty or malformed payload carries no information.
func (c *Client) onTunerState(_ paho.Client, msg paho.Message) {
	var s struct {
		Inline       bool `json:"inline"`
		DeviceOnline bool `json:"device_online"`
		PTT          bool `json:"ptt"`
		Settling     bool `json:"settling"`
	}
	if len(msg.Payload()) == 0 {
		return
	}
	if err := json.Unmarshal(msg.Payload(), &s); err != nil {
		slog.Error("[mqtt] bad tuner state; dropping message", "slot", c.cfg.TunerFollow.Slot, "err", err)
		return
	}
	sharedmqtt.Enqueue(c.jobs, func() {
		c.update(func(*reconcile.Inputs) {
			c.tunerSeen = true
			c.tunerInline = s.Inline
			c.tunerOnline = s.DeviceOnline
			c.tunerBusy = s.PTT || s.Settling
		})
	})
}

func (c *Client) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

// checkTunerInline decides whether the current in-line intent goes out again
// (caller holds c.mu). want is the reconciler's intent, already sent once (it
// matches lastTunerInline). It returns true for a re-send when the tuner reports
// the other state, is online and not keying or tuning, the radio is in RX, the
// last send is tunerRetryGap old, the intent is younger than tunerVerifyWindow,
// and fewer than tunerRetryMax re-sends went out. retry is the attempt number.
func (c *Client) checkTunerInline(want bool) (resend bool, retry int, giveUp bool) {
	if !c.tunerSeen || c.tunerInline == want || c.inlineIntentAt.IsZero() {
		return false, 0, false
	}
	if !c.tunerOnline || c.tunerBusy || c.in.RadioTX == reconcile.TXTransmit {
		return false, 0, false
	}
	now := c.clock()
	if now.Sub(c.inlineIntentAt) > tunerVerifyWindow || now.Sub(c.inlineSentAt) < tunerRetryGap {
		return false, 0, false
	}
	if c.inlineRetries >= tunerRetryMax {
		if !c.inlineGaveUp {
			c.inlineGaveUp = true
			return false, c.inlineRetries, true
		}
		return false, 0, false
	}
	c.inlineRetries++
	c.inlineSentAt = now
	return true, c.inlineRetries, false
}

func (c *Client) onAntSwitchState(_ paho.Client, msg paho.Message) {
	var s struct {
		Selected string `json:"selected"`
		Settled  bool   `json:"settled"`
	}
	if err := json.Unmarshal(msg.Payload(), &s); err != nil {
		slog.Error("[mqtt] bad ant-switch/state; dropping message", "err", err)
		return
	}
	sharedmqtt.Enqueue(c.jobs, func() {
		c.update(func(in *reconcile.Inputs) {
			in.SwitchSelected = s.Selected
			in.SwitchSettled = s.Settled
		})
	})
}

func (c *Client) onOperatorCmd(_ paho.Client, msg paho.Message) {
	// Every outcome, a dropped message included, makes the /cmd state known and
	// opens the startup gate (cmdPending) in the same job, before the update.
	job := c.operatorCmdJob(msg)
	sharedmqtt.Enqueue(c.jobs, func() {
		c.cmdKnown()
		job()
	})
}

// noop re-runs the reconcile with unchanged inputs.
func (c *Client) noop() { c.update(func(*reconcile.Inputs) {}) }

// operatorCmdJob parses one /cmd message on the paho goroutine and returns the
// worker job that applies it.
func (c *Client) operatorCmdJob(msg paho.Message) func() {
	payload := strings.TrimSpace(string(msg.Payload()))
	if payload == "" {
		// Cleared retained hold — treat as release.
		return func() { c.update(func(in *reconcile.Inputs) { in.OperatorRequest = "" }) }
	}
	var cmd struct {
		Request string `json:"request"`
		Choose  *struct {
			Band string `json:"band"`
			Port string `json:"port"`
		} `json:"choose"`
	}
	if err := json.Unmarshal(msg.Payload(), &cmd); err != nil {
		slog.Error("[mqtt] bad operator cmd; dropping message", "err", err)
		return c.noop
	}
	if cmd.Choose != nil {
		// A band choice, never a hold or a release: it must not reach the request
		// path below, where a missing request reads as a release.
		band, port := strings.TrimSpace(cmd.Choose.Band), strings.TrimSpace(cmd.Choose.Port)
		if !contains(c.rec.Options(band), port) {
			slog.Warn("[mqtt] band choice is not an option for that band; dropping cmd", "band", band, "port", port, "options", c.rec.Options(band))
			return c.noop
		}
		return func() { c.chooseBand(band, port) }
	}
	req := strings.TrimSpace(cmd.Request)
	if !validRequest(req) {
		// Reject at the door: a malformed request must never become a hold on a
		// port no switch has. (A UI once sent "manual" as a mode toggle; the hold
		// it created silently overrode auto selection forever.)
		slog.Warn("[mqtt] unknown operator request; dropping cmd", "request", req)
		return c.noop
	}
	if req == "" || req == reconcile.RequestAuto {
		// Release ("auto") is not evidence of presence: it withdraws the hold
		// and leaves the idle clock alone.
		return func() { c.update(func(in *reconcile.Inputs) { in.OperatorRequest = req }) }
	}
	return func() { c.update(func(in *reconcile.Inputs) { c.applyOperatorHold(in, req) }) }
}

// onAntModeState reads the hf/ant-mode lock through shared/antmode (reading
// rules: empty/cleared = normal; a valid locked snapshot is enforced even while
// ant-mode/status is offline — /status is deliberately not consulted; malformed
// = keep the last known lock; ts is not checked). Parsing happens here on the
// paho goroutine (pure, no blocking); the reconcile + publish runs on the worker.
func (c *Client) onAntModeState(_ paho.Client, msg paho.Message) {
	st, err := antmode.Parse(msg.Payload())
	if err != nil {
		slog.Error("[mqtt] bad ant-mode/state; keeping last known lock", "err", err)
		return
	}
	sharedmqtt.Enqueue(c.jobs, func() { c.update(func(in *reconcile.Inputs) { c.applyAntMode(in, st) }) })
}

// applyAntMode records the antenna-mode lock (caller holds c.mu via update).
// It is deliberately not activity: entering or leaving storm/maintenance never
// calls markActive, so powerseq's idle standby and last_activity are untouched.
//
// On unlock it resets the follow dedup. While locked no band-follow is emitted,
// so lastFollowFreq still holds the pre-lock frequency; without the reset the
// unchanged radio frequency would be deduplicated and never re-sent, and
// ultrabridge (which skips its deadband while retracted) would never re-extend
// the elements. lastSelect and lastTunerInline are reset for the same reason
// (the switch was grounded and the tuner intent stood down meanwhile).
// lastPaBand is kept: PA band-follow continues under the lock, so its dedup is
// current.
func (c *Client) applyAntMode(in *reconcile.Inputs, st antmode.State) {
	wasLocked := in.Locked
	in.Locked = st.Locked()
	in.LockGround = st.L().Ground
	if label := st.Label(); label != c.antLock {
		slog.Info("[reconcile] antenna-mode lock changed", "lock", label, "was", c.antLock, "ground", in.LockGround)
		c.antLock = label
	}
	if wasLocked && !in.Locked {
		c.lastFollowFreq = 0
		c.lastSelect = ""
		c.lastTunerInline = nil
		c.reextendPending = true
		c.reextendStallRetried = false
	}
	c.checkReextendStall(in, false)
}

// onFollowState reads the band-follow controller's /state (ant-ctrl at Mühle)
// for the unlock re-extend only: device_online, the retracted latch and the
// controller's own antenna-mode lock label. Parsing happens here on the paho
// goroutine; the bookkeeping runs on the worker.
func (c *Client) onFollowState(_ paho.Client, msg paho.Message) {
	var s struct {
		DeviceOnline bool   `json:"device_online"`
		Retracted    bool   `json:"retracted"`
		Lock         string `json:"lock"`
	}
	if len(msg.Payload()) == 0 {
		return // cleared retained topic: no information
	}
	if err := json.Unmarshal(msg.Payload(), &s); err != nil {
		slog.Error("[mqtt] bad band-follow controller state; dropping message", "slot", c.cfg.BandFollow.Slot, "err", err)
		return
	}
	sharedmqtt.Enqueue(c.jobs, func() {
		c.update(func(in *reconcile.Inputs) { c.applyFollowState(in, s.DeviceOnline, s.Retracted, s.Lock) })
	})
}

// applyFollowState re-arms the unlock re-extend (caller holds c.mu via
// update). Only while one is pending (reextendPending, set on unlock): the
// elements reported out confirm it; a controller that comes back online with
// the elements still retracted means the re-send was lost, so the follow
// dedup is reset and this same update() re-sends the frequency if the
// followed antenna is the target. Outside a pending re-extend (an operator
// retract, a plain RCU-06 outage) a reconnect re-sends nothing. The stall
// check (checkReextendStall) covers the re-send lost with no device_online
// edge.
func (c *Client) applyFollowState(in *reconcile.Inputs, online, retracted bool, lock string) {
	cameBack := c.followSeen && !c.followDevOnline && online
	c.followSeen, c.followDevOnline = true, online
	c.followRetracted, c.followLock = retracted, lock
	defer c.checkReextendStall(in, false)
	if !c.reextendPending || in.Locked {
		return
	}
	if online && !retracted {
		c.reextendPending = false
		return
	}
	if cameBack && retracted && c.lastFollowFreq != 0 {
		slog.Info("[reconcile] band-follow controller back online with the elements retracted; re-sending the frequency",
			"slot", c.cfg.BandFollow.Slot, "freq_hz", c.lastFollowFreq)
		c.lastFollowFreq = 0
	}
}

// checkReextendStall re-sends an unlock re-extend that was lost while the
// controller stayed online (caller holds c.mu via update). The case: the
// unlock frequency reached ultrabridge while it still held the lock — over the
// broker mirror a reconnect replays retained topics in tree order, not publish
// order, and a restarted mirror broker replays its persisted (stale, locked)
// ant-mode/state — so it was refused and cleared. ultrabridge then unlocks and
// reports device_online, retracted, lock "": no device_online edge, and
// nothing re-sends until the VFO moves.
//
// Stalled = re-extend pending, station unlocked, a frequency sent, and the
// controller online, retracted and reporting no lock (a re-send while it still
// reports its lock would only be refused again). The onset is recorded on
// every evaluation; fire (the periodic tick only) re-sends once the stall has
// stood for reextendStallGrace — a normal unlock confirms (retracted false)
// well inside it. One stall re-send per unlock, so a controller that keeps
// failing the frequency for another reason is not retried in a loop.
func (c *Client) checkReextendStall(in *reconcile.Inputs, fire bool) {
	stalled := c.reextendPending && !in.Locked && c.lastFollowFreq != 0 &&
		c.followSeen && c.followDevOnline && c.followRetracted && c.followLock == ""
	if !stalled {
		c.reextendStallSince = time.Time{}
		return
	}
	if c.reextendStallSince.IsZero() {
		c.reextendStallSince = time.Now()
	}
	if !fire || c.reextendStallRetried || time.Since(c.reextendStallSince) < reextendStallGrace {
		return
	}
	slog.Warn("[reconcile] unlock re-extend not confirmed: band-follow controller online, unlocked and still retracted; re-sending the frequency once",
		"slot", c.cfg.BandFollow.Slot, "freq_hz", c.lastFollowFreq, "stalled_for", time.Since(c.reextendStallSince).Round(time.Second))
	c.reextendStallRetried = true
	c.reextendStallSince = time.Time{}
	c.lastFollowFreq = 0
}

// validRequest reports whether req is a well-formed operator request: a release
// ("" | "auto"), the manual stand-down, the grounded port, or one of the six
// physical switch ports (whether or not the wiring map currently names an
// antenna for it).
func validRequest(req string) bool {
	switch req {
	case "", reconcile.RequestAuto, reconcile.RequestManual, reconcile.PortOff:
		return true
	}
	if len(req) == len("portN") && strings.HasPrefix(req, "port") && req[4] >= '1' && req[4] <= '6' {
		return true
	}
	return false
}

// applyOperatorHold records a hold and marks the station active. A hold is
// evidence that someone is at the console and explicitly wants an antenna: the
// only other activity source is a radio/state change, so without this the
// Tier-1 idle override (reconcile.go) silently defeats every operator command
// exactly when the radio link is down or silent — the rig is off, booting, or
// parked on a quiet frequency — leaving no manual re-arm at all. Walk-away
// safety is preserved: checkIdle grounds the antenna again after
// [idle].timeout_minutes with no further hold or radio activity.
func (c *Client) applyOperatorHold(in *reconcile.Inputs, req string) {
	in.OperatorRequest = req
	c.markActive(in)
}

// chooseBand records the operator's antenna choice for band (already validated
// against the options), persists it, and re-resolves. A choice is presence, like
// a hold. Runs on the jobs worker.
func (c *Client) chooseBand(band, port string) {
	var snapshot map[string]string
	c.update(func(in *reconcile.Inputs) {
		next := make(map[string]string, len(in.BandChoice)+1)
		for k, v := range in.BandChoice {
			next[k] = v
		}
		next[band] = port
		in.BandChoice = next
		snapshot = next
		c.markActive(in)
	})
	slog.Info("[choice] band choice set", "band", band, "port", port)
	if err := saveChoices(c.cfg.StateDir, snapshot); err != nil {
		slog.Error("[choice] cannot store the band choice; it is lost on restart", "dir", c.cfg.StateDir, "err", err)
	}
}

// bandChoiceFor is /state.band_choice for the current input, nil when the band
// has no alternates or the radio band is not trusted.
func (c *Client) bandChoiceFor(in reconcile.Inputs) *bandChoiceState {
	if !in.RadioOnline {
		return nil
	}
	opts := c.rec.Options(in.RadioBand)
	if opts == nil {
		return nil
	}
	sel, _ := c.rec.ChosenPort(in.RadioBand, in.BandChoice)
	return &bandChoiceState{Band: in.RadioBand, Options: opts, Selected: sel}
}

// contains reports whether s lists v.
func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// markActive records real station activity now (caller holds c.mu via update).
func (c *Client) markActive(in *reconcile.Inputs) {
	c.lastActivity = time.Now()
	c.activitySeen = true
	in.StationActivity = "active"
}

// activityLabel maps the reconciler input to the published value: unknown ("")
// is treated as active, exactly as the reconciler treats it.
func activityLabel(a string) string {
	if a == "inactive" {
		return "inactive"
	}
	return "active"
}

// --- the reconcile step -----------------------------------------------------

// update applies a mutation to the input snapshot under lock, re-runs the reconciler, and
// dispatches any resulting actions. Publishing happens after the lock is released.
func (c *Client) update(mutate func(*reconcile.Inputs)) {
	c.mu.Lock()
	mutate(&c.in)
	if c.cmdPending {
		// Startup gate: the operator's retained /cmd (a manual stand-down or a
		// hold) is not known yet. Keep the inputs, emit nothing.
		c.mu.Unlock()
		return
	}
	act := c.rec.Next(c.in)

	var (
		pubState  *statePayload
		pubSelect string
		// selectStuck is set on the first rate-limited resend of a streak.
		selectStuck bool
		pubFreq     int64
		pubBand     string
		pubInline   *bool
	)

	activity := activityLabel(c.in.StationActivity)
	choice := c.bandChoiceFor(c.in)
	choiceKey := ""
	if choice != nil {
		choiceKey = choice.Band + "=" + choice.Selected
	}
	if !c.haveDecision || act.Decision != c.lastDecision ||
		activity != c.pubActivity || (c.activitySeen && !c.pubHasLast) || choiceKey != c.pubChoice {
		c.lastDecision = act.Decision
		c.haveDecision = true
		c.pubActivity = activity
		c.pubHasLast = c.activitySeen
		c.pubChoice = choiceKey
		pubState = &statePayload{
			TS:         time.Now().UTC().Format(time.RFC3339),
			Mode:       act.Decision.Mode,
			Target:     act.Decision.Target,
			Source:     act.Decision.Source,
			Activity:   activity,
			BandChoice: choice,
		}
		if c.activitySeen {
			pubState.LastActivity = c.lastActivity.UTC().Format(time.RFC3339Nano)
		}
	}
	if act.SelectPort != "" {
		// If the switch reports a known position and it already matches the target,
		// nothing to do. If it reports a different position, re-command it (the switch
		// firmware is idempotent, so a duplicate command for the current port only
		// republishes /state). While the switch position is still unknown (empty), use
		// lastSelect to command once and then wait for the first ant-switch/state.
		// A switch that keeps reporting the same other position for the same target
		// (offline with a stale retained /state, or not following) is re-commanded
		// at most every selectResendInterval, with one Warn per streak.
		switchSelected := c.in.SwitchSelected
		if switchSelected == "" {
			if act.SelectPort != c.lastSelect {
				c.lastSelect = act.SelectPort
				pubSelect = act.SelectPort
			}
		} else if act.SelectPort != switchSelected {
			now := c.clock()
			resend := act.SelectPort == c.lastSelect && switchSelected == c.lastSelectSeen
			if !resend || now.Sub(c.lastSelectAt) >= selectResendInterval {
				if !resend {
					// A new target or a new reported position starts a new streak.
					c.selectWarned = false
				}
				if resend && !c.selectWarned {
					c.selectWarned = true
					selectStuck = true
				}
				c.lastSelect = act.SelectPort
				c.lastSelectAt = now
				c.lastSelectSeen = switchSelected
				pubSelect = act.SelectPort
			}
		}
	}
	if sw := c.in.SwitchSelected; sw != "" && sw == c.lastSelect {
		// The switch followed: a later deviation (a manual move) is new and gets
		// commanded at once. (The reconciler emits no SelectPort once the switch
		// is on the target, so this is checked outside the block above.)
		c.selectWarned = false
		c.lastSelectSeen = sw
	}
	if act.FollowFreqHz != 0 && act.FollowFreqHz != c.lastFollowFreq {
		c.lastFollowFreq = act.FollowFreqHz
		pubFreq = act.FollowFreqHz
	}
	// PA band-follow: dedup against the last band we pushed so a retained radio/state
	// replay on reconnect doesn't re-emit an unchanged band. (acombridge's SetBand also
	// short-circuits current==target, so a duplicate is harmless, but we avoid the noise.)
	if act.SetBand != "" && act.SetBand != c.lastPaBand {
		c.lastPaBand = act.SetBand
		pubBand = act.SetBand
	}
	// Tuner in-line follow: dedup against the last inline intent we pushed so a retained
	// radio/state replay on reconnect doesn't re-emit an unchanged value. The tuner /cmd is
	// NOT retained (the ATU self-heals from this reconciler re-resolving on the retained
	// radio/state replay at its own reconnect), exactly like the PA /cmd above.
	var inlineRetry int
	var inlineGiveUp bool
	if act.SetInline != nil && (c.lastTunerInline == nil || *c.lastTunerInline != *act.SetInline) {
		c.lastTunerInline = act.SetInline
		pubInline = act.SetInline
		c.inlineIntentAt = c.clock()
		c.inlineSentAt = c.inlineIntentAt
		c.inlineRetries = 0
		c.inlineGaveUp = false
	} else if act.SetInline != nil {
		// Same intent as last sent: check that the tuner followed it.
		var resend bool
		resend, inlineRetry, inlineGiveUp = c.checkTunerInline(*act.SetInline)
		if resend {
			pubInline = act.SetInline
		}
	}
	tunerReported := c.tunerInline
	switchReported := c.in.SwitchSelected
	deferred := act.DeferredForTX
	c.mu.Unlock()

	if deferred {
		slog.Info("[reconcile] port change deferred: radio is transmitting (cold-switch)", "target", act.Decision.Target)
	}
	if pubState != nil {
		c.publishJSON(c.selfTopic("state"), pubState, 1, true)
		slog.Info("[reconcile] decision", "mode", pubState.Mode, "target", pubState.Target, "source", pubState.Source)
	}
	if pubSelect != "" {
		c.publishJSON(c.siblingTopic(slotAntSwitch, "cmd"), map[string]any{"select": pubSelect}, 1, true)
		if selectStuck {
			slog.Warn("[reconcile] ant-switch does not follow select, re-commanding",
				"port", pubSelect, "reported", switchReported, "every", selectResendInterval)
		} else {
			slog.Info("[reconcile] emit ant-switch select", "port", pubSelect)
		}
	}
	if pubFreq != 0 {
		c.publishJSON(c.siblingTopic(c.cfg.BandFollow.Slot, "cmd"),
			map[string]any{"action": "frequency", "freq_hz": pubFreq}, 1, true)
		slog.Info("[reconcile] band-follow", "slot", c.cfg.BandFollow.Slot, "freq_hz", pubFreq)
	}
	if pubBand != "" {
		// PA /cmd is NOT retained (acombridge subscribes not-retained; pa-mqtt-api.md).
		// Self-heal comes from this reconciler re-resolving on the retained radio/state
		// replay at its own reconnect — not from a retained pa/cmd.
		c.publishJSON(c.siblingTopic(c.cfg.PAFollow.Slot, "cmd"),
			map[string]any{"action": "set_band", "value": pubBand}, 1, false)
		slog.Info("[reconcile] pa band-follow", "slot", c.cfg.PAFollow.Slot, "band", pubBand)
	}
	if pubInline != nil {
		// Tuner /cmd is NOT retained (the ATU self-heals from this reconciler re-resolving on
		// the retained radio/state replay at reconnect), exactly like the PA /cmd above.
		if inlineRetry > 0 {
			slog.Warn("[reconcile] tuner did not follow the in-line intent; re-sending",
				"slot", c.cfg.TunerFollow.Slot, "want", *pubInline, "reported", tunerReported,
				"retry", inlineRetry, "max", tunerRetryMax)
		}
		c.publishJSON(c.siblingTopic(c.cfg.TunerFollow.Slot, "cmd"),
			map[string]any{"action": "set_inline", "value": *pubInline}, 1, false)
		slog.Info("[reconcile] tuner inline-follow", "slot", c.cfg.TunerFollow.Slot, "inline", *pubInline)
	}
	if inlineGiveUp {
		slog.Warn("[reconcile] tuner still differs from the in-line intent after the re-sends; leaving it",
			"slot", c.cfg.TunerFollow.Slot, "want", *act.SetInline, "reported", tunerReported, "retries", inlineRetry)
	}
}

// --- publish helpers --------------------------------------------------------

type statePayload struct {
	TS     string `json:"ts"`
	Mode   string `json:"mode"`
	Target string `json:"target"`
	Source string `json:"source"`
	// Activity is the station activity the idle ladder tier uses: "active" |
	// "inactive" (after [idle].timeout_minutes with no VFO change, TX or operator
	// hold). powerseq keys its idle standby on it.
	Activity string `json:"activity"`
	// LastActivity (RFC3339Nano) is the time of the last real activity seen by this
	// process; absent until the first one (a restart publishes none, so it never
	// reads as fresh activity). Re-published on every activity flip, not on every
	// VFO step.
	LastActivity string `json:"last_activity,omitempty"`
	// BandChoice is the operator's antenna choice for the current band, present only
	// when that band has band_policy.alternates (and the radio is online). Options
	// lists the ports, the default first; Selected is the port the auto tier uses.
	BandChoice *bandChoiceState `json:"band_choice,omitempty"`
}

func (c *Client) publishMeta() {
	capabilities := map[string]any{
		"controls": slotAntSwitch,
		"ladder":   []string{reconcile.SourceLock, reconcile.SourceIdle, reconcile.SourceOperator, reconcile.SourceAuto},
	}
	// `follows` advertises the radio-follow bindings this reconciler drives: a passive
	// antenna resource -> its controller slot (band-follow), plus the PA slot -> itself
	// (band-follow, §7.1) and the tuner slot -> itself (inline-follow, §7.1) when enabled.
	// Keyed by the resource/slot that tracks the radio.
	follows := map[string]string{}
	if c.cfg.BandFollow.Resource != "" {
		follows[c.cfg.BandFollow.Resource] = c.cfg.BandFollow.Slot
	}
	if c.cfg.PAFollow.Enabled {
		follows[c.cfg.PAFollow.Slot] = c.cfg.PAFollow.Slot
	}
	if c.cfg.TunerFollow.Enabled {
		follows[c.cfg.TunerFollow.Slot] = c.cfg.TunerFollow.Slot
	}
	if len(follows) > 0 {
		capabilities["follows"] = follows
	}
	meta := map[string]any{
		"schema":       "1.0",
		"role":         "reconciler",
		"link":         "none",
		"location":     c.cfg.Location,
		"host":         c.cfg.Host,
		"capabilities": capabilities,
		// Consumer-neutral field surface (integration model §3.1, Appendix C). The
		// reconciler is a logic slot: it reacts to state and emits intent (model §1),
		// so all of its /state fields are read-only sensors — no writable fields, no
		// actions. `source` is an enum whose options resolve via options_ref into
		// capabilities.ladder (the priority tiers, `lock` = the hf/ant-mode
		// storm/maintenance lock). `target` and `mode` are strings
		// (the resolved port and the derived auto/manual mode); they have no fixed
		// capability list to reference. hadiscovery renders HA discovery from this.
		"expose": map[string]any{
			"device": map[string]any{
				"name": "Antenna selector",
			},
			"fields": []map[string]any{
				{"key": "source", "name": "Source", "type": "enum", "options_ref": "ladder"},
				{"key": "target", "name": "Target", "type": "string"},
				{"key": "mode", "name": "Mode", "type": "string"},
				{"key": "activity", "name": "Activity", "type": "enum", "options": []string{"active", "inactive"}},
				{"key": "last_activity", "name": "Last activity", "type": "string"},
			},
		},
	}
	c.publishJSON(c.selfTopic("meta"), meta, 1, true)
}

// tokenTimeout bounds every paho token Wait (publishes AND subscribes). A
// broker that accepts the TCP connection but stalls PUBACK/SUBACK must not
// park the single jobs worker — the reconciler's idle walk-away grounding
// runs on it, and a parked worker silently stops that safety function while
// /status stays online (review S1a).
const tokenTimeout = 10 * time.Second

// waitToken bounds a token Wait; false = it did not complete in time (already
// logged). The caller still checks tok.Error() on true.
func waitToken(tok paho.Token, what, topic string) bool {
	if !tok.WaitTimeout(tokenTimeout) {
		slog.Error("[mqtt] "+what+" timed out", "topic", topic, "after", tokenTimeout)
		return false
	}
	return true
}

func (c *Client) subscribe(topic string, handler paho.MessageHandler) {
	tok := c.client.Subscribe(topic, 1, handler)
	if !waitToken(tok, "subscribe", topic) {
		return
	}
	if err := tok.Error(); err != nil {
		slog.Error("[mqtt] subscribe failed", "topic", topic, "err", err)
		return
	}
	slog.Info("[mqtt] subscribed", "topic", topic)
}

func (c *Client) publishJSON(topic string, v any, qos byte, retained bool) {
	b, _ := json.Marshal(v)
	tok := c.client.Publish(topic, qos, retained, b)
	if !waitToken(tok, "publish", topic) {
		return
	}
	if err := tok.Error(); err != nil {
		slog.Error("[mqtt] publish failed", "topic", topic, "err", err)
	}
}

func (c *Client) publishString(topic, payload string, qos byte, retained bool) {
	tok := c.client.Publish(topic, qos, retained, payload)
	if !waitToken(tok, "publish", topic) {
		return
	}
	if err := tok.Error(); err != nil {
		slog.Error("[mqtt] publish failed", "topic", topic, "err", err)
	}
}

// --- topic helpers ----------------------------------------------------------
// The slot address format lives in shared/schema; these wrap it for the suffix style this
// consumer uses (own meta/state/status, sibling slots).

func (c *Client) selfBase() string { return schema.SlotBase(c.site, c.station, c.slot) }
func (c *Client) selfTopic(suffix string) string {
	return schema.SiblingTopic(c.site, c.station, c.slot, suffix)
}
func (c *Client) siblingTopic(slot, suffix string) string {
	return schema.SiblingTopic(c.site, c.station, slot, suffix)
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}
