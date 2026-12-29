# radio2mqtt MQTT Schema

Reference for the MQTT topics and payloads published by flexbridge. This is
the on-the-wire contract: what a subscriber sees, what every field means, and
what values to expect.

flexbridge implements the `radio` slot of the station integration model
(`station-integration-model.md`). The three planes are:

| Suffix | Retained | Direction | Purpose |
|---|---|---|---|
| `/meta` | yes | bridge → bus | birth certificate: identity + capabilities |
| `/state` | yes | bridge → bus | live radio state (JSON snapshot) |
| `/status` | yes | broker LWT | liveness: `online` / `offline` |
| `/cmd` | no | bus → bridge | intent: band changes (`set_band`) + slice mode (`set_mode`) + receive antenna (`select_rx`) + frequency (`set_freq`) + DVK playback + mic-profile load (`set_mic_profile`) + noise blanker (`set_nb`) + noise reduction (`set_nr`) + RF power setpoint (`set_rf_power`) + RF power ceiling (`set_rf_power_limit`) (one-shot, not retained) |

---

## Topic addressing

```
<site>/<station>/<slot>/<suffix>
```

Configured via `[mqtt]` in `config.toml`:

```toml
site     = "muehle"   # physical site
station  = "hf"       # transmitting entity
slot     = "radio"    # role (default: radio)
location = "bauwagen" # included in /meta; optional
```

Example for the default Mühle HF station:

```
muehle/hf/radio/meta
muehle/hf/radio/state
muehle/hf/radio/status
```

---

## `/status` — liveness

Plain string, retained, QoS 1. Written by the MQTT client, not the bridge.

| Value | When |
|---|---|
| `online` | published on every (re)connect |
| `offline` | broker Last Will on unclean disconnect. A clean shutdown publishes nothing (the MQTT `DISCONNECT` discards the will), so the retained `online` stays until the next connect |

---

## `/meta` — birth certificate

Retained JSON, published once per connect cycle (after handshake). A new
subscriber or a late-joiner gets this immediately without polling.

```json
{
  "schema": "1.0",
  "role": "radio",
  "device": {
    "model":    "FLEX-8400",
    "serial":   "1126-1213-8400-3564",
    "firmware": "3.8.19"
  },
  "link":     "ethernet",
  "location": "bauwagen",
  "capabilities": {
    "bands":     ["160m","80m","60m","40m","30m","20m","17m","15m","12m","10m","6m"],
    "modes":     ["cw","usb","lsb","am","fm","data"],
    "receivers": 1,
    "diversity": false,
    "amp_key":   true,
    "tune":      true,
    "bias_t":    false,
    "rx_inputs": ["ant1","ant2","rx_a"],
    "tx_outputs":["ant1","ant2"],
    "max_power_w": 100,
    "power_limit": "clamp"
  },
  "expose": {
    "device": {
      "name": "FlexRadio 8400",
      "model": "FLEX-8400",
      "manufacturer": "FlexRadio Systems",
      "sw_version": "3.8.19",
      "area": "bauwagen"
    },
    "fields": [
      { "key": "device_online", "name": "Device online", "type": "boolean" },
      { "key": "freq_hz", "name": "Frequency", "type": "number", "unit": "Hz", "class": "frequency", "state_class": "measurement" },
      { "key": "band",    "name": "Band",      "type": "enum", "options_ref": "bands", "writable": true,
        "command": { "action": "set_band", "value_key": "value", "value_type": "string" } },
      { "key": "mode",    "name": "Mode",      "type": "enum", "options_ref": "modes" },
      { "key": "drive",   "name": "Drive",     "type": "number", "unit": "%" },
      { "key": "tx",      "name": "Transmitting", "type": "boolean", "on": "tx", "off": "rx" },
      { "key": "tuning",  "name": "Tuning",    "type": "boolean" },
      { "key": "dvk_status", "name": "DVK Status", "type": "string" },
      { "key": "dvk_id",     "name": "DVK Memory", "type": "number" },
      { "key": "mic_profile", "name": "Mic Profile", "type": "string", "writable": true,
        "command": { "action": "set_mic_profile", "value_key": "value", "value_type": "string" } },
      { "key": "split",      "name": "Split",              "type": "boolean" },
      { "key": "rx_freq_hz", "name": "Split RX frequency", "type": "number", "unit": "Hz", "class": "frequency", "state_class": "measurement" },
      { "key": "rx_band",    "name": "Split RX band",      "type": "enum", "options_ref": "bands" },
      { "key": "cross_band", "name": "Split cross-band",   "type": "boolean" },
      { "key": "rx_input",   "name": "RX antenna",         "type": "enum", "options_ref": "rx_inputs", "writable": true,
        "command": { "action": "select_rx", "value_key": "value", "value_type": "string" } },
      { "key": "rf_power_w",       "name": "RF Power",       "type": "number", "unit": "W", "class": "power" },
      { "key": "rf_power_limit_w", "name": "RF Power Limit", "type": "number", "unit": "W", "class": "power" }
    ],
    "actions": [
      { "key": "dvk_play_1",  "name": "DVK Play 1",  "command": { "action": "dvk_play_1" } },
      { "key": "dvk_play_2",  "name": "DVK Play 2",  "command": { "action": "dvk_play_2" } },
      { "...": "dvk_play_3 .. dvk_play_12 (one action per memory, ids 1–12)" },
      { "key": "dvk_stop",    "name": "DVK Stop",    "command": { "action": "dvk_stop" } }
    ]
  }
}
```

### The `expose` block — consumer-neutral field surface

`expose` (integration model §3.1, Appendix C) is the **consumer-neutral** description of
this slot's observable field surface. It carries **no consumer vocabulary** — no
`device_class` strings, no Jinja templates, no `payload_on/off`. Consumers (the standalone
`hadiscovery` service for Home Assistant, and any future historian/dashboard/Prometheus
consumer) render their own representation from these neutral primitives.

In `expose`, flexbridge is **read-only for radio tuning state except `band` and `mic_profile`**, both
writable setpoints: `expose.fields[].band` carries `writable: true` with a `command` of
`{action:"set_band", value_key:"value", value_type:"string"}`, and `expose.fields[].mic_profile`
carries `writable: true` with a `command` of
`{action:"set_mic_profile", value_key:"value", value_type:"string"}`. A consumer renders
`band` as a select (enum) over `capabilities.bands`; selecting a band publishes
`{"action":"set_band","value":"<band>"}`. `/state.band` stays **derived from `freq_hz`** —
the `set_band` command triggers SmartSDR native band-stacking, the radio tunes to its own
persisted per-band frequency, and the bridge republishes that `freq_hz` with `band` derived
from it (the model's band/freq-can't-disagree invariant holds; the field is writable as an
input, not as a stored setpoint). `mic_profile` is a writable string setpoint: publishing
`{"action":"set_mic_profile","value":"<name>"}` loads that mic profile (SmartSDR native
`profile mic load`); the active profile is observed back on `/state.mic_profile`. The
**available** mic-profile list is dynamic, so it lives on `/state.mic_profiles` only — the
expose `fields` schema has no array type, so it is not declared in `expose.fields` (a
consumer reads it from `/state`; hadiscovery rendering of the dynamic list is future work).
`rx_input` is a writable enum setpoint over `capabilities.rx_inputs`: publishing
`{"action":"select_rx","value":"rx_a"}` switches the receive antenna of the slice being
listened on; the result is observed back on `/state.rx_input`.
`/cmd` also accepts `set_mode` (`cw`/`usb`/`lsb`, see below), but `mode` is not declared
writable in `expose`, so consumers render it read-only.
The other read-write surface is one-shot `actions` (buttons), not writable setpoint
fields: the **Digital Voice Keyer (DVK)** (each play action publishes `{"action":"dvk_play_N"}`
with no value, so a consumer (hadiscovery → HA button) needs no value injection).
The `band`/`mode` enum options are not inlined; they
resolve via `options_ref` against `capabilities.bands` / `capabilities.modes` above (single
source of truth). The `tx` boolean carries `on`/`off` because `/state` holds the strings
`"tx"`/`"rx"`, not a bool; `tuning` omits them because `/state` holds a real bool.

`rf_power_w` and `rf_power_limit_w` are deliberately **read-only** in `expose`: the ceiling
has exactly one writer (the `tx-guard` logic slot), and a writable number would be rendered
by hadiscovery as a retained HA write. For the same reason the `set_rf_power` setpoint is
`/cmd`-only and is not in `expose`.

`nb`, `nb_level`, `nr` and `nr_level` are on `/state` only, and `set_nb` and `set_nr` are on
`/cmd` only. They are not in `expose`, so `hadiscovery` makes no entities for them.

The HA-specific rendering (component choice, `value_template`, unit→`device_class` map,
availability, device block) lives in `hadiscovery`, not in this bridge.

### `/meta` field reference

| Field | Type | Notes |
|---|---|---|
| `schema` | string | Schema version (`"1.0"`) |
| `role` | string | Always `"radio"` |
| `device.model` | string | Radio model from `info` command |
| `device.serial` | string | Chassis serial |
| `device.firmware` | string | Firmware version; omitted if not reported |
| `link` | string | Always `"ethernet"` |
| `location` | string | From config; omitted if unset |
| `capabilities.bands` | string[] | Canonical band names this radio covers |
| `capabilities.modes` | string[] | Canonical modes this radio supports |
| `capabilities.receivers` | int | Number of independent receive paths |
| `capabilities.diversity` | bool | Diversity receive available |
| `capabilities.amp_key` | bool | Hardware amplifier key output present |
| `capabilities.tune` | bool | Internal or external tuner present |
| `capabilities.bias_t` | bool | Bias-T for masthead preamp |
| `capabilities.rx_inputs` | string[] | Named RX antenna inputs |
| `capabilities.tx_outputs` | string[] | Named TX antenna outputs |
| `capabilities.max_power_w` | int | Rated RF output (100 on the FLEX-8400); SmartSDR's 0–100 power scale maps to watts on it |
| `capabilities.power_limit` | string | How `set_rf_power_limit` is enforced: `clamp` \| `native` \| `both` (config `power_limit.mechanism`) |

---

## `/state` — live radio state

Retained JSON snapshot, QoS 1. Published on every state change, and republished every 5 s
while `device_online` is true (see "Publish trigger summary"). The document
is always complete — no partial updates — so a subscriber always holds a
consistent view.

`/state` represents the **active TX receiver**: the slice or VFO currently
selected for transmit (or the single active receiver on a single-receiver
radio). Downstream devices (PA, antenna switch) always read from this topic
regardless of how many internal receivers the radio has.

```json
{
  "ts":     "2026-07-06T12:34:56Z",
  "freq_hz": 14025000,
  "band":   "20m",
  "mode":   "cw",
  "tx":     "rx",
  "tuning": false,
  "drive":  40,
  "device_online": true,
  "dvk_status": "idle",
  "dvk_id": 0,
  "dvk_memories": [
    { "id": 1, "name": "CQ ET", "duration_ms": 2720 },
    { "id": 2, "name": "dl9et", "duration_ms": 2565 }
  ],
  "mic_profile": "Default ProSet HC6",
  "mic_profiles": ["Contest", "Default ProSet HC6", "Ragchew"],
  "split": true,
  "rx_freq_hz": 18100000,
  "rx_band": "17m",
  "cross_band": true,
  "rx_input": "ant1",
  "nb": true,
  "nb_level": 5,
  "nr": false,
  "nr_level": 20,
  "rf_power_w": 37,
  "tune_power_w": 10,
  "max_power_level_w": 100,
  "rf_power_limit_w": 40
}
```

### `/state` field reference

| Field | Type | Unit | Notes |
|---|---|---|---|
| `ts` | string | — | RFC 3339 UTC timestamp of this publish |
| `freq_hz` | integer | Hz | VFO frequency of the active receiver |
| `band` | string | — | Canonical band name derived from `freq_hz`; see band table |
| `mode` | string | — | Canonical mode; see mode table |
| `tx` | string | — | `"tx"` while transmitting, `"rx"` otherwise |
| `tuning` | bool | — | `true` while the TUNE carrier is keyed (`transmit tune=1`) or the ATU runs a tune cycle (`TUNE_IN_PROGRESS`) |
| `drive` | integer | % | Parsed from `radio drive=`, which the FLEX-8400 (fw v4.2.20) never sends — always 0 there. Use `rf_power_w` |
| `device_online` | bool | — | `true` while the radio TCP link is up; `false` on disconnect. `/status` is the MQTT/LWT bridge liveness, not the radio link |
| `dvk_status` | string | — | DVK operation: `idle` \| `recording` \| `preview` \| `playback` \| `disabled`. SmartSDR v4+; omitted when no DVK status has been reported. `disabled` means no SmartSDR+ license |
| `dvk_id` | integer | — | Active DVK memory id (1–12) while playing/recording/previewing; `0`/omitted when idle |
| `dvk_memories` | object[] | — | DVK memory library as named in SmartSDR, sorted by `id`: `{id, name, duration_ms}` per slot (`duration_ms` 0 = empty slot; unnamed slots carry the radio default `Recording N`). Populated from the `dvk added id=N name="…" duration=…` frames the radio sends in reply to `sub dvk all` (one per slot), updated on rename/re-record (`dvk id=N name=…`) and delete. `/state`-only (not in `expose.fields`); omitted until the radio reports it |
| `mic_profile` | string | — | Currently-loaded mic profile name (SmartSDR native mic profile). Best-effort: SmartSDR does not report an active mic profile, so the bridge tracks this client-side as the name most recently loaded via `set_mic_profile`; empty until the first load via the bus. Omitted when empty |
| `mic_profiles` | string[] | — | Available mic-profile names (sorted). Populated from the radio's reply to the one-shot `profile mic info` command (`profile mic list=A^B C^…` status frames; queried once in the handshake on connect). `/state`-only (not in `expose.fields`) |
| `split` | bool | — | `true` while a slice other than **slice A** carries the TX flag (SmartSDR split; CAT's "TX on VFO B"). `/state` proper keeps following the TX slice — that is where RF goes and what the antenna chain tunes for. Slice A is `index_letter=A`; before the radio has reported a letter the lowest slice index stands in |
| `rx_freq_hz` | integer | Hz | Slice A's (VFO A's) frequency while `split`; omitted otherwise |
| `rx_band` | string | — | Slice A's derived band while `split` (same table and hysteresis as `band`); omitted otherwise |
| `cross_band` | bool | — | `split` with slice A on a different ham band than the TX slice — the "clicked a 17 m spot while VFO B still transmits on 20 m" case. `gen`/`unknown`/empty on either side never count as a mismatch. An operator-intent **warning** (the RF chain follows the TX slice, so nothing is mistuned); cross-band operation is legal and has legitimate uses, so consumers warn and do not block (hf_console banner; m5stamp-hf-ctrl has an opt-in gate compiled out by default). Logged as one Warn per false→true edge |
| `rx_input` | string | — | Receive antenna of the slice being listened on — the slice `/state` follows, or slice A while `split` — from the slice's `rxant=`, lowercased: `ant1` \| `ant2` \| `rx_a` \| `xvta`. Changes made in SmartSDR republish `/state`. Omitted until a slice has reported `rxant` |
| `nb` | bool | — | Noise blanker of the slice that `rx_input` describes (slice A while `split`), from the slice's `nb=`. Omitted while the value is not known: before the radio reports it, and after a disconnect |
| `nb_level` | integer | 0–100 | Noise blanker level, from `nb_level=`. The level is independent of `nb`, so it is also published while `nb` is `false`. Omitted while not known |
| `nr` | bool | — | Noise reduction of the same slice, from `nr=`. Omitted while not known |
| `nr_level` | integer | 0–100 | Noise reduction level, from `nr_level=`. Same rules as `nb_level` |
| `rf_power_w` | integer | W | Transmit RF power setting (`transmit rfpower=`, 0–100 = W on the FLEX-8400). Omitted until the radio reports it (cleared on disconnect) |
| `tune_power_w` | integer | W | TUNE carrier power (`transmit tunepower=`). Omitted until reported |
| `max_power_level_w` | integer | W | Radio-side power ceiling (`transmit max_power_level=`). Omitted until reported |
| `rf_power_limit_w` | integer | W | The ceiling this bridge enforces (from `set_rf_power_limit`). **Absent = no ceiling.** Survives radio disconnects (published with `device_online:false` too) but not a bridge restart — tx-guard re-sends it |

### Mode values

All modes are normalized from firmware strings to the canonical vocabulary
before publishing. Adapters are responsible for this normalization; consumers
always see the canonical form.

| Canonical | Firmware strings mapped here |
|---|---|
| `cw` | `CW`, `CW-U`, `CW-L` |
| `usb` | `USB` |
| `lsb` | `LSB` |
| `am` | `AM`, `SAM` |
| `fm` | `FM`, `NFM`, `DFM` |
| `data` | `DIGU`, `DIGL`, `DATA-U`, `DATA-L`, `FDV`, `FDVU`, `FDVL`, `RTTY-U`, `RTTY-L`, `PKTUSB`, `PKTLSB`, `DSTR` |

A firmware mode with no mapping here (e.g. plain `RTTY`) normalizes to nothing: `mode` is
omitted from `/state`. Raw firmware strings are never published (`NormalizeMode` in
`internal/flexradio/status.go`).

### Band values

Derived from `freq_hz` at publish time. The table is the canonical one in
`../docs/conventions/band-mode-reference.md`, mirrored in `internal/flexradio/band.go`
(edges inclusive).

| Band | Low (Hz) | High (Hz) |
|---|---|---|
| `160m` | 1,800,000 | 2,000,000 |
| `80m` | 3,500,000 | 4,000,000 |
| `60m` | 5,351,500 | 5,366,500 |
| `40m` | 7,000,000 | 7,300,000 |
| `30m` | 10,100,000 | 10,150,000 |
| `20m` | 14,000,000 | 14,350,000 |
| `17m` | 18,068,000 | 18,168,000 |
| `15m` | 21,000,000 | 21,450,000 |
| `12m` | 24,890,000 | 24,990,000 |
| `10m` | 28,000,000 | 29,700,000 |
| `6m` | 50,000,000 | 54,000,000 |
| `2m` | 144,000,000 | 146,000,000 |
| `70cm` | 430,000,000 | 440,000,000 |
| `23cm` | 1,240,000,000 | 1,300,000,000 |
| `gen` | 1,800,000 | 30,000,000 (general HF, outside ham allocations) |
| `unknown` | — | anything else, or frequency zero |

An exit from a ham band into `gen` is held for up to 2 kHz past the band edge
(`BandEdgeHysteresisHz`), so VFO dither at an edge does not make `band` chatter.

---

## `/cmd` — band-change, slice-mode, DVK, mic-profile & power-ceiling intent

`/cmd` is **not retained** (QoS 1): all intents are one-shot triggers, and a stale
command must not re-fire on a bridge or broker restart (same rationale as the tuner
slot's `tune`). Payloads are JSON with the shared value-key convention — the argument
rides under `value`, never under a key named after the action.

Accepted actions:

| Action | `value` | Effect |
|---|---|---|
| `set_band` | `"<band>"` (e.g. `"20m"`) | **Native band-stacking.** Changes the band on the active slice's panadapter (`display pan s <handle> band=<wavelength>`, where the wavelength is the band number — `20m`→`20`, `160m`→`160`, `6m`→`6`) and the radio restores the last-used frequency/mode for that band. Only the FLEX-8400's regular bands (`160m`–`6m`) are supported; VHF/UHF XVTR bands and `gen`/`unknown` are rejected. Requires a panadapter of the target GUI client (config `band_target_station`, see below) to be open; otherwise, or when the target client is ambiguous, the command is a logged no-op. During split, the bridge first collapses the split (slice A takes TX, the split slice is removed) and changes the band on slice A's panadapter, unless `[split] allow_cross_band = true` |
| `set_freq` | `"<Hz>"` (integer, 1 800 000–54 000 000) | **Tune.** Sends `slice tune <idx> <MHz>` to the slice CAT calls VFO A (the TX slice, slice A while split) so a logger following CAT follows the tune. The caller sets the mode with `set_mode` (which targets the TX slice). Out-of-range or non-numeric values and no tracked slice are logged no-ops; confirm on `/state.freq_hz` (`rx_freq_hz` in split). The radio sends no slice status to the commanding client, so the bridge moves `/state` itself when the radio accepts the tune (reply code 0). A refused tune is a Warn with the radio's code |
| `set_mode` | `"cw"` / `"usb"` / `"lsb"` | **Slice mode.** Sends `slice set <idx> mode=<CW\|USB\|LSB>` to the slice `/state` reports (the TX slice, else the active one). Only these three are accepted; the caller picks the sideband (hf_console: LSB below 10 MHz, USB above). With no slice tracked the command is a logged no-op |
| `select_rx` | `"ant1"` / `"ant2"` / `"rx_a"` | **Receive antenna.** Sends `slice set <idx> rxant=<ANT1\|ANT2\|RX_A>` to the slice `rx_input` reports (the active slice; slice A while `split`). Receive path only — `txant` is never changed. A port missing from that slice's reported `ant_list` is dropped with a warn log; with no slice tracked the command is a logged no-op. Confirmed live on the FLEX-8400 (2026-10-30) |
| `set_nb` | `"on"` / `"off"` / `"0"`…`"100"` (integer) | **Noise blanker.** Acts on the slice that the operator hears, the same slice as `select_rx`. `"on"` sends `slice set <idx> nb=1` and `"off"` sends `nb=0`. Both keep the level that the radio stores. A level from 1 sends `slice set <idx> nb=1 nb_level=<n>`, so it also turns the function on. `"0"` turns the function off and does not change the level. Other values are rejected with a log line. With the radio offline or no slice tracked, the command is a logged no-op and is not held. A **retained** copy is ignored with a warning. There is no toggle value: the sender reads `/state.nb` and sends `"on"` or `"off"`. Confirm on `/state.nb` and `/state.nb_level`. Sender: logotter (command line in Entry). Confirmed live on the FLEX-8400 (2026-12-29) |
| `set_nr` | `"on"` / `"off"` / `"0"`…`"100"` (integer) | **Noise reduction.** Sends `nr=` and `nr_level=`. All rules of `set_nb` apply. Confirm on `/state.nr` and `/state.nr_level`. Sender: logotter |
| `dvk_play_<N>` | — | Play DVK memory N (1–12) and key the transmitter (SmartSDR keys TX automatically on `playback_start`; no separate `xmit` needed). The per-memory form is what the HA buttons use — no `value` to inject |
| `dvk_play` | `"N"` | Same, value form (for scripts / Node-RED) |
| `dvk_stop` | `"N"` | Stop memory N and unkey |
| `dvk_stop` | omitted | Stop the currently-active memory, resolved by the bridge from `/state.dvk_id` |
| `set_rf_power_limit` | `"1"`…`"100"` (W) \| `"off"` | **RF power ceiling** (sent by the `tx-guard` logic slot while the HF PA is live). Accepted while the radio is offline and held until changed (radio reconnects keep it; a bridge restart drops it until tx-guard re-sends). Enforced bridge-locally on every `transmit` status frame — see *RF power ceiling* below. `"off"` lifts the ceiling; the previous power is **not** restored. Other values (incl. `"0"`) are rejected. A **retained** `set_rf_power_limit` is ignored with a warning |
| `set_rf_power` | `"0"`…`"100"` (integer W) | **RF power setpoint.** Sends `transmit set rfpower=<n>`. On the FLEX-8400 this is the SmartSDR 0 to 100 power scale (`capabilities.max_power_w` 100). An active ceiling wins: a value above `rf_power_limit_w` is lowered to the ceiling before it is sent, see *RF power ceiling* below. With the radio offline the command is a logged no-op and is not held. A value outside 0 to 100 or not an integer is rejected with a log line. A **retained** `set_rf_power` is ignored with a warning. Confirm on `/state.rf_power_w`. Sender: logotter (Station panel), only while the radio state is live and the radio does not transmit |
| `set_mic_profile` | `"<name>"` | **Native mic-profile load.** Sends `profile mic load "<name>"` (SmartSDR's own mic profiles). The name is double-quoted on the wire, so it must not contain `"`/`\`/control characters (rejected as invalid). If `/state.mic_profiles` is populated and `name` is not in it, the command is dropped as a likely typo; an empty list does not block (the list is empty only before the first `profile mic info` response). The bridge then tracks the loaded name on `/state.mic_profile` client-side (SmartSDR reports no active mic profile) |

Examples:

```json
{"action":"set_band","value":"20m"}
{"action":"set_mode","value":"cw"}
{"action":"select_rx","value":"rx_a"}
{"action":"set_nb","value":"5"}
{"action":"set_nr","value":"off"}
{"action":"dvk_play_3"}
{"action":"dvk_play","value":"3"}
{"action":"dvk_stop"}
{"action":"dvk_stop","value":"3"}
{"action":"set_mic_profile","value":"Default ProSet HC6"}
{"action":"set_rf_power_limit","value":"40"}
{"action":"set_rf_power_limit","value":"off"}
{"action":"set_rf_power","value":"50"}
```

**No command-ack is published.** Consumers observe the result on `/state` —
`freq_hz`/`band`/`mode` for `set_band`, `mode` for `set_mode`, `rx_input` for `select_rx`,
`nb`/`nb_level` for `set_nb`, `nr`/`nr_level` for `set_nr`, `dvk_status`/`dvk_id` for DVK,
`mic_profile` for mic-profile load, `rf_power_w` for the power setpoint,
`rf_power_limit_w` (and `rf_power_w`) for the power ceiling — the stationa
fire-and-observe plane discipline: send intent, watch state.

### RF power ceiling

`set_rf_power_limit` is a **ceiling, not a setpoint**: the enforcer only lowers
output, it never raises it. The `tx-guard` logic slot (`muehle/hf/tx-guard`) is
the single writer. It caps the FLEX while the HF PA is live, so the
ACOM is not overdriven. Manual writes are reverted by its next re-assert.

The setpoint is a separate command, `set_rf_power`. The ceiling always wins over it.
The bridge clamps a setpoint above an active ceiling to the ceiling before it sends
`transmit set rfpower`. The radio thus never holds a value above the ceiling, not even
for the one status round trip that the enforcer needs to lower it. The enforcer stays
in force unchanged as the backstop: it also lowers a setpoint that raced a new, lower
ceiling. If no ceiling is known (after a bridge start, before tx-guard re-sends it) or
the ceiling is `"off"`, the setpoint goes to the radio as given. There is no `set_drive`.

The enforcer runs on its own goroutine. It wakes on every `transmit` status frame,
on a new ceiling, on a radio reconnect, and every 5 s. Identical commands are
spaced at least 1 s apart, and a Warn is logged after 3 unconfirmed attempts.
What it sends depends on `power_limit.mechanism`:

| Mechanism | While a ceiling L is set | After `"off"` |
|---|---|---|
| `clamp` (default) | `transmit set rfpower=L` / `tunepower=L` whenever the radio reports a value **above** L. A value not yet reported is never written | nothing |
| `native` | `transmit set max_power_level=L` whenever the radio's `max_power_level` differs from L (the bridge owns it) | `max_power_level=100` if reported below 100 |
| `both` | native + clamp | as native |

Until the first `set_rf_power_limit` after a bridge start, the ceiling is
*unknown* and the enforcer sends nothing. In particular, a persisted native
ceiling is not lifted on its own.

#### PA power rule

If `[power_limit] pa_operate_w` is above 0, the bridge sets the ceiling from the PA mode.
It reads the retained `/state` and `/status` of the `pa` slot of the same station. The
station uses `pa_operate_w = 60` with `mechanism = "native"`.

| PA | Ceiling | Radio (`native`) |
|---|---|---|
| `mode` is `operate` | `pa_operate_w` | `max_power_level=60` |
| `mode` is `standby`, `/status` is `online` and `device_online` is true | none | `max_power_level=100` |
| all other cases | the last ceiling stays | no change |

The rule does not write `rfpower` or `tunepower`. While the rule is on, the bridge owns the
ceiling and refuses `set_rf_power_limit` with a warning. The `tx-guard` slot does not exist
on the station.

### Band-stacking notes

- The band command goes to the **panadapter handle**, not the slice, and only to a pan of
  **one SmartSDR GUI client**. Several GUI clients can be connected at once (SmartSDR for
  Windows on the shack PC, the Maestro-C), each with its own pans and slices, and
  `sub pan all` / `sub slice all` show the bridge all of them. Changing the band on another
  client's pan makes the radio restore band-stack slices there, and that client loses its
  slice. The bridge therefore tracks clients from `sub client all` (handle →
  `program=`/`station=`) and the owner of each pan/slice from `client_handle=`, and picks
  the target like this:
  1. The client: config `band_target_station` matched case-insensitively on `station=`,
     else on `program=`. With no target configured, the single client that owns pans;
     two or more owners is ambiguous → logged Warn, no-op. A configured client that is not
     connected or owns no pan → logged Warn, no-op.
  2. Among that client's pans: the pan of its TX slice, else of its active slice (lowest
     index), else its lowest pan handle.

  There is never a fallback to another client's pan. Pans without `client_handle` (firmware
  that does not send it) are used only when there is exactly one pan. The band-transition
  hold is released only when the commanded pan reports the target band.
- The wire command (`display pan s <handle> band=<wavelength>`) and the
  wavelength-in-meters band-number form are from the SmartSDR TCPIP display-pan wiki
  and the FlexRadio community, confirmed live in 2026-08 (flexbridge then ran on shari)
  the same way the DVK commands were.

### DVK prerequisites and caveats

- **SmartSDR v4+ and a SmartSDR+ license** are required. Without the license the radio
  emits `dvk status=disabled`; `dvk_play` is refused.
- **Voice modes only** (`usb`, `lsb`, `am`, `fm`). The radio refuses DVK in `cw`/`data`.
  The bridge does not block the command in a non-voice mode (it stays dumb; the radio is
  authoritative) — it only debug-logs that the radio may refuse. Consumers should gate the
  UI on `/state.mode` if they want to prevent the attempt.
- **12 memories**, ids 1–12. Out-of-range ids are rejected by the bridge (logged, dropped).
- The `dvk` wire strings were originally third-party-confirmed (AetherSDR impl vs
  FLEX-8600 fw 4.2.18) and were confirmed against the live FLEX-8400 in 2026-08 (flexbridge
  then ran on shari). The
  official SmartSDR API wiki does not document the `dvk` command family.

### Mic-profile prerequisites and caveats

- flexbridge drives SmartSDR's **native** mic profiles (`profile mic load`), so the radio
  remains the single source of truth — it does not define its own preset/equalizer layer.
  Only `mic` profiles are tracked; `global`/`transmit` profiles are ignored. The load command
  (`profile mic load "<name>"`) is documented in the SmartSDR TCPIP profile wiki; the name is
  double-quoted and may contain spaces (e.g. `"Default ProSet HC6"`).
- **No save.** `profile mic save "<name>"` is obsolete on SmartSDR v4+ (the radio returns a
  malformed-reply error); profile creation/editing now uses a file-transfer mechanism that is
  out of scope for this bridge. So there is no `save_mic_profile` action — load only.
- **Profile list enumeration** is via the one-shot `profile mic info` command (undocumented
  in the SmartSDR wiki, but used by FlexLib and AetherSDR; confirmed live on a FLEX-8400,
  SmartSDR v4.2.20). The radio replies asynchronously with a `profile mic
  list=Default^Default FHM-1^…^RTTYDefault^` status frame — an authoritative full snapshot
  of the available mic profiles (caret-delimited; names may contain spaces; trailing
  caret). The bridge sends `profile mic info` in the handshake (best-effort, fire-and-
  forget like `sub dvk all`), so `/state.mic_profiles` populates on connect. There is no
  `sub profile` and no `profile list`; profiles do NOT arrive via `sub radio all`. The list is
  NOT re-queried after a load (the available set does not change on load); reconnect re-runs
  the handshake and re-populates it.
- **Active mic profile is not reported by the radio.** SmartSDR emits `profile <type>
  current=<name>` for `global` profiles but NOT for `mic` profiles (mic profiles are
  load-only presets with no "current" pointer, unlike global profiles). The bridge therefore
  tracks `/state.mic_profile` client-side as the name most recently loaded via
  `set_mic_profile` (best-effort: it assumes the load succeeded; the known-name typo guard
  makes a wrong load unlikely). A profile switched directly in the SmartSDR GUI will not be
  reflected. The `current=` frame is still honored defensively should a firmware revision
  emit it.

---

## Home Assistant auto-discovery

> **Two paths now exist (integration model §9).** The preferred path is the standalone
> `hadiscovery` consumer, which reads this bridge's `expose` block from `/meta` and renders
> HA discovery centrally. The legacy **embedded** discovery below is retained for
> reversibility but is **gated off** by `[mqtt] publish_ha_discovery = false` (the default).
> Set it `true` only to fall back during migration. Once `hadiscovery` is proven, the
> embedded discovery code will be deleted.
>
> The two paths use **different node IDs**: the embedded path uses `flexradio-<serial>`
> (below); `hadiscovery` uses `muehle-hf-radio` (the sanitized slot address). So switching
> from embedded to `hadiscovery` moves entities to a new device in HA — the old
> `flexradio-*` entities must be removed (clear their discovery topics) to avoid duplicates.

### Embedded discovery (legacy, gated, default off)

flexbridge publishes MQTT discovery payloads under `homeassistant/` (the
`discovery_prefix` in config). HA picks these up automatically; no manual
entity configuration is required.

Discovery node ID: `flexradio-<sanitized-serial>` (lower-cased, non-alphanumeric
characters replaced with `_`).

All entities read from the single `/state` topic using `value_template`.

| Entity | Component | Object ID | Template | Unit |
|---|---|---|---|---|
| Frequency | `sensor` | `frequency` | `{{ value_json.freq_hz }}` | Hz |
| Band | `sensor` | `band` | `{{ value_json.band }}` | — |
| Mode | `sensor` | `mode` | `{{ value_json.mode }}` | — |
| Drive | `sensor` | `drive` | `{{ value_json.drive }}` | % |
| Transmitting | `binary_sensor` | `transmitting` | `{{ value_json.tx }}` | payload on: `tx` / off: `rx` |
| Tuning | `binary_sensor` | `tuning` | `{{ value_json.tuning \| lower }}` | payload on: `true` / off: `false` |

Discovery config topics follow the pattern:

```
<discovery_prefix>/<component>/flexradio-<serial>/<object_id>/config
```

### Standalone discovery via `hadiscovery` (preferred)

With `publish_ha_discovery = false` (default), flexbridge publishes only the `expose`
block in `/meta`. The `hadiscovery` service subscribes to `muehle/+/+/meta`, reads
`expose`, and renders HA discovery under node ID `muehle-hf-radio`:

```
homeassistant/<component>/muehle-hf-radio/<object_id>/config
```

The entity set is the `expose.fields` above (device-online, transmitting and tuning
binary_sensors; frequency, mode, drive, DVK status/memory and mic-profile sensors — a
writable `string` renders read-only; `band` as a `select` that publishes `set_band`)
**and the one-shot action buttons** — 12 `dvk_play_N` buttons + a `dvk_stop`
button, rendered by `hadiscovery` from the neutral `expose.actions`.
flexbridge itself contains no HA knowledge. See `../hadiscovery/docs/discovery-mqtt-api.md`
for the mapping.

---

## Multi-receiver radios

A radio that declares `receivers > 1` additionally publishes per-receiver
state at:

```
<site>/<station>/<slot>/receiver/<N>/state
```

with the same JSON shape as `/state`. The top-level `/state` still represents
the active TX receiver; the per-receiver sub-topics are for logging and
monitoring consumers only. No core station component (PA, antenna switch)
binds to sub-receiver topics.

The FLEX-8400 with a single active slice declares `receivers: 1` and publishes
only `/state`. If multiple slices are configured in SmartSDR, the TX slice
(or the active slice if none is transmitting) drives `/state`. The one
exception to "only the TX slice" is split: while a slice other than slice A
holds the TX flag, slice A rides along in `/state` as `rx_freq_hz` / `rx_band`
(with `split` and `cross_band`, see the field reference) so a consumer can
see where the operator listens versus where the next key-up goes out.

Band change while split. If slice A changes band while the split slice
transmits on the old band (a logger spot click, `set_freq`, or the VFO knob),
the bridge collapses the split: it sends `slice set <A> tx=1`, then
`slice remove <split slice>`. Slice A is then the only slice, on the new band,
with the TX flag, and `/state` follows it (`split` = false). `set_band` during
split does the same collapse first and then changes the band on slice A's
panadapter. A band change of the TX slice itself (a deliberate cross-band
split, for example 60 m cross-band DX) keeps the split and only sets
`cross_band`. The configuration `[split] allow_cross_band = true` turns the
collapse off.

---

## Publish trigger summary

| Event | Topic updated |
|---|---|
| Connect / reconnect | `/meta` (incl. `expose`), `/status` (`online`); HA discovery only if `publish_ha_discovery = true` |
| Active/TX slice frequency or mode changes | `/state` |
| Split begins/ends, or slice A's frequency/band changes while split | `/state` (`split`, `rx_freq_hz`, `rx_band`, `cross_band`) |
| Interlock transitions TX ↔ RX | `/state` |
| ATU transitions into or out of Tuning | `/state` |
| Radio drive level changes | `/state` |
| Radio `tuning` flag changes | `/state` |
| DVK status changes (idle ↔ playback ↔ …) | `/state` (`dvk_status`, `dvk_id`) |
| Mic profile list (`profile mic list=` reply to `profile mic info`; queried on connect) | `/state` (`mic_profiles` list) |
| `/cmd` `set_band` received | radio band command sent; radio band-stacks → confirm on `/state` (`freq_hz`, `band`, `mode`) |
| `/cmd` DVK play/stop received | radio command sent; confirm on `/state` (`dvk_status`, `dvk_id`) |
| `/cmd` `set_mode` received | radio `slice set <idx> mode=` sent → confirm on `/state.mode` |
| Receive antenna of the listened-on slice changes (`rxant=`, from the bus or SmartSDR) | `/state` (`rx_input`) |
| `/cmd` `select_rx` received | radio `slice set <idx> rxant=` sent → confirm on `/state.rx_input` |
| Noise blanker or noise reduction of the listened-on slice changes (from the bus or SmartSDR) | `/state` (`nb`, `nb_level`, `nr`, `nr_level`) |
| `/cmd` `set_nb` or `set_nr` received | radio `slice set <idx> nb=` or `nr=` sent, with the level if given → confirm on `/state` after the radio accepts the command |
| `/cmd` `set_mic_profile` received | radio `profile mic load` sent; bridge tracks `/state.mic_profile` client-side (radio reports no active mic profile) |
| Every 5 s while `device_online` is true | `/state` (unchanged snapshot; `StateHeartbeat`) |
| Radio link lost | `/state` once with `device_online: false`; the heartbeat pauses until the next handshake |
| Radio `transmit` rfpower/tunepower/max_power_level changes | `/state` (`rf_power_w`, `tune_power_w`, `max_power_level_w`); the enforcer re-checks the ceiling |
| `/cmd` `set_rf_power` received | radio `transmit set rfpower=` sent (clamped to an active ceiling) → confirm on `/state.rf_power_w` |
| `/cmd` `set_rf_power_limit` received (changed or not) | `/state` (`rf_power_limit_w`); the enforcer clamps the radio if needed |
| PA mode changes (`hf/pa` `/state`, with `pa_operate_w` above 0) | `/state` (`rf_power_limit_w`), then `max_power_level_w` after the radio accepts the command |
| Disconnect / crash | `/status` → `offline` (broker LWT) |

Event-driven `/state` publishes are change-gated: an event that changes no field produces
no publish. The 5 s heartbeat is the exception: it republishes the current snapshot while
the radio link is up, so consumers that key liveness or recovery on message recency
(antenna-select's recovery, for example) do not starve on a quiet band.
