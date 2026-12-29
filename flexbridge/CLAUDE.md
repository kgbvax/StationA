# CLAUDE.md — flexbridge

flexbridge is a **read-only** bridge for radio tuning state: it observes a FlexRadio
SmartSDR radio (the station's FLEX-8400; the SmartSDR TCP/IP API is common to the 6000 and
8000 series) over the SmartSDR TCP/IP API, and publishes state to MQTT. The exceptions are
**band changes**, **slice mode**, the **receive antenna**, the **noise blanker and noise reduction**, the **Digital Voice Keyer (DVK)**,
**mic profiles**, the **RF power setpoint**, and the **RF power ceiling**:

- **Band changes** (`set_band`): the bridge drives SmartSDR's native band-stacking from
  the `/cmd` plane — `display pan s <pan_handle> band=<wavelength>` changes the band on a
  panadapter and the radio restores the last-used frequency/mode for that band. `/state`
  stays frequency-derived: after a band change the bridge republishes the radio's tuned
  `freq_hz` and `band` is still derived from it (the model's band/freq-can't-disagree
  invariant holds).
- **Slice mode** (`set_mode`, `cw`/`usb`/`lsb`): `slice set <idx> mode=<MODE>` on the
  slice `/state` reports (TX, else active). The caller picks the sideband; the bridge only
  maps the name.
- **Receive antenna** (`select_rx`, `ant1`/`ant2`/`rx_a`): `slice set <idx> rxant=<PORT>` on
  the slice being listened on (`rxInputSlice`: the active slice, slice A in split). Receive
  path only; `txant`, and with it antenna-select and the PA chain, is untouched.
- **Noise blanker and noise reduction** (`set_nb`, `set_nr`; `on`/`off`/`0`..`100`): `slice set
  <idx> nb=<0|1> [nb_level=<n>]` (and `nr`) on the same slice as `select_rx`. Sender: logotter.
- **DVK** (SmartSDR v4+): the bridge drives DVK playback (play/stop) from `/cmd` and
  observes DVK status on `/state`.
- **Mic profiles** (`set_mic_profile`): the bridge drives SmartSDR's **native** mic profiles
  (`profile mic load`) from `/cmd`. The available list is queried once via the one-shot
  `profile mic info` command (in the handshake) and published on `/state.mic_profiles`; the
  active name (`/state.mic_profile`) is tracked client-side as "last loaded" (SmartSDR
  reports no active mic profile). This is deliberately the radio's own profile mechanism, not
  a custom preset layer. There is **no save** — `profile mic save` is obsolete on SmartSDR
  v4+ (malformed reply); profile creation uses a file-transfer mechanism out of scope here.
- **RF power setpoint** (`set_rf_power`, `"0"`..`"100"` W): `transmit set rfpower=<n>`,
  sent by logotter's Station panel. A value above an active ceiling is clamped to the
  ceiling before it is sent (`setRFPower` in `internal/bridge/powerlimit.go`), so the
  ceiling always wins. One-shot: with the radio offline it is a logged no-op, not held.
  An accepted `transmit set` (reply code 0) is applied to the bridge's own transmit state
  (`applyAcceptedTransmitCmd`), as for slice commands, so `/state.rf_power_w` shows it even if
  the radio does not echo the change to the commanding client (not yet checked live).
- **PA power rule** (config `[power_limit] pa_operate_w`, station value 60, 0 = off): the
  bridge subscribes to `hf/pa` `/state` and `/status` and sets the ceiling itself
  (`internal/bridge/palimit.go`). PA in `operate`: 60 W. PA in `standby`: no ceiling. With
  `mechanism = "native"` the radio's `max_power_level` goes to 60 W and back to 100 W, and the
  RF power setting stays as it is. `standby` lifts the ceiling only while the PA bridge and
  the amplifier link are both live. Otherwise the last ceiling stays. With the rule on,
  `set_rf_power_limit` is refused. No `tx-guard` slot (named below) runs on the station.
- **RF power ceiling** (`set_rf_power_limit`): the `tx-guard` logic slot sets a ceiling
  in watts while the HF PA is live. The bridge holds it (it survives radio
  reconnects, not a bridge restart) and enforces it **bridge-locally** in
  `internal/bridge/powerlimit.go`. On every `transmit` status frame (`sub tx all`) it
  lowers `rfpower`/`tunepower` above the ceiling (`clamp`) and/or drives the radio's own
  `max_power_level` (`native`), per config `power_limit.mechanism`. It is a ceiling, not
  a setpoint: it never raises output and never restores a power on lift.

A second command path exists besides MQTT `/cmd`: the optional **Hamlib rigctld emulation**
(`internal/rigctld`, config `[rigctld] listen`, station port `4535`; see below). It sets only
VFO A's frequency and mode.

Apart from band changes (including the split collapse on a band change, see Split), slice mode, receive antenna, noise blanker and noise reduction, DVK, mic profiles, the power setpoint and the power ceiling it never sends commands to the radio.

---

## Commands

```bash
make build        # local binary -> bin/flexbridge
make pi           # cross-compile for Raspberry Pi arm64 -> bin/flexbridge-linux-arm64
make test         # unit tests (no network required)
make test-race    # tests with race detector
make vet          # go vet
make fmt          # gofmt -s -w .
make run          # build + run with config.example.toml
```

Run a single test package or test:
```bash
go test ./internal/flexradio/...
go test ./internal/bridge/... -run TestGate
```

---

## Architecture

**Data flows:**

1. **UDP discovery** (`flexradio.Discover`) — broadcast to `255.255.255.255:4992`,
   receives the radio's IP, serial, and model.
2. **TCP connection** (`flexradio.Client`) — port 4992 (SmartSDR TCP/IP API). On connect
   runs a handshake: sends `version`, subscribes to `slice/radio/interlock/atu/pan/tx/client all`,
   queries `info` (model/serial/firmware), then sends best-effort `sub dvk all` (SmartSDR
   v4+) and `profile mic info` (fire-and-forget so a v3/unlicensed radio rejecting them
   cannot break the handshake). After that, `Client.Run` blocks reading async status lines
   under a probe-based liveness watchdog: after 10 s of silence Run sends an eliciting
   `version` probe and drops the connection if nothing arrives within 5 s. SmartSDR is
   on-change-only — silence alone is never fatal; only silence after an eliciting write is.
   The probe runs on Run's own goroutine (`sendAwaitReply` shares the bufio reader — single
   reader, always).

There is **no UDP meter stream**. The handshake sends no `client udpport`/`meter list`.
The unwired VITA-49 decoder and meter registry were removed on 2026-12-10 (see git history
before that date if meters ever come into scope).

The TCP read loop (`Client.Run`) is the only radio-event feed: it calls
`Bridge.HandleStatus`. A process-lifetime goroutine, `Bridge.StateHeartbeat`, republishes
the `/state` snapshot every 5 s while `device_online` is true; every other `/state` publish
is change-gated.

Every command goes out as `C<seq>|<cmd>` with its own seq. The radio answers
`R<seq>|<hex code>|<message>`; `Client.Run` maps the reply back to the command and hands it
to `Bridge.HandleReply`, which logs a refused command as a Warn with the code and message.

A further path drives the radio: the paho `/cmd` subscription. Its handler must not call the
bridge inline (a band-change or DVK command is a blocking TCP write), so it funnels payloads
through a bounded channel to a single `sharedmqtt.RunJobs` worker that calls
`Bridge.HandleCommand` serially. `HandleCommand` dispatches `set_band`, `set_freq`, `set_mode`, `select_rx`, `set_nb`, `set_nr`, DVK
and `set_mic_profile` intent to the radio through the `Commander` interface
(`*flexradio.Client` implements it, injected per connect cycle via `SetCommander`;
`Reset()` clears it on disconnect). No ack is published — consumers confirm on `/state`
(`freq_hz`/`band`/`mode` for band changes, `mode` for `set_mode`, `rx_input` for `select_rx`, `nb`/`nb_level` for `set_nb`, `nr`/`nr_level` for `set_nr`, `dvk_status`/`dvk_id` for
DVK, `mic_profile` for mic profiles), the fire-and-observe plane discipline. Panadapters are tracked from `sub pan all` status so
`set_band` can target a pan handle.

A fourth goroutine, `Bridge.RunPowerLimit` (process lifetime, like `StateHeartbeat`),
enforces the power ceiling. It wakes on `transmit` status changes, on a new ceiling,
on `SetCommander`, and every 5 s. It plans with the pure `planLimit` and sends
through the `Commander` outside the lock, so neither the radio read loop nor the
`/cmd` worker blocks on it.

`Bridge` (`internal/bridge/bridge.go`) owns all shared state under `sync.RWMutex`.

**Reconnect loop** (`cmd/flexbridge/main.go:radioLoop`): connects, runs until disconnect, then
exponential-backoffs and retries (2 s → 60 s, ×1.5). The backoff resets to 2 s after any
connection that lived ≥ 1 min — without that it only ever grew, so one long outage doomed
every later reconnect to the full 60 s wait. Calls `Bridge.Reset()` between attempts to clear stale
state and force republish on reconnect.

---

## Hamlib rigctld emulation

`internal/rigctld` speaks the Hamlib rigctld network protocol, so WSJT-X, Log4OM, DXLog and
fldigi (rig type "Hamlib NET rigctl", host `scmino`, port `4535`) can read and tune the FLEX
without SmartSDR CAT. Off unless `[rigctld] listen` is set (deploy.sh seeds `0.0.0.0:4535`
on a first deploy; a running device needs the section added by hand, then a restart). Port
4532, the Hamlib default, is taken by `rigctld-ic9700` on scmino. A taken port fails the start.

- Frequency and mode are **VFO A** (`rxInputSlice`: the active slice, slice A in split), so `F`
  then `M` change one slice. `i`/`x` give the TX slice's frequency and mode. `RigSnapshot`, `RigSetFreq`,
  `RigSetMode` in `internal/bridge/rig.go` are the only bridge surface; set commands call the
  `Commander` directly under the server's command mutex and report a missing radio or slice
  as `RPRT -9`, never a false success.
- Settable modes: USB, LSB, CW (CWR), AM, FM and the digital modes (PKTUSB/RTTY → DIGU,
  PKTLSB/RTTYR → DIGL). Reads report DIGU/DIGL as PKTUSB/PKTLSB. Asking for the mode the slice
  already has sends nothing. `\dump_state` advertises the mode mask `0xc3f` (AM, CW, USB, LSB,
  RTTY, FM, PKTLSB, PKTUSB) in the ranges and tuning steps, and a 2.4 kHz filter for SSB, RTTY
  and the PKT modes, so a client that checks the mode list sees the data modes. Not yet tried
  with WSJT-X in Data/Pkt mode.
- **No PTT** (`T 1` → `RPRT -11`; `T 0` → `RPRT 0`), no split control (`S 1` → `RPRT -11`;
  `S 0` only while not split). flexbridge never transmits. `ptt_type=0` in `\dump_state`.
- Not authenticated, 16 sessions, 5 min idle reap, 5 s write deadline (the station no-auth
  posture, like the rotator listeners).
- The dialect was checked against the real Hamlib 4.7.2 `rigctl -m 2` client and `rigctld -m 1`.
  Regression guard: `RIGCTL_LIVE_ADDR=127.0.0.1:14598 go test ./internal/rigctld -run TestServeForRigctl`,
  then point `rigctl -m 2 -r 127.0.0.1:14598` at it. Quirks learned: the client stalls 20 s when
  `\get_lock_mode` lacks the trailing `RPRT 0`, and waits for `RPRT 0` after `q`.
  Not tried with WSJT-X or a logger yet.

---

## MQTT topics

flexbridge publishes to the station integration model topics:

```
muehle/hf/radio/meta      retained  birth certificate (capabilities + expose JSON)
muehle/hf/radio/state     retained  live state JSON snapshot
muehle/hf/radio/status    retained  online | offline (LWT)
muehle/hf/radio/cmd       not retained  band / mode / rx antenna / DVK / mic-profile / power-ceiling intent (bus → bridge)
```

The `site`, `station`, and `slot` values are configurable via `config.toml`.

**State is a single retained JSON document** (not per-field topics). Fields:
`ts`, `freq_hz` (Hz integer), `band` (derived), `mode` (canonical: `cw`/`usb`/`lsb`/`am`/`fm`/`data`),
`tx` (`rx`/`tx`), `tuning` (bool), `drive` (0–100), `device_online` (radio link liveness),
`dvk_status` (`idle`/`recording`/`preview`/`playback`/`disabled`), `dvk_id` (active DVK memory 1–12), `dvk_memories` (`[{id,name,duration_ms}]`, slot names from SmartSDR),
`mic_profile` (active mic profile name), `mic_profiles` (available mic profile names, sorted),
`split` (the TX slice is not slice A), `rx_freq_hz` + `rx_band` (slice A while split, omitted
otherwise), `cross_band` (split with slice A on another ham band than the TX slice),
`rx_input` (receive antenna of the slice being listened on, lowercased port: `ant1`/`ant2`/`rx_a`/`xvta`;
omitted until a slice has reported `rxant`),
`nb`/`nr` (bool) + `nb_level`/`nr_level` (0–100) of the same slice (each omitted while not known),
`rf_power_w`/`tune_power_w`/`max_power_level_w` (radio `transmit` settings, W),
`rf_power_limit_w` (enforced ceiling; absent = none). `drive` is always 0 on the
FLEX-8400: it never sends `radio drive=`.

**Split.** `/state` always follows the TX slice (that is where RF goes and what antenna-select
and ultrabridge tune for). Slice A — `index_letter=A`, what SmartSDR CAT and so the
logger call VFO A — is published alongside as the RX side while another slice holds `tx=1`
(`resolveRxSlice`; lowest index when no letter has been seen). `cross_band` is the operator-intent
warning (spot click retuned VFO A, VFO B still transmitting on the old band); `gen`/`unknown`
never count as a mismatch. One Warn per edge. Consumers warn, they do not block: cross-band is
legal and has legitimate uses (`../docs/known-issues.md`, "Split cross-band").
Exception, since 2026-11-16: if **slice A changes band** while split (spot click, `set_freq`,
VFO knob), the bridge collapses the split (`collapseSplit`: `slice set <A> tx=1`, then
`slice remove <split slice>`). `set_band` in split collapses first and changes the band on
slice A's pan. A band change of the TX slice keeps the split (warn only). Config
`[split] allow_cross_band = true` turns the collapse off. The accepted `tx=1` and `slice remove`
replies update the slice model (`applyAcceptedSliceCmd`). Confirmed live on the FLEX-8400 2026-11-16.

**flexbridge is read-only except for band changes, slice mode, receive antenna, noise blanker and noise reduction, DVK, mic profiles, the power setpoint, and the power ceiling.** `/cmd` carries
one-shot intent only (not retained — a stale command must not re-fire on restart):

- `set_band` + `value` (band label, e.g. `"20m"`) — native band-stacking; the radio restores
  the last-used frequency/mode for that band. `/state.band` stays derived from `freq_hz`.
- `set_mode` + `value` (`cw`/`usb`/`lsb` only) — `slice set <idx> mode=<MODE>` on the TX
  slice, else the active one; confirm on `/state.mode`. Not yet confirmed live on the
  FLEX-8400 (130dc0f).
- `set_freq` + `value` (integer Hz, 1.8–54 MHz) — `slice tune <idx> <MHz> autopan=1` on
  `rxInputSlice` (the TX slice, slice A in split); confirm on `/state.freq_hz` (`rx_freq_hz` in
  split). Used by chaseq-ui and logotter. The radio does **not** send the slice status of a tune
  back to the client that sent it, so the bridge applies an accepted `slice tune`/`slice set`
  (reply code 0) to its own slice model (`applyAcceptedSliceCmd`, as FlexLib does). Before
  this, the radio tuned but `/state` stayed on the old frequency (2026-11-14).
- `select_rx` + `value` (`ant1`/`ant2`/`rx_a`) — `slice set <idx> rxant=<PORT>` on the
  slice `rx_input` reports (the active slice; slice A in split, the slice the operator
  listens on). A port missing from that slice's reported `ant_list` is dropped. Confirm on
  `/state.rx_input`. Confirmed live on the FLEX-8400 2026-10-30.
- `set_nb` / `set_nr` + `value` (`on`/`off`/integer `0`..`100`) — on `rxInputSlice`. A level
  from 1 turns the function on at that level, `0` turns it off and keeps the radio's level.
  No toggle: the sender reads `/state`. `/cmd`-only, not in `expose`. Confirm on `/state.nb`,
  `nb_level`, `nr`, `nr_level`. Sender: logotter. Confirmed live on the FLEX-8400 2026-12-29.
- `dvk_play_<N>` / `dvk_play`+`value` / `dvk_stop` — DVK playback.
- `set_mic_profile` + `value` (profile name) — native `profile mic load`; confirm on
  `/state.mic_profile`.
- `set_rf_power_limit` + `value` (`"1"`..`"100"` W or `"off"`). The ceiling is accepted
  while the radio is offline. Confirm on `/state.rf_power_limit_w`. A **retained**
  copy is ignored, as for every `/cmd` (the subscription drops it). tx-guard is the only writer.
- `set_rf_power` + `value` (integer `"0"`..`"100"` W) — `transmit set rfpower=<n>`, clamped
  to an active ceiling before it is sent. Rejected out of range or not an integer. With the
  radio offline a logged no-op (not held). A retained copy is ignored. Confirm on
  `/state.rf_power_w`. Sender: logotter (opsotter), which never sends `set_rf_power_limit`.

The mic-profile **list** (`mic_profiles`) is a `/state`-only dynamic field — it is not in
`expose.fields` (the expose schema has no array type). It is populated from the radio's
reply to the one-shot `profile mic info` command (`profile mic list=A^B C^…` status frames;
queried once in the handshake) — not via `sub radio all` (profiles are not broadcast).
SmartSDR does **not** report an active mic profile (mic profiles are load-only presets with
no "current" pointer, unlike global profiles), so `mic_profile` is tracked client-side as
the name most recently loaded via `set_mic_profile` (best-effort); it is empty until the
first load via the bus. The `set_mic_profile` known-name guard drops unknown names only once
the list is populated (an empty list — before
the first `profile mic info` response — does not block).

It is not a general radio-control channel (no `set_drive`; `set_mode` takes
only `cw`/`usb`/`lsb`, and `mode` is not writable in `expose`; `select_rx` changes only the
receive antenna, never `txant`; `set_rf_power_limit` is a ceiling that can only lower output,
and `set_rf_power` is the one setpoint, always under that ceiling).
Panadapters are tracked via `sub pan all` and SmartSDR clients via `sub client all`.
`set_band` changes the band **only on a pan of one GUI client**: the one named by config
`band_target_station` (matched on `station=`, then `program=`), or — when that is empty —
the single client that owns pans. Within that client it prefers the pan of its TX slice,
then its active slice. Two or more GUI clients with no target configured, a target that is
not connected, or no pan open → logged Warn, no-op. It never falls back to another client's
pan: the bridge sees every client's pans, and a band change on the Maestro-C's pan made the
radio restore band-stack slices there, so the Maestro lost its slice (2026-10-22).

See `docs/radio2mqtt-schema.md` for the full on-the-wire contract.

---

## Key packages

| Package | Role |
|---|---|
| `internal/flexradio` | Protocol: discovery, TCP client, frame parser, status parsers, band lookup |
| `internal/bridge` | Radio events → MQTT: state tracking, `/state` heartbeat, expose/actions surface, `/cmd` dispatch (band, mode, DVK, mic profile) via the `Commander` interface, discovery payloads |
| `internal/ha` | Home Assistant discovery payload builders and topic helpers |
| `internal/rigctld` | Hamlib rigctld emulation server over `bridge.RigSnapshot`/`RigSetFreq`/`RigSetMode` |
| `internal/config` | TOML config, flags, `FLEXBRIDGE_*` env overrides |

---

## Configuration and secrets

Config is TOML (`/etc/flexbridge/config.toml` by default, or `-config <path>`). The MQTT
password is **not** in the TOML — it is loaded from an `EnvironmentFile` so it never
appears in the unit file or process command line:

```bash
# /etc/flexbridge/flexbridge.env  (0600, owned by flexbridge user)
FLEXBRIDGE_MQTT_PASSWORD=<password>
```

The systemd unit contains `EnvironmentFile=/etc/flexbridge/flexbridge.env`.

See `../docs/conventions/config-and-secrets.md` for the full convention.

---

## Deployment

Target: Raspberry Pi `scmino` (`192.168.1.178`, user `io`) since 2026-10-12; was `shari`.
The radio is reached over the LAN (TCP 4992, radio at `192.168.1.118`), so the bridge is
host-agnostic. Never run two instances: they share the MQTT client_id and kick each other off.

```bash
./deploy.sh              # cross-compile, ship, install as a hardened systemd service
```

See `../docs/conventions/deployment.md` for the general pattern and systemd
hardening requirements.

---

## Testing notes

Tests in `internal/flexradio/status_real_test.go` capture real FLEX-8400 firmware output
formats observed in production. These are regression guards for parser mismatches that
broke the live deployment — keep them faithful to actual firmware output.

---

## Station model and shared conventions

Shared documentation lives in `../docs/` (this component is a subdirectory of the stationa monorepo).

| Document | Path |
|---|---|
| Station integration model (three-plane MQTT contract) | `../docs/station-integration-model.md` |
| Config and secrets convention | `../docs/conventions/config-and-secrets.md` |
| Deployment convention | `../docs/conventions/deployment.md` |
| Canonical band/mode vocabulary | `../docs/conventions/band-mode-reference.md` |

This project must conform to those conventions. Component-specific schema lives in
`docs/radio2mqtt-schema.md` in this repo.
