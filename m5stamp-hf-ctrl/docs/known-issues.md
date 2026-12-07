# Salvage: m5stamp-relay-controller.md
> Extracted from PRD/03-components/m5stamp-relay-controller.md (2026-09-03) before PRD deletion. Prose is verbatim PRD text unless marked.

## [decision] The pa-arm slot is removed (2026-12-07)

The firmware no longer publishes `muehle/hf/pa-arm`. Relay 1 was never wired
to the PA or to a TX-inhibit line, so the "arm relay" did nothing. The arm, the
arm permit (`set_enabled`) and the interlock gates (`src/arm.h`) came from a
design rule in the first integration-model draft (2026-07-06). Nobody checked
that rule against the hardware. The firmware now publishes only
`muehle/hf/switch`. Relays 1 and 2 stay de-energized. The PLC subscribes
nothing but its own `hf/switch/cmd`. Front-panel button A has no function.
The arm-only defects (D1, D2, D3, D4, D7, D10, D11), the connect-edge race and
the arm-gate decision were deleted with the code. Their history is in git.

## [defect] D5 / R6.1 / O4 — JSON-boolean `value` silently applied as "off" (FIXED 2026-10-06, src/main.cpp parseBoolish; the pa-arm part is gone with the slot, the fix still guards `set_pa` / `set_trx`)

The `value` field is carried as a **JSON string**; booleans ride as the strings
`"true"`/`"false"`. The implementation extracts `value` with a string-typed
default (`doc["value"] | ""`). A sender that publishes a JSON boolean
(`"value": true`) gets an empty string. For pa-arm `set_enabled` that
**silently sets `enabled=false` and disarms the PA**. The `/meta` `expose`
block even declares `value_type:"boolean"`, which invites exactly this bug.

A re-implementation MUST NOT reproduce the silent disarm. It MUST either
(a) accept JSON booleans and the strings `"true"`/`"false"` interchangeably, or
(b) reject any non-string `value` **loudly** (publish an error or log; never
silently apply the safe-side-but-wrong interpretation of a mistyped
authorization grant). Whichever option is chosen, a command
`{"action":"set_enabled","value":true}` (JSON boolean) MUST never set the
authorization to `false` without any indication.

Code-check 2026-09-03: still open — `parseCmd()` at
`m5stamp-hf-ctrl/src/main.cpp:92` (`value = doc["value"] | ""`), applied at
`main.cpp:144` (`enabled = (value == "true")`).

## [defect] D6 / O11 — No MQTT reconnect backoff (FIXED IN CODE 2026-09-18, FLASHED 2026-10-03)

The reference tries reconnect every loop pass (~every 50 ms, no backoff —
~20 tries/s per client) indefinitely. A re-implementation must use bounded
backoff; the backoff parameters are an open choice.

Code-check 2026-09-03: still open — `SlotMqtt::loop()` in
`m5stamp-hf-ctrl/src/mqtt_slot.h:44-54` calls `connect()` on every disconnected
loop pass. (Its comment says "Handles reconnect with a backoff" — no backoff
exists; the comment is drift.)

Code-check 2026-09-18: fixed in source — `SlotMqtt::loop()` now rate-limits
attempts to one per `MQTT_RECONNECT_BACKOFF_MS` (1 s) across BOTH slots (shared
cooldown), and the dial itself is bounded: `BoundedConnectClient` shrinks the
ESP32 TCP SYN wait 3000 ms → `MQTT_CONNECT_TIMEOUT_MS` (150 ms) and
`setSocketTimeout(1)` shrinks PubSubClient's 15 s CONNACK wait to 1 s. Worst
single-pass stall drops from ~6 s (two unbounded TCP waits) / ~18 s (CONNACK
case) to ~1.15 s; the observed ~16 s arm drop vs the ~10 s R3.1 bound becomes
~11.2 s worst case. Residual: PubSubClient's CONNACK floor is 1 s (whole-second
granularity), so the strict ≤200 ms loop-period reading of R3.1 would need an
async MQTT client — deliberate non-goal here. **Not yet flashed**: the field
PLC runs pre-OTA firmware; first flash of this build must be physical USB.

Update 2026-10-23: flashed — PLC #1 was USB-flashed 2026-10-03 with current
firmware (bounded reconnect, OTA, 4 KB buffer 0d13e0b) and has taken OTA builds
since (447ebf4, 2026-10-12, see 5a7f4a8).

## [defect] D8 / O5 — Retained replay reverts outage-time button toggles (STILL OPEN)

A front-panel button press while disconnected still toggles the physical
relay, but the controller skips the `/cmd` echo. The retained intent on the
broker is therefore STALE. On reconnect the broker's retained-command replay
**overwrites the local change** (the relay reverts to the pre-outage intent).
A re-implementation must decide explicitly: keep this behavior, or reconcile
local and retained intent (for example republish the new intent on reconnect
before applying the replay).

Code-check 2026-09-03: still open — `publishSwitchCmd()` returns early when
disconnected (`main.cpp:262-263`), and `onConnect()` re-subscribes `/cmd`
(`mqtt_slot.h:95-103`), so the replay lands.

## [decision] O7 — The electrical contract is OUTSIDE the repository

The physical wiring exists only in the shack, not in the repo or docs. That
wiring includes the remote-on line polarity and the contact ratings of relays
3 and 4. A re-implementation must get the wiring from the site.

Update 2026-12-07: relay 1 (the former "arm relay") is not connected to the PA
or to any TX-inhibit line. The pa-arm slot was removed for that reason (see the
first entry).

## [decision] O8 — Deployed PLC's broker is unverified; field unit is pre-OTA (RESOLVED 2026-10-03)

The repo's checked-in `secrets.h` / `secrets.example.h` now point at
`192.168.1.139` (the shack-local broker migration, committed 2026-08-29), but
the deployed PLC's actual broker is whatever its flashed firmware says. Note
the constraint that makes on-site confirmation mandatory: the PLC in the field
runs **pre-OTA firmware** (no mDNS, no network-update listener), so it cannot
be repointed or updated over the network at all — the first firmware update
must be a physical USB flash. Verify what the live PLC connects to before
trusting it on the new broker topology.

Update 2026-10-23: resolved — PLC #1 was USB-flashed 2026-10-03 and is
OTA-capable since (`deploy.sh ota`, host `m5stamp-plc-1.local`). It moved to
the scmino station broker `192.168.1.178` (2b1fe5e; `src/secrets.example.h`),
the first client there. shari (`.139`) runs no
broker.

## [decision] O9 / O10 — Two documented deviations from station convention

- `ts` form: this component publishes `ts` as **PLC uptime in milliseconds** —
  a monotonic freshness marker, NOT wall-clock time (the controller has no
  RTC). The station model gives RFC 3339 UTC strings for `/state.ts`.
  Consumers already treat this component's `ts` as a freshness marker only.
  Decide whether the rebuilt component keeps uptime ms (documented deviation)
  or moves to RFC 3339 (needs an RTC or NTP on the embedded node).
- Publish QoS: the reference publishes state/meta at QoS 0 (retained); the
  station convention is QoS 1. Retention, not the QoS level, is what makes
  self-heal work (the LWT is QoS 1 retained). Pick one and conform.

## [decision] O12 — PLC #2 / `muehle/uhf/pol-ctrl` is attributed but nonexistent (CLOSED 2026-09-13)

The station slot table attributes the slot `muehle/uhf/pol-ctrl` (X-Quad UHF
antenna polarization relay control, "PLC #2") to this component's project.
The repository holds **no PLC #2 firmware**: no second build environment, no
pol-ctrl code, no `uhf/` topics anywhere in the source (only the
`m5stamp-plc1` / `m5stamp-plc1-ota` environments exist in
`m5stamp-hf-ctrl/platformio.ini`). This is a documented gap, not a component.
Either the slot-table entry is aspirational, or the firmware lives elsewhere.
Any re-implementation must treat `muehle/uhf/pol-ctrl` as **not covered** and
raise it as its own scope decision.

Code-check 2026-09-03: still a gap — no `pol-ctrl`/`uhf` source in the repo.

Update 2026-10-23: closed — PLC #2 firmware is its own component,
`m5stamp-pol-ctrl/` (ESPHome, since 5fe6432, 2026-09-13), and the root slot
table attributes `muehle/uhf/pol-ctrl` to it. This project covers PLC #1 only.

## [decision] O14 — Ultrabeam switch-port conflict (inherited, station-wide)

Station docs say the Ultrabeam is on antenna-switch **port 3**;
`antennaselect` config and the console say **port 4**. The on-site port map
needs confirmation before any wiring-dependent reconstruction. (This firmware
no longer reads the antenna switch.)

Code-check 2026-09-03: still conflicting — root `CLAUDE.md` says
`ant/ultrabeam` (port 3) while
`antennaselect/config.example.toml:27` says `port4 = "ultrabeam"`.

Update 2026-10-23: unchanged — port 4 as seeded (`antennaselect/config.example.toml:32`,
`antennaselect/deploy.sh`); on-site confirmation open.

## [requirement] Behavioral contract points stated nowhere else

Normative items from the PRD not covered by the live integration model,
conventions, or the component's MQTT-API doc:

- **No bus-level PSU guard** (R4.9): the controller does not subscribe to
  `muehle/power/psu-13v8`. The dependency on that supply is purely electrical:
  the controller boots from it, so its loss kills the controller and opens
  every relay.
- **Cold boot opens all four relays as the FIRST act** (R5.1): write all
  relays de-energized before any network activity (PA/TRX remote-on off,
  relays 1 and 2 unused).
- **Front-panel buttons** (R5.6, amended 2026-12-07): buttons B/C toggle PA/TRX
  remote-on (relays 3/4). Button A has no function. Both are debounced to at
  most one action per 150 ms and work with WiFi down.
- **Silent drop of unknown commands** (R6.2): unknown actions or unparseable
  JSON on `/cmd` are dropped — no reply, no error topic, never a crash.
- **No MQTT echo** (R6.3): commands received over MQTT are never echoed back
  to `/cmd`; only front-panel button presses produce an echo (of the intent,
  so the retained intent and local state stay consistent while connected). The
  last external commander owns the retained `/cmd` content.
- **Reconnect sequence is bus-observable contract** (R8.1): on (re)connect, in
  this exact order — (1) publish retained `online` to the slot's `/status`;
  (2) subscribe the slot's `/cmd` (broker replays the retained command, and it
  is re-applied); (3) re-publish retained `/meta` and `/state`.
- **Update procedure contract** (R8.6): the device reboots into the update;
  the new firmware cold-boots all relays open; the switch relays' commanded
  state stays lost until the broker's retained `/cmd` replays on reconnect;
  downstream consumers see the slot's LWT fire `offline` during the reboot.
- **No persisted state** (R8.4): the controller persists no state across
  reboots — it rebuilds everything from retained MQTT messages plus safe
  defaults; there is no flash/NVRAM state.
- **WiFi radio configured for reliability over power savings** (R7.2): the
  device is mains/13.8 V powered, not battery.

## [unique] Reference-implementation library lineage (non-normative)

Why the embedded stack looks the way it does (any stack satisfying the
behavioral contract is conformant; this records the reasoning):

- Arduino C++ / PlatformIO (platform `espressif32`, board
  `esp32-s3-devkitc-1`, C++17) for the M5 Stamp PLC (StamPLC K141: ESP32-S3 +
  AW9523B I2C GPIO expander at address 0x59 — 4 relay outputs, 8 unused
  digital inputs). Flashing via PlatformIO `esptool` (USB, 921600 baud) or
  `espota` (network), wrapped by `deploy.sh usb|ota`. A 115200-baud serial
  link exists for development and exception decoding only — no runtime serial
  protocol.
- `PubSubClient ^2.8`: its **one-will-per-client limitation** is the reason for
  the one-connection-per-slot pattern (two connections while the PLC also
  published pa-arm, one since 2026-12-07); its
  256-byte default buffer is the reason for the 1024-byte buffer (the retained
  `/meta` with its `expose` block exceeds smaller defaults). Now 4096 bytes
  (`src/config.h`). PubSubClient silently drops larger inbound messages.
- `ArduinoJson ^7.0`: its `doc["value"] | ""` string-extraction default is the
  mechanism behind the JSON-boolean defect (D5 above).
- `M5StamPLC ^1.0` is the relay hardware seam (thin HAL in `relay.h`);
  `M5Unified ^0.2` provides LCD/buttons.
- Clean session: the shared docs' blanket "clean session = no" claim does not
  match this component — self-healing here relies entirely on retained
  messages (retained-command replay), not session state, so either session
  mode is acceptable provided the retained-command replay on reconnect holds.
