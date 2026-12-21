package mqtt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	paho "github.com/eclipse/paho.mqtt.golang"

	sharedmqtt "codeberg.org/kgbvax/stationa/shared/mqtt"
	schema "codeberg.org/kgbvax/stationa/shared/schema"

	"ultrabridge/internal/ub/service"
)

// bandCenterKHz maps a band label to its IARU Region 1 mid-band frequency in kHz.
var bandCenterKHz = map[string]uint16{
	"20m": 14175,
	"17m": 18118,
	"15m": 21225,
	"12m": 24940,
	"10m": 28850,
	"6m":  51000,
}

// bandOptions is the ordered list of bands exposed as a Home Assistant select.
var bandOptions = []string{"20m", "17m", "15m", "12m", "10m", "6m"}

type Client struct {
	client          paho.Client
	site            string
	station         string
	slot            string
	discoveryPrefix string
	location        string
	host            string
	// publishHADiscovery gates the legacy embedded HA discovery (integration model
	// §9). Default false: a standalone consumer (hadiscovery) renders discovery from
	// this bridge's consumer-neutral `expose` block in /meta instead.
	publishHADiscovery bool
	// antModeSlot is the antenna-mode logic slot (same site/station) whose
	// retained /state locks element extends; "" disables the subscription.
	antModeSlot string
	ctrl        *service.Controller

	// log carries component (via slog.Default), the slot address, and the
	// subsys=mqtt marker that replaces the old "[mqtt]" message prefix
	// (logging convention §2/§5 migration note).
	log *slog.Logger

	mu           sync.Mutex
	hasLastState bool
	lastState    publishedState

	// jobs serializes handler work (cmd execution + HA-birth republish) on a single
	// goroutine that is NOT one of paho's dispatch goroutines. paho delivers message
	// handlers INLINE on its matchAndDispatch goroutine when OrderMatters is true (the
	// default — see the paho Subscribe docs: "callback must not block or call functions
	// within this package that may block (e.g. Publish) other than in a new go routine").
	// The cmd handler does serial I/O (RCU-06 round-trips) and a blocking publish (retract
	// clear); the HA-birth handler republishes state/discovery. Running any of that inline
	// blocks dispatch — and with retained bursts can deadlock it the same way hadiscovery
	// deadlocked live. Routing the work here lets each handler return immediately while
	// keeping cmd execution sequential (commands are applied in arrival order). The queue
	// + worker live in shared/mqtt (Enqueue/RunJobs) so the same fix is shared with every
	// other stationa consumer.
	//
	// ctx governs this client's lifecycle: a child of the ctx passed to New, so a SIGTERM
	// cancels it and Close cancels it directly to stop the worker before disconnecting.
	ctx    context.Context
	cancel context.CancelFunc
	jobs   chan func()
}

// logger returns the client's slot/subsys-stamped logger, tolerating Clients
// built as bare struct literals (unit tests) that bypass New.
func (c *Client) logger() *slog.Logger {
	if c.log == nil {
		return slog.Default()
	}
	return c.log
}

type publishedState struct {
	FreqHz    int64
	Band      string
	Mode      string
	Moving    bool
	Retracted bool
	Offline   bool
	LastError string
	Lock      string
	// RetractSeq/HasRetractSeq flatten State.RetractSeq so the snapshot
	// stays comparable for the change dedup.
	RetractSeq    uint64
	HasRetractSeq bool
}

type statePayload struct {
	TS     string `json:"ts"`
	FreqHz int64  `json:"freq_hz"`
	Band   string `json:"band"`
	// Direction is the Ultrabeam element direction (forward/reverse/bidirectional).
	// It is deliberately NOT named "mode": on the station bus "mode" is the canonical
	// radio-mode vocabulary (cw/usb/lsb/...), a different concept (§4).
	Direction string `json:"direction"`
	Moving    bool   `json:"moving"`
	// Retracted is true after a successful retract until the next accepted
	// frequency/direction change (bridge-side latch, persisted across restarts;
	// re-established while an antenna-mode lock with retract is active).
	Retracted bool `json:"retracted"`
	// DeviceOnline is the canonical device-reachability field (model §3): true while the
	// RCU-06 is reachable over serial, false when it is not (and the bridge itself is
	// still up). Published on every state snapshot so consumers (HA, historians) can
	// distinguish "online" from "no data" — bridge liveness is /status, never a state
	// field. Exposed as a read-only boolean so hadiscovery renders a binary_sensor for
	// RCU-06 reachability.
	DeviceOnline bool   `json:"device_online"`
	Error        string `json:"error,omitempty"`
	// Lock is the antenna-mode lock (storm|maintenance) while hf/ant-mode
	// refuses element extends; omitted when unlocked.
	Lock string `json:"lock,omitempty"`
	// RetractSeq is the antenna-mode lock seq whose ensure-retract finished
	// (retract accepted, then elements latched in with the motors stopped on a
	// later poll); omitted otherwise. Unlike Retracted, a latch left from an
	// earlier lock never confirms the current seq: antmode leaves `retracting`
	// only on retract_seq == lock.seq (or its retract timeout).
	RetractSeq *uint64 `json:"retract_seq,omitempty"`
}

// New connects the bridge. antModeSlot names the antenna-mode slot whose
// retained /state locks element extends ("" disables the lock subscription).
func New(ctx context.Context, broker, clientID, site, station, slot, discoveryPrefix, location, host, user, password string, publishHADiscovery bool, antModeSlot string, ctrl *service.Controller) (*Client, error) {
	if site == "" || station == "" {
		return nil, fmt.Errorf("mqtt: site and station must be configured for station-model addressing")
	}
	if slot == "" {
		slot = "ant-ctrl"
	}
	if clientID == "" {
		// Client ID derives from the slot address (model §8) so a duplicate
		// connection is diagnosable on the broker.
		clientID = site + "-" + station + "-" + slot
	}
	if discoveryPrefix == "" {
		discoveryPrefix = "homeassistant"
	}

	c := &Client{
		site:               site,
		station:            station,
		slot:               slot,
		discoveryPrefix:    discoveryPrefix,
		location:           location,
		host:               host,
		publishHADiscovery: publishHADiscovery,
		antModeSlot:        antModeSlot,
		ctrl:               ctrl,
		// slot=<site>/<station>/<slot> on every line; subsys=mqtt replaces the
		// old "[mqtt]" prefix.
		log:  slog.Default().With("slot", site+"/"+station+"/"+slot, "subsys", "mqtt"),
		jobs: make(chan func(), 256),
	}
	c.ctx, c.cancel = context.WithCancel(ctx)
	go sharedmqtt.RunJobs(c.ctx, c.jobs)

	opts := paho.NewClientOptions().
		AddBroker(broker).
		SetClientID(clientID).
		SetAutoReconnect(true).
		SetCleanSession(false).
		SetWill(c.statusTopic(), "offline", 1, true)

	if user != "" {
		opts.SetUsername(user)
	}
	if password != "" {
		opts.SetPassword(password)
	}

	opts.SetConnectionLostHandler(func(_ paho.Client, err error) {
		// Degraded but recovering: paho auto-reconnects (logging convention §3).
		c.logger().Warn("connection lost", "err", err)
	})
	opts.SetOnConnectHandler(func(_ paho.Client) {
		c.logger().Info("connected", "broker", broker, "client_id", clientID)
		c.onConnect(nil)
	})

	c.client = paho.NewClient(opts)
	// Register the ant-mode route BEFORE connecting: with the persistent
	// session the broker may deliver to the stored subscription as soon as the
	// session resumes, ahead of the Subscribe in onConnect; without a route
	// paho would hand that message to the (absent) default handler and drop it.
	if t := c.antModeTopic(); t != "" {
		c.client.AddRoute(t, c.onAntMode)
	}
	c.logger().Info("connecting", "broker", broker, "client_id", clientID)
	// Context-aware connect: paho's Connect().Wait() blocks ignoring ctx, so a SIGTERM while
	// the broker is unreachable can't interrupt it and systemd must SIGKILL after
	// TimeoutStopSec. sharedmqtt.Connect bridges the wait through a goroutine + select on
	// ctx.Done (see the stationa memory on paho connect).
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
	// Stop the worker first so no cmd/HA-birth work (which does serial I/O + publishes)
	// races with shutdown.
	c.cancel()
	sharedmqtt.DisconnectOffline(c.client, c.statusTopic(), 250)
}

// onConnect is the connect ritual, run by paho on its own goroutine on every
// connect AND auto-reconnect — synchronous publishes are safe here (this is
// never paho's dispatch goroutine). Order matters: status → meta → state →
// subscribe. The /cmd subscription arms last, so a replayed command is never
// handled against a bus that hasn't already seen the fresh /state; the
// ant-mode lock subscribes just before it, so its retained state lands ahead
// of any retained /cmd (the controller's startup hold covers the rest).
func (c *Client) onConnect(_ paho.Client) {
	c.publishString(c.statusTopic(), "online", 1, true)
	c.PublishMeta()
	c.republishState()
	// Re-subscribe on every connect in case the broker lost session state.
	c.subscribeAntMode()
	c.subscribeCmd()
	c.subscribeHABirth()
}

// republishState re-lands the retained /state after a (re)connect: the broker
// may have flushed retained messages, and shouldPublishState's change-only
// dedup would otherwise keep /state stale-or-missing indefinitely while the
// antenna sits idle. Clearing the dedup latch makes the next PublishState
// unconditional.
func (c *Client) republishState() {
	c.mu.Lock()
	c.hasLastState = false
	c.mu.Unlock()
	c.PublishState(c.ctrl.State())
}

func (c *Client) PublishState(state service.State) {
	snap := stateSnapshot(state)
	if !c.shouldPublishState(snap) {
		return
	}
	payload := statePayload{
		TS:           time.Now().UTC().Format(time.RFC3339),
		FreqHz:       snap.FreqHz,
		Band:         snap.Band,
		Direction:    snap.Mode,
		Moving:       snap.Moving,
		Retracted:    snap.Retracted,
		DeviceOnline: !snap.Offline,
		Error:        snap.LastError,
		Lock:         snap.Lock,
	}
	if snap.HasRetractSeq {
		seq := snap.RetractSeq
		payload.RetractSeq = &seq
	}
	c.publishJSON(c.stateTopic(), payload, 1, true)
}

func (c *Client) PublishMeta() {
	c.publishJSON(c.metaTopic(), c.metaPayload(), 1, true)
}

// metaPayload builds the retained /meta birth certificate, including the consumer-neutral
// `expose` block. Extracted from PublishMeta so the expose surface is testable without a
// broker connection.
func (c *Client) metaPayload() map[string]any {
	meta := map[string]any{
		"schema": "1.0",
		// Canonical role (model §4): a controller that tunes a passive antenna
		// resource. The device name (Ultrabeam RCU-06) lives in `device`, never in
		// the role or the address.
		"role": "ant-ctrl",
		"device": map[string]any{
			"model": "Ultrabeam RCU-06",
		},
		"link": "serial",
		"capabilities": map[string]any{
			"bands":      bandOptions,
			"directions": []string{"forward", "reverse", "bidirectional"},
		},
		// Consumer-neutral field surface (integration model §3.1, Appendix C). No
		// consumer vocabulary here — hadiscovery renders HA discovery from this.
		// ultrabridge is read-write: freq_hz/band/direction are writable setpoints backed
		// by /cmd, moving is a read-only boolean, and retract is a one-shot action.
		// The enum options resolve via options_ref against capabilities above.
		"expose": map[string]any{
			"device": map[string]any{
				"name":         "UltraBeam Antenna",
				"model":        "RCU-06",
				"manufacturer": "Ultrabeam",
				// No "area": hadiscovery supplies the deployment-wide default HA area
				// (config `area`, default "Bauwagen") for slots that do not name one
				// (integration model §9 — the bridge carries no HA/area knowledge).
			},
			"fields": []map[string]any{
				{
					"key": "freq_hz", "name": "Frequency", "type": "number",
					"unit": "Hz", "class": "frequency", "state_class": "measurement",
					"writable": true,
					"min":      minCmdFreqHz, "max": maxCmdFreqHz, "step": 1000,
					"command": map[string]any{"action": "frequency", "value_key": "freq_hz", "value_type": "int"},
				},
				{
					"key": "band", "name": "Band", "type": "enum", "options_ref": "bands",
					"writable": true,
					"command":  map[string]any{"action": "band", "value_key": "value", "value_type": "string"},
				},
				{
					"key": "direction", "name": "Direction", "type": "enum", "options_ref": "directions",
					"writable": true,
					"command":  map[string]any{"action": "direction", "value_key": "value", "value_type": "string"},
				},
				{"key": "moving", "name": "Moving", "type": "boolean"},
				{"key": "retracted", "name": "Retracted", "type": "boolean"},
				// device_online and error are read-only diagnostics: RCU-06 reachability
				// (binary_sensor) and the last error string (sensor). The bridge stays up
				// (/status online) while the device is down, so these surface device health
				// that /status alone cannot.
				{"key": "device_online", "name": "Device online", "type": "boolean"},
				{"key": "error", "name": "Last error", "type": "string"},
				// Antenna-mode lock (storm|maintenance; absent when unlocked):
				// read-only — the mode is owned by hf/ant-mode.
				{"key": "lock", "name": "Antenna mode lock", "type": "string"},
			},
			"actions": []map[string]any{
				{
					"key": "retract", "name": "Retract",
					"command": map[string]any{"action": "retract"},
				},
			},
		},
	}
	if c.location != "" {
		meta["location"] = c.location
	}
	if c.host != "" {
		meta["host"] = c.host
	}
	return meta
}

func stateSnapshot(state service.State) publishedState {
	snap := publishedState{
		FreqHz:    int64(state.FrequencyKHz) * 1000,
		Band:      state.BandName,
		Mode:      state.ModeName,
		Moving:    state.MotorsMoving,
		Retracted: state.Retracted,
		Offline:   state.Offline,
		LastError: state.LastError,
		Lock:      state.Lock,
	}
	if state.RetractSeq != nil {
		snap.RetractSeq, snap.HasRetractSeq = *state.RetractSeq, true
	}
	return snap
}

func (c *Client) shouldPublishState(snapshot publishedState) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.hasLastState && c.lastState == snapshot {
		return false
	}
	c.lastState = snapshot
	c.hasLastState = true
	return true
}

// PublishDiscoveryIfEnabled emits the legacy embedded HA discovery only when its gate is
// on. The standalone hadiscovery consumer renders discovery from /meta.expose otherwise
// (integration model §9).
func (c *Client) PublishDiscoveryIfEnabled() {
	if c.publishHADiscovery {
		c.PublishDiscovery()
	}
}

func (c *Client) PublishDiscovery() {
	nodeID := c.station + "-" + c.slot
	device := map[string]any{
		"identifiers":    []string{nodeID},
		"name":           "UltraBeam Antenna",
		"manufacturer":   "Ultrabeam",
		"model":          "RCU-06",
		"suggested_area": "Radio shack",
	}
	avail := []map[string]any{
		{"topic": c.statusTopic(), "payload_available": "online", "payload_not_available": "offline"},
	}
	st := c.stateTopic()
	cmd := c.cmdTopic()

	c.publishJSON(c.discoveryTopic("sensor", nodeID, "frequency"), map[string]any{
		"name":                nodeID + "_frequency",
		"unique_id":           nodeID + "_frequency",
		"state_topic":         st,
		"availability":        avail,
		"unit_of_measurement": "Hz",
		"device_class":        "frequency",
		"state_class":         "measurement",
		"value_template":      "{{ value_json.freq_hz }}",
		"device":              device,
	}, 1, true)
	c.publishJSON(c.discoveryTopic("sensor", nodeID, "band"), map[string]any{
		"name":           nodeID + "_band",
		"unique_id":      nodeID + "_band",
		"state_topic":    st,
		"availability":   avail,
		"icon":           "mdi:alpha-b-circle-outline",
		"value_template": "{{ value_json.band }}",
		"device":         device,
	}, 1, true)
	c.publishJSON(c.discoveryTopic("sensor", nodeID, "direction"), map[string]any{
		"name":           nodeID + "_direction",
		"unique_id":      nodeID + "_direction",
		"state_topic":    st,
		"availability":   avail,
		"value_template": "{{ value_json.direction }}",
		"device":         device,
	}, 1, true)
	c.publishJSON(c.discoveryTopic("binary_sensor", nodeID, "moving"), map[string]any{
		"name":           nodeID + "_moving",
		"unique_id":      nodeID + "_moving",
		"state_topic":    st,
		"availability":   avail,
		"payload_on":     "ON",
		"payload_off":    "OFF",
		"value_template": "{{ 'ON' if value_json.moving else 'OFF' }}",
		"device":         device,
	}, 1, true)
	c.publishJSON(c.discoveryTopic("number", nodeID, "frequency_set"), map[string]any{
		"name":                nodeID + "_frequency_set",
		"unique_id":           nodeID + "_frequency_set",
		"state_topic":         st,
		"command_topic":       cmd,
		"command_template":    `{"action":"frequency","freq_hz":{{ value | int }}}`,
		"availability":        avail,
		"mode":                "box",
		"min":                 minCmdFreqHz,
		"max":                 maxCmdFreqHz,
		"step":                1000,
		"unit_of_measurement": "Hz",
		"value_template":      "{{ value_json.freq_hz }}",
		"retain":              true,
		// Retained on purpose: a retained HA /cmd is safe here — onCmd clears the
		// topic after every execution (model §8 rule 1), so a retained write executes
		// exactly once and cannot re-fire on reconnect.
		"device": device,
	}, 1, true)
	c.publishJSON(c.discoveryTopic("select", nodeID, "direction_set"), map[string]any{
		"name":             nodeID + "_direction_set",
		"unique_id":        nodeID + "_direction_set",
		"state_topic":      st,
		"command_topic":    cmd,
		"command_template": `{"action":"direction","value":"{{ value }}"}`,
		"availability":     avail,
		"options":          []string{"forward", "reverse", "bidirectional"},
		"value_template":   "{{ value_json.direction }}",
		"retain":           true,
		// Retained on purpose — see the frequency_set comment (§8 rule 1 clears it).
		"device": device,
	}, 1, true)
	c.publishJSON(c.discoveryTopic("select", nodeID, "band_set"), map[string]any{
		"name":             nodeID + "_band_set",
		"unique_id":        nodeID + "_band_set",
		"state_topic":      st,
		"command_topic":    cmd,
		"command_template": `{"action":"band","value":"{{ value }}"}`,
		"availability":     avail,
		"options":          bandOptions,
		"value_template":   "{{ value_json.band }}",
		"icon":             "mdi:radio-tower",
		"retain":           true,
		// Retained on purpose — see the frequency_set comment (§8 rule 1 clears it).
		"device": device,
	}, 1, true)
	c.publishJSON(c.discoveryTopic("button", nodeID, "retract"), map[string]any{
		"name":          nodeID + "_retract",
		"unique_id":     nodeID + "_retract",
		"command_topic": cmd,
		"payload_press": `{"action":"retract"}`,
		"availability":  avail,
		"device":        device,
	}, 1, true)
}

func (c *Client) BindCommands(ctx context.Context) {
	c.subscribeAntMode()
	c.subscribeCmd()
	c.subscribeHABirth()
	_ = ctx
}

// subscribeCmd subscribes /cmd at QoS 0 ON PURPOSE. With a persistent session
// (CleanSession=false) a QoS-1 subscription lets the broker QUEUE every /cmd published
// while this bridge is offline and replay the whole backlog on reconnect — observed live
// 2026-09-03 as ~18 h of queued frequency commands executed on the antenna the moment the
// connection came back. QoS 0 stops offline queueing; retained delivery (the last
// retained cmd) still works at any subscription QoS, and clearCmdTopic after every
// executed action means nothing stale lingers to be re-delivered. powerseq subscribes
// its own /cmd at QoS 0 for the same reason; the §8.1 "QoS 1 on every subscribe" rule
// predates this defense and is amended by the queued-command-replay rule.
func (c *Client) subscribeCmd() {
	_ = c.subscribe(c.cmdTopic(), 0, c.onCmd)
}

// subscribeAntMode subscribes the antenna-mode slot's retained /state at QoS 0
// for the same persistent-session reason as /cmd: a QoS-1 subscription would
// queue every lock transition published while the bridge is offline and replay
// the backlog. Only the latest retained snapshot matters (steady state), and
// retained delivery works at any QoS.
func (c *Client) subscribeAntMode() {
	if t := c.antModeTopic(); t != "" {
		_ = c.subscribe(t, 0, c.onAntMode)
	}
}

// onAntMode is the hf/ant-mode/state handler. It runs on paho's dispatch
// goroutine, so it only parses and records under the controller's lock mutex
// (no I/O, no publish); the poll loop, woken via Controller.LockKick, runs
// the ensure-retract and publishes the lock in /state.
func (c *Client) onAntMode(_ paho.Client, msg paho.Message) {
	c.ctrl.ApplyAntMode(msg.Payload())
}

// cmdMaxAge bounds how old a /cmd may be when its producer stamped it with a ts.
// Producers SHOULD stamp commands; the MQTT-level defenses (QoS-0 subscription +
// clear-after-execute) cover producers that predate the field.
const cmdMaxAge = 30 * time.Second

// minCmdFreqHz and maxCmdFreqHz bound a /cmd "frequency" (1.8 to 54 MHz, the
// range /meta and the HA discovery advertise). onCmd rejects values outside it.
const (
	minCmdFreqHz = 1800000
	maxCmdFreqHz = 54000000
)

// onCmd is the /cmd handler, extracted so it is unit-testable. It parses the command in the
// paho handler (non-blocking) and runs the serial I/O + retained-cmd clear on the worker
// so it never blocks paho's inline dispatch goroutine.
//
// Commands are one-shot: whatever the payload, the retained topic is cleared once the
// worker has acted on it, so no command can re-fire on the next (re)connect. The old
// re-apply-the-retained-cmd self-heal (api doc §6) is gone: a persistent session replays
// the full queued history, not just the last value, and a retained setpoint outlives the
// operator that wrote it — both observed live 2026-09-03.
func (c *Client) onCmd(_ paho.Client, msg paho.Message) {
	var cmd struct {
		Action string `json:"action"`
		Value  string `json:"value,omitempty"`
		FreqHz int64  `json:"freq_hz,omitempty"`
		// Ts is the optional producer timestamp (RFC3339). When present, a command older
		// than cmdMaxAge (or from the future) is dropped before it can reach the serial
		// device — the guard that keeps a long-offline backlog from moving the antenna.
		Ts string `json:"ts,omitempty"`
	}
	if len(msg.Payload()) == 0 {
		// Empty payload = the retained-clear marker (our own clearCmdTopic echo — we are
		// subscribed to the topic we clear). Not a command; do not re-clear (that would
		// echo another empty payload and loop forever).
		return
	}
	if err := json.Unmarshal(msg.Payload(), &cmd); err != nil || cmd.Action == "" {
		// Dropped malformed data → Error (logging convention §3).
		c.logger().Error("rx invalid cmd", "topic", msg.Topic(), "payload", string(msg.Payload()))
		c.clearCmdTopicAsync()
		return
	}
	if cmd.Ts != "" {
		ts, err := time.Parse(time.RFC3339, cmd.Ts)
		if err != nil {
			c.logger().Error("rx cmd with bad ts", "ts", cmd.Ts, "err", err)
			c.clearCmdTopicAsync()
			return
		}
		if age := time.Since(ts); age > cmdMaxAge || age < -cmdMaxAge {
			c.logger().Warn("dropping stale cmd", "action", cmd.Action, "age", age.Round(time.Second), "max", cmdMaxAge)
			c.clearCmdTopicAsync()
			return
		}
	}
	if cmd.Action == "frequency" && (cmd.FreqHz < minCmdFreqHz || cmd.FreqHz > maxCmdFreqHz) {
		// Out of the advertised /meta range (or missing: freq_hz 0). Converting
		// it to uint16 kHz would wrap (144.3 MHz -> 13228 kHz) or send 0 kHz to
		// the RCU-06, so reject it before it reaches the device.
		c.logger().Warn("frequency cmd out of range", "freq_hz", cmd.FreqHz, "min", minCmdFreqHz, "max", maxCmdFreqHz)
		c.clearCmdTopicAsync()
		return
	}
	c.logger().Info("rx cmd", "action", cmd.Action, "value", cmd.Value, "freq_hz", cmd.FreqHz)
	sharedmqtt.Enqueue(c.jobs, func() {
		var err error
		switch cmd.Action {
		case "frequency":
			khz := uint16(cmd.FreqHz / 1000)
			err = c.ctrl.SetFrequency(c.ctx, khz, "") // "" = keep the current direction
		case "direction", "mode": // "mode" accepted as a deprecated alias for "direction"
			err = c.ctrl.SetMode(c.ctx, cmd.Value)
		case "band":
			khz, ok := bandCenterKHz[strings.TrimSpace(cmd.Value)]
			if !ok {
				c.logger().Warn("unknown band in cmd", "band", cmd.Value)
				break
			}
			err = c.ctrl.SetFrequency(c.ctx, khz, "") // "" = keep the current direction
		case "retract":
			err = c.ctrl.Retract(c.ctx)
		default:
			c.logger().Warn("unknown cmd action", "action", cmd.Action)
		}
		if errors.Is(err, service.ErrLocked) {
			// Refused by the antenna-mode lock: the controller already logged
			// one Warn for this refusal streak.
			c.logger().Debug("cmd refused by antenna mode lock", "action", cmd.Action)
		} else if err != nil {
			// A refused or failed cmd (e.g. a direction change beamsteer sent)
			// must reach the journal — it used to vanish into `_ =`.
			c.logger().Warn("cmd failed", "action", cmd.Action, "value", cmd.Value, "freq_hz", cmd.FreqHz, "err", err)
		}
		// One-shot semantics: clear the retained cmd after every action (or rejection,
		// including a lock refusal) so nothing re-executes on the next (re)connect —
		// not just retract.
		c.clearCmdTopic()
	})
}

// clearCmdTopic publishes an empty retained payload so no stale /cmd can re-fire on the
// next (re)connect. Runs on the jobs worker: it does a blocking QoS-1 publish, which must
// never happen inline on paho's dispatch goroutine (see the Client.jobs comment).
func (c *Client) clearCmdTopic() {
	if token := c.client.Publish(c.cmdTopic(), 1, true, []byte{}); token.Wait() && token.Error() != nil {
		c.logger().Error("failed to clear cmd topic", "err", token.Error())
	}
}

// clearCmdTopicAsync queues the retained-cmd clear onto the jobs worker; safe to call from
// the paho dispatch goroutine (parse-time rejections land here).
func (c *Client) clearCmdTopicAsync() {
	sharedmqtt.Enqueue(c.jobs, c.clearCmdTopic)
}

func (c *Client) subscribeHABirth() {
	_ = c.subscribe("homeassistant/status", 1, c.onHAStatus)
}

// onHAStatus is the homeassistant/status handler, extracted so it is unit-testable. The
// "online" check stays in the handler (non-blocking); the republish (which publishes
// synchronously) runs on the worker — never inline on paho's dispatch goroutine. (hadiscovery,
// the standalone consumer, owns HA discovery and its own rebirth from /meta otherwise; §9.)
func (c *Client) onHAStatus(_ paho.Client, msg paho.Message) {
	if !strings.EqualFold(strings.TrimSpace(string(msg.Payload())), "online") {
		return
	}
	sharedmqtt.Enqueue(c.jobs, func() {
		if c.publishHADiscovery {
			c.logger().Info("Home Assistant online, re-publishing embedded discovery")
			c.PublishDiscovery()
		}
		// HA's restart wipes its retained view too — bypass the dedup exactly
		// like the connect ritual does.
		c.republishState()
	})
}

func (c *Client) subscribe(topic string, qos byte, handler paho.MessageHandler) error {
	if token := c.client.Subscribe(topic, qos, handler); token.Wait() && token.Error() != nil {
		c.logger().Error("subscribe failed", "topic", topic, "err", token.Error())
		return token.Error()
	}
	c.logger().Info("subscribed", "topic", topic, "qos", qos)
	return nil
}

func (c *Client) publishJSON(topic string, v any, qos byte, retained bool) {
	b, _ := json.Marshal(v)
	if token := c.client.Publish(topic, qos, retained, b); token.Wait() && token.Error() != nil {
		c.logger().Error("publish failed", "topic", topic, "err", token.Error())
		return
	}
	// Per-exchange protocol detail → Debug (logging convention §3).
	c.logger().Debug("tx", "topic", topic, "qos", qos, "retained", retained, "payload", string(b))
}

func (c *Client) publishString(topic, payload string, qos byte, retained bool) {
	if token := c.client.Publish(topic, qos, retained, payload); token.Wait() && token.Error() != nil {
		c.logger().Error("publish failed", "topic", topic, "err", token.Error())
		return
	}
	c.logger().Debug("tx", "topic", topic, "qos", qos, "retained", retained, "payload", payload)
}

// Topic helpers. The slot address format lives in shared/schema; these wrap it for the
// planes this bridge publishes. discoveryTopic is the HA discovery tree (prefix, not a
// slot), which schema does not model, so it stays local.

func (c *Client) stateTopic() string  { return schema.StateTopic(c.site, c.station, c.slot) }
func (c *Client) metaTopic() string   { return schema.MetaTopic(c.site, c.station, c.slot) }
func (c *Client) statusTopic() string { return schema.StatusTopic(c.site, c.station, c.slot) }
func (c *Client) cmdTopic() string    { return schema.CmdTopic(c.site, c.station, c.slot) }

// antModeTopic is the antenna-mode slot's /state, or "" when the lock is disabled.
func (c *Client) antModeTopic() string {
	if c.antModeSlot == "" {
		return ""
	}
	return schema.StateTopic(c.site, c.station, c.antModeSlot)
}

func (c *Client) discoveryTopic(component, nodeID, objectID string) string {
	return fmt.Sprintf("%s/%s/%s/%s/config", c.discoveryPrefix, component, nodeID, objectID)
}
