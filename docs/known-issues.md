# Station-wide known issues, decisions, and safety gaps

> Salvaged from the PRD folder (2026-09-03) just before PRD deletion. Prose is verbatim
> PRD text unless marked. Each section names its PRD source in the heading. Per-component
> known issues live in `<project>/docs/known-issues.md`; this file holds the cross-cutting
> register: ops gaps, safety gaps, and station-wide decisions a rebuild or future session
> must not silently re-open.

# 05-deployment-ops.md
> Extracted from PRD (2026-09-03) before PRD deletion. Prose is verbatim PRD text unless marked.

## [defect] UHF rotator auto-heal gives up permanently after one failed reopen (PRD §5.3 row 9)

> **Moot (2026-10-10):** `pelcobridge2` and the `muehle/uhf/rotator` slot were retired
> (not in use) and the component was removed from the repo. Kept as a record only.
> The defect was never fixed before retirement: at `53ee93c^` `onReadErr` still
> returned after one failed `reopen()`; `reopenCooldown` only throttles the retry.

Symptom: UHF rotator link dead after adapter re-enumeration. No auto-recovery.
Cause: Auto-heal retries once after a 2 s cooldown, then gives up permanently on a failed reopen.
Remedy / required behavior: Manual: the TUI's manual reopen key (always works). A reconstruction must retry indefinitely at a 2 s reopen cooldown (the current auto-heal interval).

Code-check verdict (2026-09-03): **still open** — `pelcobridge2/internal/control/engine.go` `onReadErr` (lines 220–240): on a failed `reopen()` it only records the error and returns; no reader generation is running afterwards, so no further read error can re-trigger healing, and no background timer retries. Only the manual ctrl+r `ReopenIntent` path recovers. The PRD remedy (indefinite retry at the 2 s cooldown) is the required fix.

## [defect] hf_console: initial-connect failure swallowed, no retry; publishes silently dropped (PRD §5.3 row 10)

Symptom: Console (tablet) shows offline forever after booting before the broker was up. Taps do nothing.
Cause: The code swallows the initial-connect failure with no retry loop. It silently drops publishes made while disconnected.
Remedy: restart the app after the broker is reachable. A reconstruction must add an app-level connect retry and surface dropped commands.

Code-check verdict (2026-09-03): **still open** — `hf_console/lib/main.dart` lines 86–95: `await _connect(...)` is wrapped in `catch (_) { // offline start is allowed ... }` with no retry; `hf_console/lib/mqtt/mqtt_service.dart` line 81: `publish` returns silently when `connectionStatus.state != connected`. (`autoReconnect = true` only covers a connection lost *after* it was established.)

Code-check verdict (2026-10-23): **retry fixed 2026-09-10** (4640ab0). `MqttService._connectFresh` never throws. A failed connect, initial or later, schedules a fresh-client retry with 5 to 60 s backoff (`_scheduleRetry`). A pong watchdog and app-lifecycle resume handling were also added. Still partly open: `publish()` returns false while the link is down, but no caller checks the result. Controls are disabled only while `store.linkUp` is false, and the faults bar then shows the generic row "mqtt: link down — all data stale, commands not delivered". A command that races a link drop is still lost without per-command notice.

## [defect] hf-mqtt-capture rotation null-writer panic on disk-full / permission loss (PRD §5.3 row 11, §4.2)

Symptom: Bus recorder crashes on hour rollover under disk-full / permission loss.
Cause: Rotation closes the old file before opening the new. A null-writer panic results.
Remedy: Open-before-close fixes the defect. Check host disk space in the checks.

PRD context: the rotation path closes the old file **before** it opens the new one. If the open fails (disk full, permission loss), the writer dereferences a null writer and crashes. A reconstruction must open the new file before it releases the old one.

Code-check verdict (2026-09-03): **still open** — `hf-mqtt-capture/cmd/hf-mqtt-capture/main.go` lines 152–176: `rotateIfNeeded` flushes and closes the old file, sets `w.file = nil; w.bw = nil`, then attempts to open the new one and returns the error on failure, leaving `bw` nil; `writeLog` (line 134–150) logs "rotate failed" to stderr and *continues* to `fmt.Fprintf(w.bw, ...)` → nil-pointer panic on the next message.

## [defect] First key-up after an auto-ground can go "into the short" (PRD §5.3 row 13)

Symptom: First key-up (key-up = starting a transmission) after an auto-ground goes "into the short".
Cause: Reconciler re-activation can race the switch settling after a ground event.
Remedy: Recorded live gap. After any grounded→selected transition, the operator must confirm the switch reports `settled` before transmitting. A reconstruction must close the race.

Code-check verdict (2026-09-03): **still open** — `antennaselect/internal/mqtt/client.go` line 261 copies the switch's `settled` field into the reconcile input (`SwitchSettled`), but `antennaselect/internal/reconcile/reconcile.go` never reads it: re-activation is not gated on the switch having settled.

Update (2026-10-23): since aaceb17 (2026-10-06) the PA side of this race is mitigated by the PLC #1 arm interlock (`m5stamp-hf-ctrl/src/arm.h`; details in the idle-grounding entry below). The reconciler gap above is unchanged.

Update (2026-11-27): 75auto transmitted into the grounded switch twice (2026-11-26 13:25:15 and 2026-11-27 07:54:00 local). Both were the first FT8 transmission of a new 75auto session. The switch was idle-grounded, and the transmission itself was the first activity that antenna-select saw, so it selected the port in the same second. 75auto already published a `station_hold` on `muehle/hf/auto-op`, but the live `[idle].hold_slots` held only `recorder`. Fix: `hold_slots = ["recorder", "auto-op"]` (live config and the `deploy.sh` default), so a 75auto session ungrounds the antenna when it starts and suspends idle grounding while it runs. Second fix: 75auto refuses and halts TX while antenna-select targets `off` or the switch is not settled on the target (75auto `[antenna]` gate). Manual WSJT-X operation without 75auto stays open: only a TX inhibit on the radio closes it.

## [defect] Hard-coded browser WebSocket endpoint (PRD §3.1, recorded deviation)

The browser client ignores the configured broker host. It connects to a hard-coded `ws://192.168.1.139:8091/mqtt`. This deviates from the no-hard-coded-host-addresses rule. A reconstruction must make the endpoint configurable, or must record the deviation in the same explicit way.

Code-check verdict (2026-09-03): **still open** — `hf_console/lib/mqtt/client_factory_web.dart` line 10: `const _wsUri = 'ws://192.168.1.139:8091/mqtt';`.

Code-check verdict (2026-10-02): **fixed** — `client_factory_web.dart` derives the endpoint from the page origin (`Uri.base`, ws/wss by scheme); the web channel moved from shari to scmino with no client change.

## [decision] Capture retention granularity and capture-filter width (PRD §4.2 / §6.7)

Retention: on rotation, delete whole date-directories older than `retention_hours` (default 72). **Documented consequence (actual behavior, not the idealized claim)**: cleanup granularity is whole days. With the default, the tool keeps between **72 and 96 hours** of logs. A reconstruction can fix the granularity, but tooling must not assume hour-precision deletion.

Decision needed: keep the day-directory scheme so ops tooling matches, or fix it to true hourly. Do not promise hour-precision deletion either way. Also decide whether to widen the default capture filter to include the UHF subtree (the tool records none of it now — default subscription is `muehle/hf/#` only). (Note 2026-10-23: the default `muehle/hf/#` also excludes the site-level `muehle/power/#` subtree: `power/psu-13v8`, `power/antennas` and `power/shack-pc-mains` (Shelly plugs) and `power/shack-pc` (winpc-power-bridge). A widened filter would need to cover both the `uhf` and `power` subtrees. The capture config takes one `station` (filter `<site>/<station>/#`), so capturing exactly `hf`, `uhf` and `power` needs a code change; `station = "+"` (filter `muehle/+/#`) would capture every subtree without one, untested.)

Code-check verdict (2026-09-03): **still open** — `hf-mqtt-capture/cmd/hf-mqtt-capture/main.go` `cleanupOldLogs` (lines 178–196) deletes whole date directories only, matching the day-granular behavior; default filter remains `muehle/hf/#`.

## [decision] Ultrabeam antenna-switch port: 3 or 4 (PRD §6.2) — resolved 2026-11-30: port 4

Repo-root documentation and the integration model say the Ultrabeam beam is on antenna-switch port 3 (fan dipole port 6, dummy load port 1). The deployed reconciler seed config *and* the console's antenna map say port 4. A third conflicting claim exists inside the integration model itself: its passive-resource list says the fan dipole is on port 2. The authoritative artifact — the live config on the Raspberry Pi — stayed unreadable while the PRD was written. Port numbers are per-site configuration. Never hard-code them. The deployed on-device config plus physical inspection is the only resolution path.

Code-check verdict (2026-09-03): **still unresolved** — the conflict persists in-tree: repo docs/CLAUDE.md say port 3; `antennaselect/config.example.toml` (`port4 = "ultrabeam"`) and `hf_console/lib/store/wiring.dart` (`'port4': 'Ultrabeam'`) say port 4. Only reading the live config on shari + physical inspection settles it. The hf_console station schematic (`hf_console/lib/ui/widgets/station_schematic.dart`, `schematicPorts`) draws the Ultrabeam on port 4 too; a test ties it to `antennaMap`, so fixing `wiring.dart` moves the drawing with it. Correction 2026-10-23: `schematicPorts` is a separate hard-coded list. Its test checks only that its port keys equal `antennaMap`'s keys, so a fix to `wiring.dart` fails that test until `schematicPorts` is edited; the labels are not cross-checked.

Update 2026-10-23: the docs now follow the seed config. Root `CLAUDE.md`, `README.md` and `docs/station-integration-model.md` §7.1 (`wiring_map` and **Passive resources**) say Ultrabeam port 4 as seeded, fan dipole port 6 and dummy load port 1, and on-site confirmation is still open. The port-3 and fan-dipole-port-2 claims above are history. Port 3 is still in the antennaselect reconcile test fixtures and the stationportal inventory note only. Resolved 2026-11-30: a 40 m vertical is now on port 3, so the Ultrabeam is on port 4. The antennaselect config, deploy seed and tests, the portal inventory and hf_console say `port3` = vertical, `port4` = Ultrabeam, `port6` = fan dipole. antenna-select moved from shari to scmino on 2026-10-12, so the on-device config to read is now `/etc/antenna-select/config.toml` on scmino.

## [decision] Split cross-band: warn, do not block (2026-10-26)

Observed: working split on 20 m (slice A RX, slice B TX), a spot click in the logger retunes
VFO A = slice A to 17 m; slice B keeps the TX flag on 20 m. The operator listens on 17 m and
the next key-up goes out on 20 m. flexbridge publishes the **TX slice**, so antenna-select,
ultrabridge, the ACOM and the pa-arm all follow 20 m: the RF chain is self-consistent, nothing
is mistuned. The hazard is operator intent (calling the 17 m station on 20 m, possibly on top
of someone), not RF into the wrong antenna.

Legitimacy: cross-band HF operation is legal in DL and under IARU/ITU rules — each emission
only has to lie inside an allocation for the licence class; nothing requires RX and TX on the
same band. Legitimate uses exist: 60 m cross-band DX (DL is 15 W EIRP on 60 m, the partner
answers on 40 m; the PA on 40 m is legal), the historical one-sided-allocation cross-band
tests, and SmartSDR's second-slice-on-another-band monitoring while running. In contests a
cross-band QSO never counts, so there it is always an error.

Decision: **warn only by default.** flexbridge publishes `split` (TX slice ≠ slice A, the
CAT/logger notion of VFO A/B, `index_letter=A` with lowest-index fallback), `rx_freq_hz` /
`rx_band` (slice A while split) and `cross_band` (split across two ham bands; `gen`/`unknown`
never count). hf_console shows a full-width amber strip on every page while the radio is live
and `cross_band` is true, and `SPLIT` on the TRX pill. m5stamp-hf-ctrl carries a READINESS
gate `split cross-band` behind `SPLIT_CROSS_BAND_GATE` (`config.h`), **compiled out in the
deployed build**; set it to 1 and reflash for contest operation. The reference slice is A (not
the active slice) so the monitoring workflow — TX stays on slice A, slice B browses another
band — never trips it.

Amended 2026-11-16: a **band change of slice A while split** is no longer warn-only. The
operator asked for this. flexbridge collapses the split: slice A takes the TX flag on the new
band and the split slice is removed (`slice set <A> tx=1`, `slice remove <B>`). This covers a
logger spot click, `set_freq`, the VFO knob, and `set_band` (which collapses first and then
changes the band on slice A's panadapter). A band change of the TX slice keeps the split and
only warns, so the 60 m cross-band DX setup (tune the TX slice to 40 m) still works. flexbridge
`[split] allow_cross_band = true` turns the collapse off. Confirmed live on the FLEX-8400
2026-11-16 (the radio accepts `slice remove` from the bridge's non-GUI client).

## [decision] `device_online` publication form: explicit vs omitted-when-true (PRD §6.3)

The integration model says the field is "omitted when true". The deployed bridges publish `device_online: true` explicitly. Consumers must treat both forms as the same (absence = true) — that consumer rule is normative. A reconstruction must pick a producer convention (PRD recommendation: mandate the explicit boolean for all device slots, and update the model).

Code-check verdict (2026-09-03): **half-resolved in code, model doc still open** — producers now publish the explicit boolean (e.g. `flexbridge/internal/bridge/bridge.go` line 92: "device_online is always present (true/false)"); `docs/station-integration-model.md` still defines it as optional. Remaining action: update the model text to mandate the explicit boolean.

## [decision] Host-liveness nodes are model-only, nothing publishes them (PRD §6.8)

`muehle/host/shari` (fields `online`, `temp_c`, `load`) and `muehle/host/shack-pc` (field `online`) are reserved as host-liveness nodes in the bus model, but **no component in the current repo publishes them** — they are model-only. Decide: add a host-liveness publisher, or remove the nodes from the model.

Code-check verdict (2026-09-03): **still open** — repo-wide search for `muehle/host` hits only documentation files (docs, PRD, sas mockups), no code.

Update 2026-10-23: the model (§7.3) now names the shack-PC node `muehle/host/bwpc` (was `muehle/host/shack-pc`) and also reserves `muehle/host/scmino` (state `online`). Nothing publishes any `muehle/host/*` node yet.

## [decision] PLC #2 firmware (`muehle/uhf/pol-ctrl`) does not exist (PRD §6.9)

The X-Quad polarization slot is attributed to the m5stamp project, but no PLC #2 firmware exists in the repo. Treat the slot as unimplemented, not as a component to deploy. Decide: add it or formally descope it.

Code-check verdict (2026-09-03): **still open** — `m5stamp-hf-ctrl/src/` implements only the two `hf/` slots (`hf/switch`, `hf/pa-arm`); no `uhf/pol-ctrl` slot anywhere.

Update (2026-09-13, sat-ops plan U10/U11): **still open — no longer a descope question, now a flash-and-verify question.** The firmware exists as a component: `m5stamp-pol-ctrl` (ESPHome config implementing the full `uhf/pol-ctrl` four-plane — authoritative wire contract in `m5stamp-pol-ctrl/docs/m5stamp-pol-ctrl-mqtt-api.md`), and the Tier-2 console surface (`hf_console` X-Quad polarization panel, `set_pol` retained steady-state publishing, unit-tested). Both halves are built and unit-tested; neither is live. The controller is NOT deployed — PLC #2 runs pre-OTA field firmware, so the first flash must be physical USB (same constraint as PLC #1), a bench step not yet done. **Closure requires exactly:** (a) the physical USB flash of PLC #2 with `m5stamp-pol-ctrl`, and (b) a live `set_pol` → `/state` verification — the AE4 bench acceptance checklist in `m5stamp-pol-ctrl/docs/m5stamp-pol-ctrl-mqtt-api.md` §9 (boot honesty, interlock scope-verified, retained-cmd self-heal, loud invalid-value rejection, web auth) run on the real device. Do not close this entry on code review alone.

## [decision] Reconciler-offline operator indication (PRD §6.14)

antennaselect is a coordination single point of failure: when it dies, all soft bindings stop together (band-follow, tuner-follow, PA-follow, antenna selection) and retained state goes stale. The supervisor restarts it automatically, but no component shows "reconciler offline" to the operator meanwhile. Decide: add an explicit operator indication, or accept the stale-retained-state window.

Code-check verdict (2026-09-03, updated 2026-10-23): **partially mitigated in the console only** — `hf_console/lib/ui/widgets/antenna_panel.dart` falls back to a manual-operation header when the `antenna-select` slot is offline (`managed = selectOnline && mode != null`). The faults bar lists the slot as "bridge down" (it is in `expectedSlots`). Since 2026-10-19 the station schematic also shows the slot's liveness. There is still no bus-level or bridge-level "reconciler offline" indication.

# 06-safety.md
> Extracted from PRD (2026-09-03) before PRD deletion. Prose is verbatim PRD text unless marked.

## [defect] Arm relay freezes during WiFi outage

From PRD §2.3 (and repeated in §7.2): "the main loop now early-returns before re-evaluating `armed` when WiFi is down. The relay *freezes* in its last position for the outage duration — a contract violation of \"any failure drops the relay\". The arm evaluation must run regardless of link state. The safe direction drops the arm. Never hold the arm."

Code-check verdict: FIXED 2026-10-06 (aaceb17 on main, flashed to PLC #1 by 2026-10-12; `src/arm.h`) — the arm is recomputed every loop pass with or without a link, and WiFi loss / pa-arm disconnect resets every input to closed, so the relay opens on that pass. Previously: `m5stamp-hf-ctrl/src/main.cpp` loop step 3 early-returned while `WiFi.status() != WL_CONNECTED`, so `recomputeArm` never runs during an outage (relay holds last position). Also tracked by the m5stamp PRD extractor; treat as duplicate there, keep one copy.

## [defect] Silent disarm on a JSON-boolean /cmd value

From PRD §2.3: "the parser extracts `/cmd` values as JSON strings. A sender publishing `\"value\": true` — a JSON boolean — yields the empty string. For `set_enabled` that **silently disarms**. The command parser must either accept JSON booleans or reject the command loudly. Silent disarm on a well-formed-looking payload is a defect."

Code-check verdict: FIXED 2026-10-06 (aaceb17 on main, flashed to PLC #1 by 2026-10-12; `src/main.cpp` `parseBoolish`) — `parseBoolish` accepts a JSON bool or "true"/"false" (case-insensitive); anything else leaves the permit unchanged and sets `/state.cmd_error`. Previously: `parseCmd` did `value = doc["value"] | \"\"` with no type check, and `handlePaArmCmd` does `enabled = (value == \"true\")`; a JSON boolean `true` yields a non-`"true"` string, i.e. disarm.

## [defect] antenna_ready input has no staleness bound

From PRD §2.3: "the antenna-switch input has no freshness window, so a stale \"ready\" stays ready forever. The ant-switch slot's LWT is not used here either. The arm can therefore close on data from a dead slot whose retained state shows a selected antenna. The antenna-ready input must carry a freshness bound and/or the `/status` liveness layer."

Code-check verdict: FIXED 2026-10-06 (aaceb17 on main, flashed to PLC #1 by 2026-10-12; `src/arm.h`) — the ant-switch `/status` LWT is subscribed and ANDed in (two-layer liveness; the producer is change-only, so no age window), `settled` is honoured, and inputs reset on every reconnect. Previously: `main.cpp` read `antennaReady = (sel != "" && sel != "off")` from the ant-switch snapshot with no freshness timestamp and no `/status` subscription on the ant-switch slot; only the radio input is freshness-gated.

## [defect] Missing `tuning` field defaults fail-open

From PRD §2.2/REQ-S13: "One input defaults the other way: a missing `tuning` field counts as `false` (not tuning), the permissive side. This is a known fail-open gap: a radio state snapshot without the `tuning` key lets the arm close during a real tune cycle."

From PRD §8 item 16: "Either default the missing field to `true` (fail closed — a deliberate contract change against the deployed firmware) or keep the deployed default and document the fail-open risk."

Code-check verdict: FIXED 2026-10-06 (aaceb17 on main, flashed to PLC #1 by 2026-10-12; `src/arm.h`) — missing `tuning` now defaults to true (fail closed). Previously: `radioTuning = doc["tuning"] | false;` (absent key → false → permissive).

## [decision] Ultrabeam and fan-dipole switch ports: the repo contradicts itself

From PRD §7.3/§8 item 1: "The repo disagrees with itself on which physical switch port carries the Ultrabeam beam. The integration model, root docs, and the arbitrator's tests say **port 3**. The arbitrator's example config and deploy seed — and the console's antenna map — say **port 4**. The live on-device config on the deployment host is authoritative, but it stayed **unreadable** while the authors wrote this PRD. Port 1 (dummy load) is consistent everywhere. The fan dipole's port is itself contested (6 or 2 — the integration model's passive-resource list says port 2). Safety consequence: the wiring map is pure configuration and must never appear in code. The port truth must get on-device confirmation before commissioning. A wrong map sends RF to the wrong antenna. The hardware exclusivity (REQ-S17) and arm chain still hold. But the band policy and band-follow can then tune the wrong antenna."

Code-check verdict: STILL OPEN (on site). As of 130dc0f, `docs/station-integration-model.md` said `ant/ultrabeam` (port 3), `ant/fan-dipole` (port 2); root `CLAUDE.md` said port 3 and fan-dipole **port 6**; `antennaselect/config.example.toml` and `antennaselect/deploy.sh` seed say `port4 = "ultrabeam"`; `hf_console/lib/store/wiring.dart` maps `'port4': 'Ultrabeam'`. On-device confirmation on scmino (`/etc/antenna-select/config.toml`) is still the missing truth. antenna-select moved from shari on 2026-10-12. The repo does not record whether the live file was copied from shari or re-seeded with the deploy.sh `port4` seed.

Update 2026-10-23: the PLC #1 firmware also hard-codes `ULTRABEAM_PORT "port4"` (`m5stamp-hf-ctrl/src/config.h:109`, aaceb17, 2026-10-06). The arm's Ultrabeam gates (retracted, commanded, moving, not tuned, settling, offline) apply only while the switch reports port4, so a port-3 truth would silently disable them, and changing it needs a reflash. Its comment says the live antennaselect wiring map targets port4 on 17m, which is bus evidence for the live config but not proof of the physical wiring. In hf_console, `antenna_panel.dart` (`_ports`) and the station schematic (`schematicPorts`) also hard-code port4. `stationportal/internal/inventory/inventory.toml` says port 3.

Update 2026-10-23: the docs now follow the seed config. Root `CLAUDE.md`, `README.md` and `docs/station-integration-model.md` §7.1 (`wiring_map` and **Passive resources**) say Ultrabeam port 4 as seeded, fan dipole port 6 and dummy load port 1, and on-site confirmation is still open. The port-3 and fan-dipole-port-2 claims above are history. Port 3 is still in the antennaselect reconcile test fixtures and the stationportal inventory note only. Resolved 2026-11-30: a 40 m vertical is now on port 3, so the Ultrabeam is on port 4. The antennaselect config, deploy seed and tests, the portal inventory and hf_console say `port3` = vertical, `port4` = Ultrabeam, `port6` = fan dipole.

## [decision] `60m` in the arm band allow-list

From PRD §2.2/§8 item 17: "the PLC firmware's `SAFE_BANDS` list contains 11 bands including `60m`. The ACOM 1200S covers 10 bands and has no `60m` filter (`set_band` on the PA bridge accepts the same 10). Either drop `60m` from `band_safe`, or check on hardware and document why `60m` operation with the PA is safe. Until resolved, the arm can close on a band the PA does not cover."

Code-check verdict: DECIDED 2026-10-06 — `60m` removed from `SAFE_BANDS` (15 W EIRP allocation, no ACOM 60m band); the band is now derived from `freq_hz`. Previously: `SAFE_BANDS[]` = `160m, 80m, 60m, 40m, 30m, 20m, 17m, 15m, 12m, 10m, 6m` (11 entries, `60m` present).

## [decision] Arm evaluation during a link outage — deliberate contract change needed

From PRD §8 item 4: "current code freezes the relay (§7.2). The recommendation is compute the arm condition always — drop is the safe direction. This is a deliberate contract change. A reimplementation must make it explicitly." **DECIDED 2026-10-06: compute always; drop on link loss** (`src/arm.h`). Related §8 item 3: the error reason for heartbeat staleness ("radio feed stale" is the shipped string. Both related sub-questions were decided 2026-10-06 (aaceb17, `src/arm.h`). The arm ANDs the ant-switch `/status` LWT with its state; the producer is change-only, so there is no age window. An offline or never-seen ant-switch is a readiness gate that reports the fault "antenna switch offline" in `/state.error` (see `m5stamp-hf-ctrl/docs/m5stamp-hf-ctrl-mqtt-api.md` §4)).

## [requirement] REQ-S6 — handler isolation (messaging-plane robustness)

From PRD §1.4: "An incoming-message handler must never block — in particular it must never synchronously publish and wait for broker acknowledgment on the receive/dispatch path. Handlers must only parse and enqueue work onto a bounded queue drained by a single worker. On overflow the work is **dropped**, never blocking. *Rationale*: in the reference stack, handlers run inline on the MQTT client's dispatch thread. A handler that blocks or publishes synchronously deadlocks the whole client. This deadlocked the station's discovery consumer live, and the antenna arbitrator had the same latent pattern." (Companion REQ-S2 plane discipline: "Consumers must treat every safety-relevant state published on the bus as *advisory mirror only*. Commands are fire-and-observe. Consumers react to `/state`, never to intent.")

## [requirement] REQ-S7 — prompt shutdown (messaging-plane robustness)

From PRD §1.4: "A shutdown signal (SIGTERM-class) must interrupt every blocking wait — *especially* a broker connect at startup during a broker outage. An implementation must not rely on the supervisor's kill-timeout to end a hung connect. *Rationale*: the reference MQTT library's connect call blocks ignoring cancellation. A SIGTERM during a broker outage hung a deployed bridge until the service manager SIGKILLed it." (Companion REQ-S3: "Consumers must never trust retained bus state as fresh for safety purposes… apply the two-layer liveness rule before they act on any state.")

## [requirement] REQ-S11a — local front-panel toggles vs retained-cmd replay

From PRD §2.1: "The front-panel buttons B and C of the PLC directly toggle the PA and TRX remote-on relays. They work with WiFi down. A local toggle made during an MQTT outage is silently reverted on reconnect, because the broker replays the retained `/cmd` intent. A rebuild must reproduce this revert behavior or must consciously change it (for example, re-publish the local intent after the replay). Either way, the rebuild must document the choice. The arm relay stays outside this: no button can force it (REQ-S11)." (REQ-S11 companion: "The arm relay must not be commandable… no arm, disarm, or force action… no local override: no physical control on the device can force it closed.")

Code-check verdict: behavior confirmed as still current — `main.cpp` `handleButtons()` runs before the WiFi gate ("so the front-panel buttons work even when WiFi/MQTT are down"), and the retained `/cmd` replay on reconnect re-applies the broker intent.

## [requirement] REQ-S12 — firmware update de-energizes the arm before reboot

From PRD §2.1: "A firmware update must de-energize the arm relay before rebooting. The device then cold-boots with all relays open (REQ-S9) and re-converges from retained MQTT state."

Code-check verdict: implemented in current firmware — `ArduinoOTA.onStart` in `m5stamp-hf-ctrl/src/main.cpp` does `relaySet(RELAY_PA_ARM, false)` (commented best-effort) before the update reboot.

---

Items from PRD §2.3/§7.2 checked and **dropped as fixed** (not salvaged): "silent arm drop on heartbeat timeout" — the firmware now publishes `"radio feed stale"` in `currentPaArmError`, and flexbridge now republishes `/state` on a heartbeat cadence while the radio link is live (`flexbridge/internal/bridge/bridge.go` + tests). Note (updated 2026-10-23): PLC #1 is no longer on pre-OTA firmware. It was reflashed by 2026-10-03 (scmino broker in `MQTT_HOST`, 4 KB buffer) and has been updated over the air since then (`deploy.sh ota`). The 447ebf4 build was flashed 2026-10-12 (5a7f4a8). Check the running build in `/meta` `device.firmware`. The stale-feed error is now the arm.h hazard "radio feed stale", published in `muehle/hf/pa-arm/state.error`. `currentPaArmError` was removed in aaceb17.

# 00-system-overview.md + 02-interface-spec.md + 07-priorities-milestones.md
> Extracted from PRD (2026-09-03) before PRD deletion. Prose is verbatim PRD text unless marked.

## [defect] Clean-shutdown `/status` offline self-publish compliance

From PRD 00 §4.6:

> **Two-layer liveness, and checks must cover both.** A slot is "alive" only if BOTH
> checks hold. (a) Its `/status` topic says `online`. It carries the bridge process
> liveness as the plain string `online`/`offline`, maintained through MQTT
> last-will. (b) Its `/state` document's `device_online` boolean — the hardware
> behind the bridge — is true. Consumers acting on retained state must check both
> first. Keying on `/status` alone caused real failures (§6). The contract: on a clean
> shutdown, a component must publish retained `offline` to its own `/status` itself.
> The last-will covers only an abnormal disconnect. Known defect: the flexbridge,
> acom1200s, tgxl, shelly, and wrc bridges omit that self-publish today. A stopped
> service can then leave a retained `online` on the bus. The powerseq, antennaselect,
> hadiscovery, and ultrabridge components do publish `offline` on a clean shutdown.
> Consumers must not trust `/status` alone for anything safety-relevant.

From PRD 02 §5.3 (actual behavior, not the ideal):

> On a **clean** process shutdown (SIGTERM, service stop), the broker does **not**
> fire the LWT. The retained `/status` therefore stays `"online"` indefinitely after
> a stopped service. … For bridges that quiesce with the will suppressed, **the
> retained `online` outlives the process**. (Reference note: the radio bridge
> disconnects within ~500 ms on clean shutdown and its LWT does not fire —
> retained `online` persists.)

Code-check verdict (2026-09-03): **still open.** flexbridge, acom1200s-pa-bridge,
tgxl-tuner-bridge, shelly-power-bridge, and wrc-rotator-bridge have no `offline`
self-publish in their shutdown path (their `internal/mqtt` layers do not publish
`"offline"` to `/status`; `shared/mqtt` provides none either). The compliant set is
unchanged: powerseq (`internal/mqtt/client.go` Close publishes offline),
antennaselect (`internal/mqtt/client.go` Close), hadiscovery (`internal/mqtt/client.go`
Close), ultrabridge (`internal/mqtt/client.go` Close).

Update 2026-10-23: still open for flexbridge, acom1200s-pa-bridge, tgxl-tuner-bridge,
shelly-power-bridge and wrc-rotator-bridge, and also (at the time) for logger-spot-bridge (`hf/spots`, since removed;
station-log took over its feed), which set only the will and then disconnected cleanly. These components now publish a
retained `offline` on a clean exit: spid-ercm-rotator-bridge, icom9700-radio-bridge,
oscarwatch-sattrack-bridge, beamsteer, antmode and winpc-power-bridge, in addition to
powerseq, antennaselect, hadiscovery and ultrabridge.

## [defect] Idle-grounding recovery gaps (first key-up after ground)

From PRD 00 §6:

> **First key-up after grounding can hit the short.** Recovery from auto-grounding is
> fragile: re-activation can race. A transmit can begin before the antenna switch has
> settled on the new port. The cold-switch ordering contract (§4.1) and the switch's
> `settled` state exist to close this. Three more documented gaps sit in the same
> recovery chain. (a) The reconciler defers antenna changes during transmit, and that
> deferral has no timeout. A frozen transmit state then freezes the whole arbitration
> ladder, including the idle grounding, until the radio bridge reconnects. (b) On a
> reconciler restart, the idle clock starts at the restart time, and retained-state
> replay resets it. A restart during a transmit re-arms the 30-minute ground timer.
> (c) While the radio link is down, the idle rule overrides an operator hold, and no
> manual re-arm path exists. Only a radio state change counts as activity today.
> Intended fixes: give the deferral a timeout, make a restart not reset the idle
> clock, and decide whether an operator command counts as operator presence.

From PRD 02 §7.3 item 7 (live-observed 2026-08-28):

> (a) the first key-up after grounding transmits into the grounded switch (re-arm is
> itself a TX, so the reconciler defers the select). (b) change-only publishing
> starves recovery (ties to #6). (c) there is no non-TX re-arm path (an operator at
> the desk who never touches the VFO cannot un-ground). (d) a reconciler restart
> always re-arms ACTIVE and resets the 30-minute clock. The auto-ground itself works
> live. The fix directions (operator-presence re-arm, TX-deferral timeout,
> restart-stable idle state) are **new design**, not contract.

Code-check verdict (2026-09-03): **largely still open.** Gap (b) is partially
resolved by the fix direction chosen: the radio bridge now republishes `/state`
every 5 s (flexbridge `StateHeartbeat`), so a quiet band no longer starves
recovery. The reconciler now treats an operator hold as presence ("a hold marks
presence; a release does not", `antennaselect/internal/reconcile/reconcile.go`),
which is part of (c). Still open: the TX deferral has **no timeout**
(`DeferredForTX` in `reconcile.go`, re-resolved only on the next input change), and
the idle clock is still in-process, so a reconciler restart re-arms the 30-minute
timer on the retained-state replay. First key-up after ground remains a live race.

Update 2026-10-23: since a8a508b (2026-10-10) the retained-state replay no longer counts
as activity. Since 41b44b6 and 55f8146 (2026-10-19), neither does a radio link drop and
reconnect or a SmartSDR client connect. The idle clock is still not persisted: a restart starts the station active
with a fresh 30-minute window from process start. The TX deferral still has no timeout.

Update 2026-10-23: since aaceb17 (2026-10-06) the PA half of the first key-up race is mitigated by the
PLC #1 arm interlock (`m5stamp-hf-ctrl/src/arm.h`). `antenna grounded` and `antenna
switching` are hazard gates that open the arm relay at once, and `antenna not converged`
is a readiness gate. The ACOM therefore cannot be armed into a grounded or moving
switch. Still open: reconciler re-activation is not gated on `settled` (`SwitchSettled`
is never read), and a barefoot key-up from the FLEX can still go into the grounded
switch.

## [decision] Antenna-switch wiring: two contested ports (requires on-device confirmation)

From PRD 02 §7.1 (the richer variant; 00 §7.1 agrees):

> Two port numbers in the wiring map are **not knowable from the repository**. The
> Ultrabeam's switch port (3 or 4) and the fan-dipole's switch port (6 or 2) are both
> contested facts.
>
> **Ultrabeam — `port3` or `port4`:**
> - **Evidence for `port3`:** the repo-root project instructions and the
>   station-integration model's wiring map list the Ultrabeam on switch port 3.
>   The antennaselect unit tests assert `port3`.
> - **Evidence for `port4`:** `antennaselect/config.example.toml`, the antennaselect
>   `deploy.sh` **seed** (what a fresh device can get), and the operator console's
>   antenna port map all say `port4`.
>
> **Fan-dipole — `port6` or `port2`:**
> - **Evidence for `port6`:** the repo-root project instructions, the
>   station-integration model's wiring map, `antennaselect/config.example.toml`, and
>   the operator console's antenna port map all say `port6` (80/40 m fan dipole).
> - **Evidence for `port2`:** the station-integration model's own passive-resource
>   list says "fan-dipole … (port 2)". This contradicts the model's wiring map in
>   the same document.
>
> **Uncontested:** `port1` is the dummy load in every source. No source documents
> anything wired to `port5`. The operator console nevertheless renders `port5` as a
> selectable position and publishes `{"select":"port5"}` when an operator picks it.
>
> **The live truth** lives in `/etc/antenna-select/config.toml` on shari (seeded as
> `port4`/`port6`, possibly hand-edited since) and is **not readable from the
> workstation** (0600, on-device).
>
> Both variants of each port are plausible wiring. **Any re-implementation MUST treat
> the wiring map as pure configuration, and MUST confirm both contested ports on the
> device before deploying**. If the wiring is wrong, the band policy routes 20 m–6 m
> transmissions into the wrong antenna, or into an unwired port (an open/short).
> The console then displays a wrong label. Getting a port wrong does not affect the
> bus contract — the `selected`/`select` values are port keys either way.

Status 2026-09-03: **still unresolved.** The contradiction persists in the live
docs — `docs/station-integration-model.md`: the §7.1 `muehle/hf/antenna-select` block's
`wiring_map` (`port3: ultrabeam, port6: fan-dipole`; line 646 at 130dc0f) vs the §7.1
**Passive resources** line (fan-dipole port 2; line 697). The repo
sources still split the same way: `antennaselect/config.example.toml` and the
`deploy.sh` seed say `port4 = "ultrabeam"` with `# port2, port3, port5 unused for
now`; the reconciler unit tests assert `port3`; the console wiring
(`hf_console/lib/store/wiring.dart`) uses the port-4 variant.

Update 2026-10-23: antenna-select moved from shari to scmino on 2026-10-12, so the
on-device config is now `/etc/antenna-select/config.toml` on scmino (see the "Ultrabeam
and fan-dipole switch ports" entry above).

Update 2026-10-23: the docs now follow the seed config. Root `CLAUDE.md`, `README.md` and `docs/station-integration-model.md` §7.1 (`wiring_map` and **Passive resources**) say Ultrabeam port 4 as seeded, fan dipole port 6 and dummy load port 1, and on-site confirmation is still open. The port-3 and fan-dipole-port-2 claims above are history. Port 3 is still in the antennaselect reconcile test fixtures and the stationportal inventory note only. Resolved 2026-11-30: a 40 m vertical is now on port 3, so the Ultrabeam is on port 4. The antennaselect config, deploy seed and tests, the portal inventory and hf_console say `port3` = vertical, `port4` = Ultrabeam, `port6` = fan dipole.

## [decision] `/cmd` value-key exception policy (reproduce or migrate)

From PRD 00 §7 item 4:

> The universal `/cmd` shape is `{"action":"<name>","value":"<string>"}` (arguments
> ALWAYS under `value`, as strings, booleans as `"true"`/`"false"`). Two documented
> exceptions exist in the field. The antenna controller's frequency command uses an
> integer `freq_hz` key, declared by its `expose` descriptor. Several console-driven
> payloads (`{"select":…}`, `{"request":…}`, rotator `{"action":"set_az","az":…}`,
> tuner's real-boolean `set_inline`) deviate. Open decision: reproduce the deployed
> byte shapes exactly (deployed bridges parse them as-is), or clean them up with a
> coordinated migration.

Status 2026-09-03: unresolved. Deployed code still parses the deviating shapes; the
live docs state the `value` convention but no doc resolves the exception policy.

Update 2026-10-23: still unresolved. One extension since: `hf/rotator` `set_az` keeps its
`az` key and can also carry `"override":"maintenance"` for the antenna-mode maintenance
nudge (PR #24, wrc-rotator-bridge `cmdPayload.Override`), a second argument outside
`value`. The `ts` key on `hf/ant-mode` commands is not a deviation: it is the one-shot
`/cmd` timestamp that model §8 rule 3 recommends.

## [decision] Pelco-P addressing assumption (bench check before any P-mode use)

From PRD 00 §7 item 10:

> **Pelco-P addressing assumption.** The bench assumed that the UHF head uses the
> same address byte in both serial protocols. If it is actually zero-indexed under
> Pelco-P, the head silently ignores every P frame. This assumption has no bench
> confirmation. The rotator console does not use Pelco-P framing since 2026-08-29,
> so this question has no effect on the present component. A re-introduction of
> P-mode framing must first check the addressing on the bench.

Status 2026-09-03: still unconfirmed; harmless while the console stays on Pelco-D,
but load-bearing if P framing is ever reintroduced.

Status 2026-10-10: moot — `pelcobridge2` (the UHF pan/tilt rotator console) was
retired (not in use) and removed from the repo. Still applies to any future Pelco
component.

## [unique] Ham-radio glossary (plain-language definitions)

From PRD 02 §0.1. Candidate home: appendix of `docs/conventions/band-mode-reference.md`.

- **Amateur radio ("ham") station**: a licensed, non-commercial radio installation, here
  the "Mühle" station. Its parts are a transceiver, a power amplifier, an antenna
  tuner, antennas, and the machinery to route and point them.
- **HF / UHF**: high frequency (roughly 3–30 MHz, long-distance "shortwave" bands) and
  ultra-high frequency (roughly 300 MHz–3 GHz). The station has one HF chain and one
  VHF/UHF satellite station (`uhf/`): the IC-9700 radio (receive-only bridge), SPID azimuth
  and GS-500 elevation rotators, X-Quad polarization switching, and the OscarWatch
  satellite tracker. (Updated 2026-10-23; the PRD's single UHF rotator, pelcobridge2, was
  retired 2026-10-10.)
- **Transceiver (TRX, "the radio")**: a combined radio transmitter and receiver — here a
  FLEX-8400. "TX" = transmitting, "RX" = receiving.
- **PA (power amplifier)**: a device that boosts the transceiver's output to high power —
  here an ACOM 1200S, up to 1200 W.
- **ATU / antenna tuner**: an impedance-matching network placed in the feed line ("in
  line") or bypassed. Needed when an antenna is not resonant on the operating band —
  here a Tuner Genius XL.
- **SWR (standing-wave ratio)**: a measure of feed-line impedance match. 1.0 is perfect,
  ≥ 3.0 is dangerous (reflected power heats the PA).
- **Rotator**: a motor that turns a mast-mounted directional antenna. Azimuth (az) is the
  horizontal pointing angle in degrees.
- **Ultrabeam**: a motorized tubular beam antenna whose element lengths are motor-tuned
  per band. It supports forward / 180°-reversed / bi-directional radiation patterns and
  full element retraction, driven by an "RCU-06" controller.
- **Antenna switch**: a relay board connecting exactly one of several antennas to the
  radio. Its `off` position shorts all antenna feeds to electrical ground (lightning
  protection).
- **Dummy load**: a heat-dissipating resistor that radiates nothing. Used for testing.
- **Bridge**: a small service that translates one physical device's protocol (serial,
  Ethernet, WiFi relay, and so on) onto the MQTT bus.
- **MQTT**: a lightweight publish/subscribe message protocol. Clients publish messages
  to hierarchical **topics** (slash-separated strings). A central **broker** relays them
  to subscribers.
- **Retained message**: a message the broker stores per topic and re-delivers to every
  future subscriber until overwritten or cleared by a zero-length retained publish.
- **QoS**: how firmly MQTT delivers a message. QoS 0 = at most once. QoS 1 = at least
  once, and QoS 1 messages can arrive twice. All station publishes use QoS 1 unless
  stated otherwise.
- **LWT (last will and testament)**: a message registered with the broker at connect
  time. The broker publishes it on the client's behalf if the client disconnects
  *uncleanly* (crash, network loss, kill -9).
- **Slot**: one component's topic namespace on the bus, an address of the form
  `<site>/<station>/<slot>` — for example `muehle/hf/pa`. This is the unit of station identity.
- **Plane**: one of the four per-slot topic suffixes `meta`, `state`, `status`, `cmd`.
- **Logic slot**: a slot with no physical device behind it (a pure MQTT service).
- **Band**: the wavelength name of an operating frequency — for example `20m` for the 14 MHz
  amateur band.
- **Mode**: the emission mode of a transceiver (CW = Morse on/off keying, USB/LSB =
  upper/lower sideband voice, AM, FM, and `data` for all digital modes).
- **Slice**: one receive channel inside the radio. The radio can run several at the
  same time. The bridge reports the transmit slice (the lowest index among TX slices),
  else the lowest-index active slice.
- **Key-up / keying line**: the transceiver's transmit-request signal path — the wire
  that switches the amplifier into transmit. The PA amplifies only while this line is
  active, so a relay in this line works as the PA arm interlock.
- **IARU Region 1**: the amateur-radio band-allocation plan for Europe, Africa, and
  the Middle East.
- **DX spot**: a report that says another operator heard a distant ("DX") station on
  some frequency.
- **Maidenhead locator / grid square**: a ham-radio geographic encoding. 4 characters
  denote a 2°×1° "square", 6 characters a ~5′×2.5′ "subsquare".
- **Shari**: a Raspberry Pi 4 (192.168.1.139). It was the original service host and now
  runs only spid-ercm-rotator-bridge, hf-mqtt-capture, SvxLink and HamClock (updated
  2026-10-23).
- **scmino**: a Raspberry Pi CM5. It hosts most station bridges and logic
  slots, the station Mosquitto mirror, hf_console web, testui, vhfcam-restream and the
  station portal.
- **shack-pc** (bwpc, 192.168.1.197): the Windows PC in the radio shack. It runs the
  DXLog/Log4OM logger, PstRotator, OscarWatch and winpc-power-bridge (`power/shack-pc`,
  sleep/wake). The UHF pan/tilt console it used to host (pelcobridge2) was retired
  2026-10-10. (Updated 2026-10-23.)

## [unique] Resolved since the PRD (do not re-open)

PRD 00 §7 items later resolved in code, recorded so nobody re-opens them:

- **Spots feed dead since the 2026-10-12 moves (logger-spot-bridge, `hf/spots`).** RESOLVED by removal
  (2026-11-05): the component and slot are gone; `station-log` publishes the same document as the retained
  sibling `muehle/hf/station-log/working` and listens on the loggers' old UDP ports. History kept: on 2026-10-12
  the loggers were found sending to loopback on bwpc, the feed was repointed to shari:2249 before the bridge moved to
  scmino (2026-10-18), and Log4OM was likely still wrong. Whether the loggers now reach scmino is the open
  item "Working-station feed: logger targets on bwpc" at the end of this file.
  2026-11-13: station-log retired. opsotter `operating/working-station` (unit `working-station` on scmino) now
  publishes the same retained document on `muehle/hf/station-log/working` and listens on UDP 12060 and 2249.
- **Radio state heartbeat starvation (PRD 00 §7.5, §6).** FIXED: flexbridge now
  republishes `/state` every 5 s while the radio link is live
  (`flexbridge/internal/bridge/bridge.go`, `DefaultStateHeartbeat = 5 * time.Second`,
  started from `cmd/flexbridge/main.go`), sitting well inside the PA-arm PLC's
  10 s heartbeat window.
- **`pelcobridge2` / `muehle/uhf/rotator` retired (2026-10-10).** The UHF pan/tilt
  rotator TUI + rotctld on the shack PC was not in use; the component was removed
  from the repo and the slot from the inventory. UHF az/el rotation is
  `spid-ercm-rotator-bridge` (`uhf/az-rotator`, `uhf/el-rotator`). The two entries
  below record its last fixes.
- **UHF rotator self-check-disable cadence (PRD 00 §7.6).** FIXED: the engine now
  re-sends the self-check disable (preset set 105) after every successful link
  reopen, not once per process start (`pelcobridge2/internal/control/engine.go`,
  `resendSelfCheckDisable`).
- **UHF rotator auto-heal gives up (PRD 00 §6).** NOT fixed before retirement:
  `onReadErr` reopened once per read error (2 s `reopenCooldown` throttle) and gave up
  after a failed reopen until a manual ctrl+r. Moot since 2026-10-10 (component
  removed); see the defect entry at the top of this file.
- **Broker topology (PRD 00 §7.2).** Resolved in the docs and merged to main: the
  shack-local Mosquitto on shari (192.168.1.139:1883) is authoritative for
  `muehle/#`, bridged to the HA broker at 192.168.1.50 (see
  `docs/conventions/mqtt-topology.md`). Deployment to shari was still pending as of
  2026-09-03 per project memory.
  Update (2026-10-23): this was never deployed on shari, which runs no Mosquitto. The
  station broker runs on scmino:1883. It is bridged to the HA broker
  192.168.1.50 as a `muehle/#` mirror in both directions, and all station clients now
  connect to the scmino broker (the earlier note here that most clients were still on
  `.50` is superseded). The split-direction design in
  `docs/conventions/mqtt-topology.md` is an optional narrowing of the bridge, with
  scmino in place of shari, not the live state.
- **Legacy bridge naming (PRD 00 §7.12).** Tracked in
  `docs/conventions/naming.md` (legacy → target: `flexbridge` → `flex-radio-bridge`,
  `ultrabridge` → `ultrabeam-ant-ctrl-bridge`); rename deferred because it touches
  live service units. Slot addresses stay unchanged either way.

---

# Sat-ops rotators: pre-deploy exposure review (2026-09-13)

> Not PRD salvage — this is the plan-mandated KTD4 exposure register for the
> sat-ops rotator workstream
> (`docs/plans/2026-09-12-001-feat-sat-ops-rotators-plan.md`, `spid-ercm-rotator-bridge`,
> `m5stamp-pol-ctrl`). The **posture itself is settled and is not argued here**:
> motion on the sat rotators is free with **no arming gate and no protocol-level
> authentication** (plan Key Decisions, "No arming — free motion") — the rotctld
> and PstRotator protocols carry no auth worth the name, so an auth requirement
> would be fiction. This review judges the concrete vectors that posture exposes,
> accepts or mitigates each, and records the boundings that keep the accepted
> exposure fenced. The shari deploy of the rotator bridge is gated on this entry
> existing (its component CLAUDE.md says so).

## [decision] Sat-ops rotator motion authority — the five Tier-1 vectors (plan KTD4)

Each vector states the surface, the exposure, and the decision:

1. **rotctld TCP `:4534` on shari, unauthenticated (bind `0.0.0.0`).** Any shack-LAN
   client that can reach shari can connect and issue `P`/`p`/`S` — full motion
   authority, no handshake, no credentials. *Accepted.* Boundings that make the
   acceptance fenceable: configured **travel limits are enforced on every command
   path before any serial write** (plan R10 — the no-auth posture governs *who*
   reaches the ports, not what magnitudes pass through); axis-liveness refusal
   (motion toward a dead port is refused to the client, never queued, R9); the
   per-axis deadband no-op skip (default az 4°, el 1°; 10e915e) keeps a misbehaving
   client from hammering the hardware (R12); and the port is deliberately **distinct
   from the hamlib default `:4533`** (once the retired pelcobridge2's rotctld on
   shack-pc; since 2026-09-17, `:4533` on shari is this bridge's own GS-232B listener,
   see the addendum below) so a client
   pointed at "the rotator" cannot silently reach the wrong antenna system. Revisit only if the shack LAN stops being a trusted segment.
2. **PstRotator UDP `:12041` on shari, unauthenticated + source-spoofable.** UDP
   has no connection state; the reply goes to the datagram's source IP at
   listen-port+1, and the source IP is spoofable — a spoofed `AZ?`/`EL?` query
   leaks readback to an attacker-chosen host, and a spoofed-motion *command*
   cannot be acknowledged but also cannot be attributed. *Accepted.* The PstRotator
   native protocol carries no auth at all; the same boundings as vector 1 apply
   (limits, liveness refusal, deadband, distinct port from wrc's `:12040`), plus:
   motion commands get no reply datagram, so spoofing buys motion but no feedback
   channel. Accepted as the protocol's own ceiling — the alternative is not
   running the protocol.
3. **HA-bridge inbound `muehle/+/+/cmd` accepted as-is.** The shack↔HA mosquitto
   bridge forwards any `muehle/+/+/cmd` published on the HA broker to the shack
   broker, so **any house-network MQTT client can command rotator motion** (and
   anything else with a `/cmd`). The rotator slots publish **read-only** `expose`
   blocks, so hadiscovery renders no HA motion widgets — but the forwarding path
   exists regardless of what HA's UI offers. *Accepted.* This is the reviewed
   no-arming posture made concrete (plan KTD4); narrowing the bridge ACL was
   rejected as inconsistent with that posture. The same limits/liveness boundings
   as vector 1 fence what a forwarded command can do.
4. **Console account scope.** The `console` MQTT account's write ACL is the narrow
   pattern `muehle/+/+/cmd` — which necessarily includes both rotator slots'
   `/cmd` topics: the tablet's designated e-stop (STOP publishes `stop` to **both**
   rotator slots' `/cmd`) and its steering widgets ride the same authority as its
   goto. Narrowing the console account to exclude rotator motion would also
   exclude the e-stop. *Accepted* — the account is already the narrowest shape
   that keeps the console functional, and the console account credential is the
   only additional secret guarding it.
5. **Console e-stop unavailability during a broker/console outage.** The protocol
   listeners evaluate liveness **locally** (KTD9): a running bridge keeps full
   motion authority through a shack-broker outage or a tablet `linkUp` loss, while
   the console STOP — the operator's designated e-stop — is exactly what goes
   down with the broker or the tablet. During that window the rotctld/PstRotator
   listeners retain motion authority with no operator e-stop on the bus.
   *Accepted, with a documented physical fallback:* the **station master mains**
   (the site master mains — HA-owned, out of StationA's scope — or the physical breaker) is the sanctioned halt of last
   resort — and closing the tracking client (gpredict/PstRotator) is the durable
   halt for a runaway pass. Recorded consequence (KTD8): an operator STOP against
   a live tracker is transient by design — free motion resumes on the client's
   next update; the durable halt is the client or the breaker, never the STOP
   button alone.

**Addendum (2026-10-23) — GS-232B TCP `:4533` on shari (listener since 2026-09-17, 6fb816f), unauthenticated (bind
`0.0.0.0`, enabled by default).** This is the PstRotator/N1MM integration path. `C`/`C2`
return readback to any TCP client, `W`/`M` give full goto authority, and `S`/`SA`/`SE`
stop both axes. There is no handshake and no credentials. It feeds the same mount façade
as vectors 1 and 2, so the same boundings apply: travel limits (R10), liveness refusal
(R9) and deadband (R12). Refusals are only logged, because GS-232 has no error reply.
*Decision pending: the operator has not yet recorded accept or mitigate.* The heading
above and the verdict below count five vectors and do not yet cover this one.

**Register verdict:** all five vectors accepted, each with its boundings stated
above. No vector is mitigated by adding protocol-level auth (the protocols cannot
carry it); the mitigations that exist are magnitude (limits), liveness (refusal
not queueing), wear (deadband), misdirection (distinct ports), and consequence
(physical fallback). A future revision of this register is required if any
listener moves off the shack LAN, if the shack LAN's trust model changes, or if
the rotators gain a protocol with real auth. The rotator `/cmd` grammar
(`goto`/`stop`/`park`) is likewise intentionally docs-only — the read-only `expose`
carries no command metadata (station-integration-model §7.2 +
`spid-ercm-rotator-bridge/CLAUDE.md`) — so a future bus-native automation that
needs self-describing motion metadata is a revision trigger of the same register.

## [decision] Phase-controller device surfaces — sixth vector, folded from U10 (plan KTD4)

**Status: decided now (2026-09-13); enforced at the PLC #2 flash.** The phase
controller (`m5stamp-pol-ctrl`, M5 Stamp PLC #2) is not yet flashed — PLC #2 runs
pre-OTA field firmware and the first flash must be physical USB (see the PLC #2
firmware entry above, which stays open until the flash lands). The decisions
below are baked into that first flash; nothing ships before they are enforced.
Source: `m5stamp-pol-ctrl/docs/m5stamp-pol-ctrl-mqtt-api.md` §8.

**Vector 6 — M5 Stamp PLC #2 device surfaces.** Unlike the rotator listeners the
motion-authority analogue is modest (relay phase switching, no mechanical motion,
no RF-relay sequencing), but the surface class is the same — a LAN endpoint that
actuates real hardware:

- **web_server (HTTP, port 80, LAN-reachable)** — *mitigated*: **digest** auth
  (username/password via gitignored secrets; the ant-switch precedent of a bare
  `web_server:` with no auth is deliberately not inherited). Digest is chosen
  over basic so the password never crosses the LAN reversibly. The FlexRadio
  power relay is not exposed here at all (`internal: true`).
- **OTA (ESPHome OTA)** — *mitigated*: OTA password set via secrets; the first
  flash is physical USB anyway (pre-OTA firmware), so the password gate exists
  before OTA is ever reachable.
- **Native API (ESPHome)** — *mitigated*: encrypted with an `api_key`; adoption
  requires deliberate pairing. Manual bring-up surface only; nothing in the
  station depends on it.
- **MQTT `/cmd` via the station broker** (since 3c2941d, 2026-09-14, the firmware
  config targeted the HA broker 192.168.1.50 directly, `xphasectrl.yaml` `mqtt_broker`;
  the PLC now belongs on the station broker scmino, and a `/cmd` published on
  either broker reaches the other through the both-ways `muehle/#` mirror) — *accepted as-is* (same posture as the rotator
  vectors 3/4 above): any broker account with `hf`-class write rights can set
  polarization. Accepted because polarization switching is low-consequence
  (relay phase, no mechanical motion) and operator-driven by design; the
  interlock bounds any command's physical effect to one phase relay.
- **captive_portal (fallback AP)** — *accepted*: engages only when the
  configured WiFi fails (provisioning convenience). The fallback hotspot's
  credentials are auto-generated by ESPHome from the device MAC, shown only at
  boot on the serial console. On the shack LAN this window is transient. Revisit
  only if the device is ever deployed off-site.
- **FlexRadio power relay: no remote surface at all** — the strictest posture on
  the device (local Button C only, excluded from web_server and native API),
  chosen because that relay mains-switches a radio and has no bus-side consumer.

## [decision] IC-9700 remote-PTT exposure review — the `uhf/radio` vectors (plan: docs/plans/2026-09-14-001-feat-icom9700-radio-bridge-plan.md)

> **RESOLVED (2026-09-23, receive-only pivot):** remote TX control was REMOVED
> from the bridge and the console — the `uhf/radio` `/cmd` set is now exactly
> `audio_on`/`audio_off`/`power_on`/`park_radio`/`monitor_on`/`monitor_off`
> (`park_radio`, added 2026-10-08 in 438dab8, retunes through the loopback rigctld on
> scmino and is not a TX path; `power_on` and `monitor_*` need `serial.device`, which is
> unset on the scmino deploy by design), and there is no LAN CI-V command path at all.
> Control-exposure vectors (1, 2, 3, 4, 5, 8, 9) are MOOT. The credential vectors
> (6, 7) stand for the audio-session login. Vector 10's read-only expose posture still
> holds (the PTT/arm buttons it guarded against no longer exist), and vector 11 (the
> `bwbroker` indirection) is historical: the bridge default is now
> `tcp://scmino:1883` and `deploy.sh` no longer gates on a name.
> Any future TX path (serial CI-V per the operator decision) must re-run this
> review. The block below is kept as the audit record.

The IC-9700 bridge puts a **remotely keyable transmitter** on the bus — the radio
slot `muehle/uhf/radio` is not a telemetry consumer like `hf/pa` and not an
external-amplifier relay like `hf/pa-arm`: `ptt` keys the transceiver itself. This
block is the plan's R17 gate, landed before any deploy step (its gate 1). The KTD
numbers cited below are THIS plan's (KTD-4, KTD-5, KTD-7); the register has no KTD
series of its own — plan-scoped citations are the established pattern here.

Each vector states the surface, the exposure, and the decision:

1. **Remotely keyable transmitter behind a software-only arm gate.** Surface:
   `/cmd` `arm` + `ptt`; `armed` is a bridge-held software permit. Exposure: nothing
   hardware gates TX — the IC-9700 has no external TX-inhibit path here, so the gate
   is one boolean in one process, and a human at the radio can always key the mic
   regardless of bus `armed` (the gate is not a radio-wide TX inhibit, KTD-4).
   *Accepted.* Boundings: fail-disarm on session loss and bridge restart (plan R11);
   PTT requires `armed ∧ session_state=live` (R10); the max-TX watchdog (R12); and
   the posture is recorded here rather than hidden (R13).
2. **PTT over a lossy MQTT bus, with session-scoped watchdog bounds.** Surface: the
   key path *and* the unkey path both cross the bus. Exposure: a lost or delayed
   message can leave the radio keyed, and the 180 s TX watchdog is NOT a universal
   bound — its force-release is itself a PTT-off frame, so it bounds only the
   **live-session** stuck-keyed case (KTD-5). While disconnected, the remaining
   bounds are the safety-driven PTT-off reconnect (3 attempts ≥30 s, plan R2) plus
   the radio's own unkey-on-session-loss behavior — unverified until deploy Go/No-Go
   gate 5. *Accepted, with the scoping stated honestly:* a keyed carrier with a dead
   session and a blocked reconnect is not a 180-s-bounded state; a failed unkey pin
   trips the plan's stop condition for remote PTT (control-only deploy).
3. **The inbound HA-bridge `/cmd` path.** Surface: the shack↔HA mosquitto bridge
   forwards `muehle/+/+/cmd` HA→shack. Exposure: **any house-LAN MQTT client can
   publish `arm` then `ptt`** — the full key-the-radio sequence needs no console
   account. *Accepted* — the same reviewed posture as the sat-ops vectors 3/4 above:
   the slot's read-only `expose` means HA renders no PTT/arm widgets, but the
   forwarding path exists regardless of what HA's UI offers; narrowing the bridge
   ACL was rejected as inconsistent with the house-LAN trust posture. The watchdog
   (vector 2) fences what a forwarded command can hold.
4. **Bridge-process death while keyed — and the alive-but-session-blocked case.**
   Surface: the bridge process itself. Exposure: no bridge-held bound survives
   SIGKILL — a kill while keyed takes the permit, the watchdog, and the pending
   PTT-off all down with the process; the alive-but-session-blocked case (keyed,
   session dead, reconnect refused) is nearly as hard. In both states the only
   remaining bound is the radio's unkey-on-session-loss behavior — unverified until
   the bench pin proves it. *Accepted for deploy conditionally:* the plan makes
   unkey-on-session-loss a Go/No-Go gate (gate 5), not a non-blocking pin; a failed
   pin removes remote PTT (control-only deploy), which is the recorded fallback.
5. **The accepted no-alerting posture.** Surface: the safety-class error facts
   (watchdog trip, `ptt-off undeliverable`). Exposure: a trip surfaces only via the
   console ERR tag, an HA sensor, and a journald `Warn` — nobody is paged; an
   unmanned shack learns of a stuck transmitter on the air. *Accepted for v1:* the
   compensation is the never-dismiss persistence posture (safety-class facts survive
   the `error`→`idle` decay in `/state.error` until operator ack) — it keeps the
   fact on the bus, but it does not fetch a human. Revision trigger: remote PTT
   entering unattended operation (automated passes) requires alerting first.
6. **The CI-V credential vector.** Surface: the RS-BA1 login on radio UDP :50001.
   Exposure: login credentials cross the LAN as substitution-table-obfuscated UDP
   payloads — trivially reversible — so a passive capture recovers them. *Accepted
   as the protocol's ceiling* (the PstRotator no-auth class of acceptance: the
   alternative is not running the protocol). Boundings: 0600 env-file-only storage
   (never in the TOML, never on a command line), the never-log pin with its
   regression test (credential-derived bytes, pre- and post-substitution-table,
   never appear in slog output at any level), and the radio-side password change as
   the rotation path. The vector assumes a passive listener on the shack LAN — the
   radio ports must stay un-forwarded off-LAN (checked at deploy gate 2).
7. **The bridge's own MQTT credential hop.** Surface: the bridge's broker
   connection (at review time `tcp://bwbroker:1883`). Exposure: this is the **first shari-hosted
   service on a non-loopback plaintext `tcp://` broker path** (every other shari
   service uses `127.0.0.1`); a passive capture on that hop recovers the broker
   account password, whose publish reach includes `arm` then `ptt`. *Accepted under
   the house-LAN trust posture* (the LAN already carries the Shelly plugs'
   plaintext MQTT). Boundings: broker-account scoping and a future `tls://` path;
   the deviation from the topology doc's loopback rule is annotated in the
   addressing table (see `docs/conventions/mqtt-topology.md`, vector 11's gate).
   Update (2026-10-23): the bridge has run on scmino since 2026-10-18, and shari runs
   no broker, so the "every other shari service uses `127.0.0.1`" contrast no longer
   holds. Station services connect to the scmino broker over plaintext LAN
   `tcp://` or loopback (repo defaults), so this hop is common practice, not
   an exception. Since the receive-only pivot the bridge has no `arm`/`ptt` actions, but
   the `hf` account still reaches every slot's `/cmd`. The exposure and its acceptance
   under the house-LAN trust posture are unchanged.
8. **The standing-armed-permit exposure.** Surface: the `armed` flag. Exposure:
   armed is the only session-hold primitive — while armed, the bridge holds the
   radio's single LAN session open and blocks idle-disconnect, so a forgotten arm
   toggle holds the radio's session **indefinitely** (no TTL in v1) and starves
   manual wfview use. *Accepted for v1.* Recovery: console `disarm` drops the
   permit; if the session is wedged, the stale-session wait / radio reboot path
   reclaims it. A permit TTL is the named future mitigation if this bites.
9. **Single-session contention policy.** Surface: the radio's single LAN session,
   shared with manual wfview. Exposure: a bridge connect while wfview holds the
   session either refuses (the bridge locked out of its own slot) or evicts the
   human mid-operating. *Accepted:* the bridge never steals — connects are
   cmd-driven, armed-held, or safety-driven only (plan R2), and it disconnects after
   the idle timeout. Whether the radio refuses or evicts a second client is pinned
   at the bench, at the deploy gate BEFORE the retry parameters finalize.
10. **HA read-only expose posture.** Surface: `/meta.expose`. Exposure: an
    accidentally writable expose would put one-tap PTT/arm buttons on a wall
    dashboard. *Accepted posture:* the expose block is read-only (plan R8) — no
    writable fields, no `command` objects, no `actions[]` — so hadiscovery renders
    sensors only; the action set lives on `/cmd` and in the wire contract
    (`icom9700-radio-bridge/docs/mqtt-api.md`). A future expose `actions[]` is
    additive and is a revision trigger of this register.
11. **`bwbroker` DNS indirection.** Surface: the bridge's broker address is a DNS
    name (KTD-7), not an IP. Exposure: `bwbroker` may resolve **only to the
    `muehle/#`-authoritative broker** — replication is split-direction (state/meta/
    status shack→HA, `/cmd` HA→shack), so a resolution to the HA consumer broker
    (.50) strands the slot from shari-local consumers and deafens it to console
    cmds: a silently half-connected slot. *Accepted* as the user-maintained
    indirection (the DNS entry points at whichever broker is active for bauwagen
    business). Bound: deploy gate 2 verifies resolution (`getent hosts bwbroker`)
    before config is seeded; the exception to the topology addressing rule is
    annotated in `docs/conventions/mqtt-topology.md`.
    Update: the split-direction shack broker never went live, and the bridge now
    addresses the station broker directly (`tcp://scmino:1883`), so this vector
    no longer applies unless a name is reintroduced.

**Register verdict:** all eleven vectors accepted under the house-LAN trust posture,
each with its boundings stated above — and vectors 2, 4, and 9 are conditional on the
plan's deploy gates: gate 1 (this review landed first), gate 2 (`bwbroker` resolution
to the muehle/#-authoritative broker + radio ports :50001–:50003 not reachable
off-LAN), and gate 5 (unkey-on-session-loss proven with a dummy load BEFORE arm is
used for real operations — a failed pin removes remote PTT, control-only deploy).
Revision of this register is required if: the shack LAN's trust model changes
(vectors 3, 6, 7); the radio gains real credential protection or an external
TX-inhibit path (vectors 1, 6); remote PTT enters unattended operation (vector 5); a
permit TTL or a second session primitive lands (vectors 8, 9); or the bench pin
answers refusal-vs-eviction differently than the never-steal policy assumes
(vector 9).

# spid-ercm-rotator-bridge: commissioning findings (2026-09-17)

## [defect] The ERC-M's elevation rotor is wired to the controller's AZIMUTH channel — software-remapped

Bench-proven on first commissioning (shari, FT230X D30IYM3E): commanding
`W000 090` swung the physical elevation rotor from 180° to 0°, and `W090 000`
drove it to 90° — the rotor tracks the az operand in true degrees, and `C2`'s
AZ digits read it back correctly. The el channel/digits float unconnected.
Root cause is a wiring swap at the ERC-M/rotor side, not software.

Mitigation in force: `internal/ercm` maps elevation onto the az channel —
gotos go out as `W<el> 000` and the cached elevation is the reply's AZ
digits (`writeGoto` + `applyReadback`). The az channel is calibrated in true
degrees (180/0/90 agreed with the physical mount at the bench).

Re-open this if: the wiring is swapped at the ERC-M box (then flip the
mapping back in the driver and recalibrate the el channel), or the az digits
ever drift against the physical position (pot fault). The same commissioning
found the unit goes unresponsive to serial input after the unknown `rFMW`
command — the driver's boot path issues nothing before the first `C2` poll;
do not reintroduce a firmware probe. Elevation calibration of the physical
rotor through the remapped path and the 1° deadband are fine at the bench
(2026-09-17); travel range confirmed 0–180°, configured `max=180`. The az slot
ran against a placeholder serial path (truthful
`device_online:false`) until the SPID azimuth bring-up. The SPID has been on its real
adapter on shari (FTDI FT231X) since commissioning began on 2026-09-17 (b723bdb), with
live slews recorded from 2026-09-20 (93654d3, 5a6fc8e).

## [decision] HF antenna mode (storm / maintenance) — lock authority and policy (2026-10-22)

`hf/ant-mode` (`antmode`, contract `antmode/docs/ant-mode-mqtt-api.md`) locks the
Ultrabeam and the HF rotator. Decisions taken with the operator:

1. **Bridges enforce, bridges park.** wrc-rotator-bridge and ultrabridge refuse motion
   on every inbound path (MQTT, GS-232 :7373, PstRotator :12040, HTTP) and execute the
   park from `/state.lock`. No privileged `/cmd` token: the console account can publish
   any `/cmd` anyway, and a bridge-owned park also repairs ultrabridge's retract latch
   after a restart or power cycle. No power-off lockout (antenna power is only borrowed).
   `stop` and `retract` are never refused.
2. **A locked snapshot survives its owner.** No retained state → normal (rollout-safe);
   a locked snapshot is enforced while antmode is offline; malformed → last known.
3. **The lock outranks antennaselect's manual stand-down** (it grounds even in manual).
4. **Storm entry:** operator, or a NINA/DWD wind warning from level 1 "Windböen" up that
   is **active now** (no lead time). Manned (powerseq `starting`/`running`/`waking` — a
   wake is operator activity) → suggestion only; unmanned (any other phase, or powerseq
   offline/unknown) → automatic. Rollout: antmode ships with `[storm] auto_enter = false`
   (observe-only — unmanned is also just a suggestion) until its suggestions have been
   compared with WarnWetter for some days.
   *Follow-up (powerseq phase persistence, 2026-10-22):* powerseq now keeps its phase
   across a restart (`state_file`, see `powerseq/docs/powerseq-mqtt-api.md` §4):
   `running`/`standby`/`idle` come back as they were, and a sequence killed mid-way
   comes back as `idle` with a `fault` (`… interrupted by a powerseq restart (<phase>)`).
   Once that is deployed, antmode's presence workaround (an `idle` right after a manned
   phase stays manned while `hf/radio` transmitted within the last 30 min) can be
   relaxed: a plain restart no longer shows `idle`, so the rule is only needed for an
   `idle` with a `fault` after `starting`/`waking` (an aborted or killed sequence).
   antmode is not changed yet.
5. **Storm exit:** an auto-entered storm returns to normal 60 min after the last
   qualifying warning, counting only successful polls (a NINA outage never counts as
   "no warning"). A manual storm, and maintenance, exit only manually. A manual
   `normal` during an active warning acknowledges those warning ids.
6. **Storm heading:** DWD day wind direction ± 90° (nearer the current azimuth,
   `max_az` 360 until the 360–450 overlap readback is verified); stale wind → preset.
   Parked **once**, no re-aim on veer (the G-450DC has no brake; rotating in gusts is the
   worst case). Order: ground → retract → rotate (less wind load while turning).
7. **Maintenance:** preset azimuth, console-only `set_az` nudges tagged
   `override:"maintenance"` (intent tagging, not security; GS-232/PstRotator cannot carry
   it). Antenna power, if borrowed, stays on until maintenance ends.
8. **Unlock does not auto-extend.** The elements come back out through antennaselect
   band-follow; to make that work at an unchanged frequency, ultrabridge skips its
   25 kHz deadband while retracted and antennaselect resets its follow dedup on unlock.

**Scenario-review outcomes (2026-10-22).** A scenario walk-through of the first build
changed the following; the contract has the normative wording.

9. **Presence survives a powerseq restart.** A manned → unmanned change counts only after
   60 s (a powerseq restart or a `/status` blip never auto-enters storm on an operator).
   powerseq does not persist its phase and comes back in `idle`, so an `idle` that follows
   a manned phase without `stopping` stays manned while `hf/radio` is live, until the radio
   has not transmitted for 30 min. This is a **workaround** in antmode: the root fix belongs
   in powerseq (persist its phase across a restart); remove the rule when that lands.
   *Note (2026-10-23):* the root fix landed in 1cabf4a. Per the follow-up under item 4,
   once it is deployed the rule can be relaxed to an `idle` with a `fault` after
   `starting`/`waking`. antmode is not changed yet.
10. **`power_hold` holds powerseq's idle logic, not only during a borrow.** While it is
    true powerseq re-baselines watch changes (never activity) and runs no idle action
    (standby, wake, idle shutdown); operator `start`/`stop` still work. True while a borrow
    is open, for the **whole maintenance** (borrowed or not: no power cut and no wake
    power-up with someone at the mast), and in storm until `parked` or `failed`. Accepted
    trade-off: a maintenance left on blocks standby and idle shutdown until someone ends it.
    "Antenna power borrowed" is `power_borrow`, not `power_hold`.
11. **Storm borrow is retried until the park is done.** A storm entry that found the power
    still on or powerseq in a transition borrows later, once the power reads `off` and
    powerseq is stable again (once per `seq`; a park that failed despite its borrow is not
    borrowed for again). Maintenance never borrows later (power off on site may be
    deliberate).
12. **The restore is skipped only after an operator-driven powerseq phase.** A borrow is
    left unrestored (takeover) only when powerseq was seen in `starting`, `waking`,
    `running`, `stopping` or `entering_standby` during it. `idle`/`standby` alone are not a
    takeover (their intent is power off; before 1cabf4a a powerseq restart always came back
    in `idle`; with 1cabf4a deployed it comes back in its saved phase, or in `idle` after a
    killed sequence (with a `fault`) or a missing state file). The restore is
    sent even when the plug already reads `off` (shelly-power-bridge replays the retained
    intent on reconnect).
13. **ultrabridge persists the retract latch** (`<state_dir>/retract.json`, with the
    deadband bypass) and publishes `/state.retract_seq` — the lock `seq` whose retract
    finished (ACK, then a poll ≥ 2 s later read retracted and stopped). Unlike
    `retracted`, a latch left from an earlier lock never confirms the current `seq`.
    antmode's `retracting` gate leaves only on `retract_seq == lock.seq` (plus
    `retracted`, not `moving`); the retract timeout is the only fallback (unpowered
    RCU-06, an ultrabridge without `retract_seq` — 120 s late, never early). A repark or a
    storm ↔ maintenance switch therefore waits for the new seq's re-retract.
14. **wrc-rotator-bridge records a finished park** (arrived, cancelled by a stop, ended by
    a nudge) in `<state_dir>/park.json` and does not repeat it after a restart; a park
    still underway at the restart is re-sent.
15. **Maintenance nudge = ±5° keys.** hf_console sends readback ± 5° (tap-to-aim is off in
    maintenance); the bridge bounds an accepted nudge to `nudge_max_deg` (default 10°) from
    the readback and to the 0–450° travel. A nudge, also one before `park_az` is
    published, ends the park for that `seq` in the bridge. antmode reports a nudge as
    `parked` only after it has seen the bridge's park target (`target_az` at `park_az`;
    for `park_az` 0, whose `target_az` the bridge omits, a moving rotator with no target),
    and forgets that evidence whenever the rotator goes offline — so an old or reset
    target can never read as "parked" before the boom moved. A nudge before the bridge
    sent its park ends in `failed` (safe; `repark`).
16. **antennaselect re-sends the unlock re-extend when it stalls:** once per unlock, when
    `hf/ant-ctrl/state` reports `device_online`, `retracted` and no `lock` for 15 s (the
    frequency was refused under a stale lock in mirror replay order), as well as on an
    RCU-06 `device_online` false → true edge.
17. **Site values (Mühle).** NINA ARS `055660040040`, DWD station `P0441` (day wind
    direction), `storm.fallback_az` 150° (stale or no wind data), `maintenance.park_az` 0°.
    They are seeded through `antmode/deploy.sh` (`NINA_ARS`, `DWD_STATION`,
    `FALLBACK_AZ`, `MAINT_AZ`); the repo defaults stay empty / 0.
18. **A storm park still slewing at `rotate_timeout_s`** (the bridge waited for a lull)
    keeps its borrowed power until the rotator stops, for at most one more
    `rotate_timeout_s`; the brakeless boom is never cut mid-slew.

## [decision] Chasing Stations — open items (2026-11-03)

Target roles: opsotter `operating/docs/chasing-stations-architecture.md` (moved 2026-11-13; chase-queue and chaseq-ui are in opsotter `operating/` now). The target is built on branch
`claude/chasing-stations-architecture-b2ac20` (station-log, awards/goals, `needs[]`, buddies, clusters 1..n, bmrec
gate, logger senders); **merged to main and live since 2026-11-04**. Open items, so a later session does not re-discover them:

1. **The DX cluster stops while bwpc sleeps.** chase-queue reads Log4OM's internal
   cluster on bwpc `:23`; in powerseq standby there are no cluster rows and no cluster
   hiding (opsotter `operating/chase-queue/config.example.toml` `[[cluster]]`). A second `[[cluster]]` (e.g. RBN) would
   not depend on bwpc; none is configured.
2. ~~chaseq-ui's DXLog script has not run live~~ — moot: the script and the DXLog sender were
   removed (2026-11-03); Enter puts the call into Log4OM only (loggers are `[[loggers.sender]]` config).
3. **bmrec reads chase-queue's `undo` as an object**, chase-queue publishes a string
   (opsotter `operating/chase-queue/internal/bus/bus.go`). The fix belongs to bmrec.
4. ~~No logbook history before deployment~~ — resolved in code by `station-log` (ADIF import with duplicate
   merge, `GET /v1/worked`, events); chase-queue builds its log view from it. Live since the cutover on 2026-11-04 (item 11);
   The gap between the first export and the cutover was closed by a fresh export on 2026-11-04. station-log can also watch an ADIF drop directory (`[watch] dir`, merge, source `adif-drop`; built, off until
   configured on scmino). The Club Log **matrix** stays in chase-queue
   (entity-level, not a QSO list); the Club Log log download is not built.
   2026-11-13: station-log retired. The QSO record is now the opsotter log database (`records/logdb`, CouchDB
   on scmino, fed from Log4OM by `logdb watch` on bwpc). chase-queue reads its worked/confirmed view from there.
   The station-log API (`GET /v1/worked`), its events and the ADIF drop directory no longer exist.
5. **Worked in a contest means "dupe".** Stations worked on the band are listed last (needed false). With
   station-log the DX tier and `worked_before` read the log view (call+band+mode class, ever); in a contest the tier is
   the running contest log under its DOUBLE_QSO rule, so `worked_before.bands` can name the band while
   `this_band` is false. `this_band` follows the tier, so it never contradicts `needed`. Contest QSOs from DXLog
   are not part of `worked_before` while the log view is on; they reach station-log only by ADIF import.
   2026-11-13: station-log retired. The log view now comes from the opsotter log database. The station-log ADIF
   import no longer exists.
6. **Row mode is derived, not read** (chase-queue `internal/mode`: sideband rule, comment keyword, IARU R1 band
   plan; unclear = no mode). Resolved on the backend and in chaseq-ui. Open: the band-plan table is simplified
   and untested live, and an older chase-queue leaves heard rows untunable and sets no mode.
7. **bmrec `qualified` field is live (2026-11-04).** bmrec 27fd301 (on bmrec `master` since e3fdca8) sends
   `qualified` and `confident` on every `cqfinder` row; chase-queue on scmino runs `[bmrec] gate = "qualified"`
   (backup `config.toml.bak-pre-gate-qualified`; rollback = `gate = "off"` + restart). The list shows only
   rows the operator qualified on bmrec's page plus needed cluster spots. Not yet observed live: a
   bmrec-sourced row after qualifying (band conditions); `/state.bmrec_unqualified` counts the rest.
8. **Log4OM award XML importer is tested on real WAS and DXCC exports** (fixed 2026-11-04: item key in `RC`,
   mode class in `EmissionType`; DXCC is built in, so its export imports nothing, exit code 4). Definitions
   reload within 30 s of a file change or on SIGHUP; a bad reload keeps the old catalog (shown in `problems`).
9. **Merge-only import does not remove QSOs deleted in the logger.** `replace_source` (per-source snapshot
   replace) exists but is off by default; use it only with a full, valid export of that source.
   2026-11-13: obsolete. This was the station-log import, which is retired.
10. **POTA, SOTA and WWFF are deferred** (rejected as goals); station-log keeps their ADIF reference fields.
    2026-11-13: station-log retired. The note on its ADIF reference fields is history.
11. **Deploy order and cutover (done 2026-11-04, steps kept for a rollback or a rebuild).** Deploy `station-log` (scmino, `station-log/deploy.sh`), then `chase-queue`,
    then `chaseq-ui` (bwpc). Cutover: (1) import the Log4OM ADIF export
    (`station-log -import-adif FILE -source log4om-file`); (2) point Log4OM's UDP `ADIF_MESSAGE` at station-log
    (`scmino:2341`, `[log4om]` in its config) instead of chase-queue's `2340`; (3) add `[station_log]` to
    `/etc/chase-queue/config.toml` and restart (`[log4om]` is then ignored with a Warn; remove it);
    (4) rollback = delete `[station_log]` and point Log4OM back at 2340. Then update the stationportal and the
    hf_console host map if anything moved (both already list `station-log`).
    2026-11-13: history only. station-log is retired and its directory is deleted (b493898), so these steps
    cannot be used for a rollback. On scmino the unit is stopped and disabled, and its database is archived in
    `/var/backups/opsotter/station-log-final/`. The unit and its directories are removed on or after 2026-11-20.

## [decision] Working-station feed: logger targets on bwpc (2026-11-05)

station-log took over the retired logger-spot-bridge's feed (`muehle/hf/station-log/working`, replaces
`muehle/hf/spots`) and its UDP ports. The feed is only live if the loggers on bwpc (192.168.1.197) send to
scmino, and the repo does not record the current settings:

> **2026-11-13:** station-log retired. The feed moved to opsotter `operating/working-station` (unit
> `working-station` on scmino). It listens on the same UDP ports 12060 and 2249 and publishes the same
> document on `muehle/hf/station-log/working`. The logger targets below still apply. The cutover steps
> below are history. Contract: opsotter `operating/working-station/docs/working-station-mqtt-api.md`.

- **DXLog**: N1MM-style broadcast with `lookupinfo` on, target the LAN broadcast or `scmino:12060` (not
  `127.0.0.1`). chase-queue's contest feed needs its own second target (`contest.listen`, 12061).
- **Log4OM**: UDP outbound service type `CALLSIGN` to `scmino:2249` (bare call). Never send `ADIF_MESSAGE`
  to 2249. station-log listened for it on `scmino:2341` until 2026-11-13.
- **Check** on scmino: `sudo tcpdump -ni any -A 'udp port 12060 or udp port 2249'` while typing a call, then
  `mosquitto_sub -h scmino -u hf -P "$MQTT_PASSWORD" -t 'muehle/hf/station-log/working' -v`.
- **Cutover**: stop `logger-spot-bridge` first (it holds both ports), enable the `[working]` listeners in
  `/etc/station-log/config.toml` (seed-once: add by hand), put `STATION_LOG_QRZ_PASSWORD` in the env file, restart
  station-log. Then remove the unit, `/opt`, `/etc`, `/var/lib` and the service user of logger-spot-bridge on scmino
  and clear the retained `muehle/hf/spots/{meta,state,status}` (empty retained publishes; the HA mirror on
  192.168.1.50 holds a copy too). Redeploy stationportal and hf_console web; the tablet APK must read
  `station-log/working` before the old service is stopped, or the marker disappears until it is updated.
- No Log4OM clear signal: the console marker ages out (dim 5 min, hidden 15 min).

## Tuner Genius XL replaces the ATR-1000 (2026-11-06)

`tgxl-tuner-bridge` took over `muehle/hf/tuner` from `atr1k-tuner-bridge` (removed).

- **Tune hazard (decision, no gate):** `tune` → TGXL `autotune` keys the FLEX over the LAN. The
  station has no PGXL, so nothing puts the ACOM 1200S into standby, and the bridge does not check
  `hf/pa` / `hf/pa-arm`. The operator must have the PA in standby before tuning.
- **Units unverified live:** `fwd` (dBm) and `swr` (API says "dB", treated as return loss) are
  converted from the vendor PDF only. Verify with a known carrier before relying on them
  (`printf 'C1|info\nC2|status\n' | nc 192.168.1.145 9010`).
- **flexbridge overlap:** unknown whether a TGXL tune also shows as `tuning` in flexbridge's
  `sub atu` status (which `hf/radio/state.tuning` and PLC #1 gate on); PLC #1 also gates on the
  tuner's own `settling`.
- **Antenna routing undecided:** the bridge exposes the TGXL ANT1–3 selection (`antenna`,
  `set_antenna`) but nothing drives it; `antennaselect [tuner_follow]` still only toggles
  `set_inline` for the fan-dipole bands.
- **Old APKs:** an hf_console APK from before this change still sends `tune` `"mem"`/`"full"`; the
  bridge accepts both as `auto`. Its button label says ATR-1000/TUNE MEM until the APK is rebuilt.

## [decision] Remote TX review for 75auto (auto-op) (2026-11-26)

75auto (separate repo, github.com/kgbvax/75auto) runs on bwpc. It publishes its session as the logic slot
`muehle/hf/auto-op` and takes commands from the 75AUTO page of hf_console on a phone (mirrored to the car
screen). A command can start or keep a transmission, so this review records the vectors. The slot is off by
default (`[remote] enabled = false`). Contract: 75auto `docs/interfaces/auto-op-mqtt-api.md`.

- **Who can approve (operator decisions of 2026-11-26).** All commands stay enabled while the car moves.
  The default is `remote.commands = "operate"` (`none`, `stop` and `operate` are the choices). Supervision from
  the car through the 75AUTO page counts as control operator supervision in observe, confirm and auto mode.
  One tap does one action. The page has no confirmation dialogs. The gate of 75auto keeps all hard limits, and
  no command can loosen them. There is no Resume from the car: the operator clears a latched stop at the station.
- **Arm CQ from the page (operator decision of 2026-11-27).** `arm_cq` arms CQ calls for 1 hour, as Arm CQ
  at the window of 75auto: only in auto mode (else refused with `not auto mode`), and only with `operate`. A stop
  or a change out of auto mode ends the arm. A tap while armed arms for 1 hour from now again and adds 25 to the CQ share (`arm.cq_percent`, 100 at most; the console shows it on the button). The arm is a
  permission for the rules, not a transmission: the gate keeps all its hard limits for each CQ.
- **Band request from the page (operator decision of 2026-11-27).** A tap on a band pill sends `band` with the band
  name. It is a request, not a QSY: 75auto asserts the `operator-band` fact, and the rule `propose-operator-band`
  proposes `change-band` only while no QSO runs and WSJT-X neither transmits nor has Tx enabled. The proposal goes
  through the mode (auto sends, confirm waits for Approve, observe only shows). 75auto tunes through rigctld to the
  dial of `[bands]`, and WSJT-X follows the radio. A band outside `[bands]` is refused.
- **Remote session start and end (operator decisions of 2026-11-27).** The 75AUTO page has its own Start. It sends
  `auto_start` to powerseq, which wakes the station and bwpc and starts AetherSDR, WSJT-X and 75auto through
  winpc-power-bridge. When the chain is ready, the page that tapped Start sends a signed `start_session` with a
  rule set and a mode, within 30 minutes of the tap. The key stays on the phone. `end_session` ends the session.
  Both need `operate` and the normal signature and time window. A remote start counts as presence for the gate.
  - *Auto mode.* A remote start in `auto` mode is allowed. This differs on purpose from the auto start of the last
    session at program start, which never starts in `auto`. The gate keeps all its hard limits.
  - *Latch.* `start_session` is refused with `busy` while a session is open, latched or not. After that session
    ends, a new remote start is allowed. A latched stop is still not resumed from the car: the latched session
    must end first, and the new session is a new tap with fresh presence.
  - *Antenna mode.* powerseq refuses `auto_start` while the antenna mode is `storm` or `maintenance`, and the page
    disables its Start then. 75auto itself does not read the antenna mode, so a session that runs when storm mode
    starts is not stopped by this rule.
  - *PA.* When a session starts, from the chain or from the window, powerseq puts the PA in standby once. The
    operator can then set operate by hand.
- **Unsigned bwpc program commands (accepted 2026-11-27).** `ensure_program` and `stop_program` on
  `muehle/power/shack-pc/cmd` need no signature, like `sleep`. A holder of the `hf` account or a client on the HA
  broker can start the configured programs, or end the programs that the agent started while no session is
  active. The program paths come only from the agent configuration, so the worst case is a denial of service, for
  example AetherSDR taking the last FLEX GUI client slot. `stop_program` is refused during a session.
- **Fake session beat (accepted 2026-11-27).** powerseq holds the station powered while `hf/auto-op` reports a
  session with a fresh beat. A client that publishes a fake beat on `hf/auto-op` can keep the station powered and
  bwpc awake. The cost is power and wear only. The split bridge mapping (follow-up below) closes the HA path.
- **antcompare automatic A/B test (2026-12-02, not yet live-tested).** `antcompare test` on the Mac holds a copy of
  the auto-op key (`~/.config/stationa/auto-op.key`) and sends signed `start_session` (rule set `antcompare.gess`,
  mode `auto`, deadline `max_s`), `my_call`, `end_session` and, as a last resort, `stop`. A code allowlist refuses
  every other action, so antcompare never sends `touch` or `arm_cq` and never renews presence; the run must fit the
  presence time. `my_call` switches WSJT-X between the calls in `[remote] my_calls` (the test calls `DL9ET`
  on antenna A and `DL9ET/P` on antenna B; `DL9ET` is also the call for regular operation) through the wsjtx8 Set My Call extension (type 55). The override is not saved and is cleared at
  session end, at the deadline and on a stop. The 75auto gate refuses CQ while a change is pending, and after a
  change it allows CQ only on the confirmed call with the antenna switch settled at the port named in the request;
  it halts a running CQ when either no longer matches. If the Mac dies, `max_s` ends the session. A WSJT-X restart
  during a test drops the override; 75auto then refuses CQ (call mismatch) and antcompare aborts on its no-TX
  limit. Open for the operator: whether the suffixes `/A` and `/B` may be used at the fixed home station.
- **Signature and key.** Each command, `stop` included, carries an HMAC-SHA256 signature over a fixed JSON
  text of `action`, `value`, `ts` and `cmd_id`. The key is 32 random bytes. On bwpc it is a file of 64 hex digits
  named by `remote.key_file`. On the phone it is in the secure storage of the app, never in the APK. 75auto
  compares in constant time. It ignores a command with a missing or bad signature and writes it only to its own
  log. Such a command gives no result on `/state`, so it cannot hide the result of a real command.
- **Stop TX path.** A `stop` runs at once on its own goroutine and never waits behind other commands. It sets
  the latch and sends Halt Tx. The page enables Stop TX when the link is up, `/status` is online and commands
  are not `none`, also with stale data. After a tap the page shows STOP SENT until `/state.latched` is true.
  With no `latched` and no result for the stop within 3 s, it shows STOP NOT CONFIRMED and keeps the button
  enabled for a second tap.
- **Dead-man rule on link loss.** 75auto keeps no state about the phone. The presence timer of its gate stays
  the only dead-man rule (default 60 min, at most 6 h). In confirm and auto mode, the gate refuses new actions
  after the presence time without operator input. Only a deliberate tap on the page counts as presence. A
  heartbeat, a reconnect or a page refresh never counts. So a lost link ends transmission after the presence
  time at the latest.
- **Time window.** 75auto takes a command with a `ts` from 15 s before to 5 s after its own clock. For `stop`
  the window starts 60 s before. It drops a repeated `cmd_id` while its `ts` is in the window, and it drops a
  retained command.
- **HA bridge vector.** The mirror `topic muehle/# both 1` carries `muehle/hf/auto-op/cmd` both ways and
  cannot exclude one topic. So any client on the HA broker `.50` can publish to it. *Accepted*, because only a
  signed command has an effect. The slot has no `expose` block, so HA renders no device and no command for it.
  Follow-up: a split bridge mapping with explicit `cmd in` lines per slot and none for `auto-op`
  (`docs/conventions/mqtt-topology.md`).
- **Broker accounts.** The `auto-op` and `console` accounts are in `mqtt-broker/acl.conf.example` but are not
  seeded. Until they are, 75auto and the phone use `hf`, a wide account on a mobile device. The signature limits
  what a holder of `hf` can make 75auto do, but not what such a holder can do to other slots.
- **Remote operation.** The operator is the control operator from the car. bwpc sleeps, so `/status` offline is
  normal while bwpc is asleep. A mobile link drops often. The page shows LINK DOWN, stale data, and NO ANSWER
  5 s after a command without a result.
