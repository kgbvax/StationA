# antenna-select MQTT API

This document describes the MQTT interface of **antennaselect** — the antenna-selection
reconciler. It implements the `antenna-select` logic slot of the station integration model
(`../../docs/station-integration-model.md` §5, §7.1).

> **Status: implemented, live** on scmino (unit `antenna-select`). This documents the slot's wire
> surface and decision logic as built — derived from `internal/mqtt` and
> `internal/reconcile`.

antenna-select is a **logic slot** — it has *no device*. It subscribes to state from the
radio, the station, the switch, the antenna mode (`hf/ant-mode`), and the operator; applies a priority ladder over a wiring
map and band policy; and emits one intent stream to the `ant-switch`. It is the miniature
of the multi-multi contention mechanism (model §5): more inputs later, same ladder.

**Plane discipline (model §1):** it reacts to *state* and emits *intent*. It never assumes
a command took effect because it was sent — it watches `ant-switch/state` to confirm.

---

## 1. Topic addressing

```
muehle/hf/antenna-select/{meta,state,status,cmd}
```

Configured via `[mqtt]` in `config.toml` (`slot = "antenna-select"`).

| Suffix | Retained | Direction | Purpose |
|--------|----------|-----------|---------|
| `/meta` | yes | reconciler → bus | birth certificate |
| `/state` | yes | reconciler → bus | resolved decision + why (JSON snapshot) |
| `/status` | yes | broker LWT | liveness |
| `/cmd` | yes | bus → reconciler | operator hold / release (§4) |

---

## 2. `/meta` — birth certificate

```json
{
  "schema": "1.0",
  "role": "reconciler",
  "link": "none",
  "location": "bauwagen",
  "host": "scmino",
  "capabilities": {
    "controls": "ant-switch",
    "follows": { "ultrabeam": "ant-ctrl", "pa": "pa", "tuner": "tuner" },
    "ladder": ["lock", "idle", "operator", "auto"]
  },
  "expose": {
    "device": { "name": "Antenna selector" },
    "fields": [
      { "key": "source", "name": "Source", "type": "enum", "options_ref": "ladder" },
      { "key": "target", "name": "Target", "type": "string" },
      { "key": "mode",   "name": "Mode",   "type": "string" }
    ]
  }
}
```

`role` is `reconciler` (a logic slot, model §4). `location` and `host` come from config
(deployment facts, model §3/§7.3). `follows` documents the radio-follow bindings this
reconciler drives: the controller map (`[band_follow]`: resource → controller slot) and,
when enabled, the PA band-follow (`[pa_follow]`: `pa` → `pa`, §7.1) and the tuner in-line
follow (`[tuner_follow]`: `tuner` → `tuner`, §7.1). It is omitted entirely when all three
are disabled.

### The `expose` block — consumer-neutral field surface

`expose` (integration model §3.1, Appendix C) is the **consumer-neutral** description of
this slot's observable field surface — no consumer vocabulary. The standalone `hadiscovery`
consumer renders Home Assistant discovery from it; other consumers can render theirs from
the same block. The reconciler reacts to state and emits intent (model §1), so all of its
`/state` fields are **read-only sensors** — no writable fields, no actions. `source` is an
enum whose options resolve via `options_ref` into `capabilities.ladder` (the priority
tiers); `target` and `mode` are strings with no fixed capability list to reference.

---

## 3. `/state` — resolved decision

Retained JSON snapshot, QoS 1. Published whenever the resolution changes, the station
activity flips, or `last_activity` first appears (not on every VFO step).

```json
{
  "ts":            "2026-07-06T12:34:56Z",
  "mode":          "auto",
  "target":        "port4",
  "source":        "auto",
  "activity":      "active",
  "last_activity": "2026-07-06T12:34:55.912Z"
}
```

| Field | Type | Notes |
|-------|------|-------|
| `ts` | string | RFC 3339 UTC |
| `mode` | string | `auto` \| `manual`. **Derived**: `manual` whenever an operator hold is active, else `auto`. There is no separate auto/manual switch — the presence of a hold *is* manual. |
| `target` | string | the port the reconciler currently wants: `off` \| `port1`..`port6`. **Empty under a `manual` stand-down** — the reconciler resolves nothing while the operator owns the switch (§4). |
| `source` | string | *why* the target is what it is: `lock` \| `idle` \| `operator` \| `auto` (model §5). Published so the live config documents the reason, not just the value. `lock` = the `hf/ant-mode` storm/maintenance lock (§5.1). |
| `activity` | string | `active` \| `inactive` — the station activity the idle tier uses (`inactive` after `[idle].timeout_minutes` with no VFO change, TX or operator hold). powerseq keys its idle standby (antenna power off, shack PC to sleep) on it. |
| `band_choice` | object | Present only while the radio is online on a band with `[band_policy.alternates]` (30m and 40m at Mühle). `band`: that band. `options`: the ports the operator may choose, the default first (`["port3", "port6"]` on both). `selected`: the port the auto tier uses on that band (the stored choice, else the default). Absent on every other band. |
| `last_activity` | string | RFC 3339 (nano) time of the last real activity seen by this process. **Absent until the first one**: the retained `radio/state` replay at start is the baseline, not activity, so a restart never reads as fresh activity (powerseq wakes from standby only on a `last_activity` newer than its standby entry). |

`target` is what the reconciler *wants*; the switch's own `selected`/`settled` report what
*is*. Consumers wanting ground truth read `ant-switch/state`.

---

## 4. `/cmd` — operator hold / release

Retained JSON, QoS 1. This is the UI-agnostic operator surface (model §9) — any client
(CLI, web, M5Stack button, HA) may publish it.

```json
{ "request": "port2" }
```

| `request` | Effect |
|-----------|--------|
| `port1`..`port6` \| `off` | engage an **operator hold** (ladder tier 2) on that port |
| `manual` | engage the **operator manual stand-down** (ladder tier 0): the operator owns the switch and drives it directly; the reconciler resolves nothing and emits nothing |
| `auto` | release the hold; return to band-policy selection (tier 3) |

Any other value is rejected at the door with a `Warn` log — a malformed request must
never become a hold on a port no switch has. (A console once sent `"manual"` as a
mode toggle; under the old accept-anything rule it became a phantom-port hold that
silently overrode auto selection until manually released — the 2026-09-23
"no antenna selected" incident.)

Retained so an operator hold survives a reconciler restart (self-healing). Note the
deliberate surprise (model §10): a port hold is still overridden by station-inactive
(tier 1) — walking away wins over a forced selection. **The `manual` stand-down is the
one exception**: idle grounding is itself an automatic move, and the manual requirement
("the antenna is never moved automatically while in manual") has no walk-away exception.
An operator who wants the station grounded while in manual requests `off` explicitly.

### 4.1 Band choice (`choose`)

A band with `[band_policy.alternates]` has more than one antenna. The operator picks one
for that band with a **one-shot, not retained** message on the same topic:

```json
{ "choose": { "band": "40m", "port": "port6" } }
```

- `port` must be one of the band's options (`/state.band_choice.options`); any other band
  or port is rejected with a `Warn`.
- The choice changes only the auto tier (tier 3) on that band. It is not a hold: `mode`
  stays `auto`, and a lock, the manual stand-down, idle or a port hold still win.
- A message with `choose` never touches the retained hold: it is not read as a `request`
  (an absent `request` is otherwise a release). Publish it **not retained**, so the
  retained hold on this topic stays as it is.
- The reconciler stores the choices in `state_dir/band-choice.json`
  (`/var/lib/antenna-select`), so a choice survives band changes and restarts.
- A choice is presence, like a hold: it resets the idle clock.

---

## 5. Resolution ladder (model §5)

Highest asserting tier wins. Re-evaluated on every relevant input change:

```
L  lock:      ant-mode locked (storm|maint.)  →  target = off (lock.ground) | empty (not yet), source = lock
0  manual:    /cmd request == "manual"        →  target = empty (stand down), source = operator
1  idle:      station.activity == inactive   →  target = off,  source = idle
2  operator:  hold present (/cmd != auto)     →  target = request, source = operator
3  auto:      band_policy(radio.band)          →  target = port,  source = auto
              (the band choice, §4.1, when the band has alternates)
```

- **Lock tier** (§5.1) outranks everything, the manual stand-down included.
- **Tier 0 (manual stand-down)** outranks everything below the lock, idle included. While it is active
  the reconciler is fully silent toward the bus: no `select`, no band-follow, no PA
  band-follow, no tuner in-line follow — only its own `/state` (`mode=manual`,
  `target=""`, `source=operator`). The console drives the switch directly in this mode
  (with the RF-inhibit ordering enforced hardware-side).
- **Tier 1 (idle)** is the safe default and overrides everything else, including an
  operator port hold. The switch's fail-safe-to-ground default covers power loss
  independently.
- **Tier 3 (auto)** maps the radio's current band to a port via `[band_policy]`; unmatched
  bands (incl. 160m, and the out-of-band `gen` marker) use the configured `fallback` (see
  config). An **empty band** (`""` — flexbridge's transient "no slice reported yet" /
  reconnect-Reset state) is *not* treated as unmatched: the reconciler **holds the last
  selection** rather than chattering to the fallback. Only a known-but-unmatched band
  reaches the fallback; the empty/transient case holds. Auto is skipped entirely (target
  empty → hold) when the radio is not online (see §6 / §10).

### 5.1 Antenna-mode lock (`hf/ant-mode`, contract `../../antmode/docs/ant-mode-mqtt-api.md`)

In `storm` and `maintenance` the `antmode` slot publishes a retained `/state` with a
`lock`. The reconciler reads it with `shared/antmode` and stands down:

- **Grounds:** with `lock.ground` the target is `off`, `source = lock` — **even under the
  manual stand-down** (station decision, `../../docs/known-issues.md` "HF antenna mode").
  Before `lock.ground` appears (antmode builds the lock ground-first) the target is empty
  (hold the last selection) and `source = lock`: no lower tier may move the switch.
  Cold-switch sequencing still applies — grounding waits for RX.
- **No controller band-follow** (`ant-ctrl` `frequency`) and **no tuner in-line follow**
  while locked. ultrabridge refuses `frequency` and keeps the elements retracted; the ATU
  sits behind a grounded switch.
- **PA band-follow continues** (unless the manual stand-down is also active): `set_band`
  only selects the ACOM's band memory — no antenna, element or rotator motion, nothing
  the lock protects — and a current band means the 1st TX after unlock does not trip the amp.
- **Not activity:** entering or leaving a lock never marks the station active, never
  sets `last_activity`, never resets the idle clock. The idle tier keeps counting under
  the lock, and `/state.activity` still flips to `inactive` (powerseq standby).
- **Unlock** resumes the normal ladder (a manual stand-down that was active is in force
  again). The follow dedup (last band-follow frequency, last select, last tuner intent) is
  reset, so the **unchanged** radio frequency is re-sent to `ant-ctrl` — this is what
  re-extends the Ultrabeam (ultrabridge skips its 25 kHz deadband while retracted).
  Nothing else re-extends the elements after a lock.
- **Re-extend survives an RCU-06 outage.** ultrabridge drops a `frequency` it cannot
  deliver (controller unreachable — e.g. antenna power still off when a VFO turn wakes the
  station from powerseq standby) and does not re-apply it when the controller returns.
  So from unlock until `<band_follow.slot>/state` reports the elements out
  (`device_online && !retracted`), a `device_online` false→true edge with `retracted`
  still true resets the follow dedup and the frequency is re-sent (if the followed
  antenna is the target). Outside that window (an operator retract, a plain RCU-06
  outage) a controller reconnect re-sends nothing.
- **Re-extend survives a stale lock at the controller.** ultrabridge refuses and clears
  a `frequency` that arrives while it still holds the lock — possible when the unlock
  coincides with a mirror reconnect (retained topics replay in topic-tree order, not
  publish order) or a mirror-broker restart (its persisted, locked ant-mode/state replays
  first). It then unlocks and reports `device_online`, `retracted`, `lock` "" — no
  `device_online` edge. So in the same window, once the controller has reported itself
  online, `retracted` and unlocked for 15 s (checked on the 5 s idle tick, so 15–20 s),
  the follow dedup is reset and the frequency re-sent, **once per unlock** (Warn
  `unlock re-extend not confirmed`). No re-send while the controller still reports its
  `lock`; a normal unlock confirms (`retracted` false) well inside the grace, so it
  sends nothing extra. A controller that publishes no `lock` field reads as unlocked.

Reading rules (from the contract): empty / no retained ant-mode state → normal (the
station runs before antmode exists); a valid locked snapshot is enforced even while
`ant-mode/status` is offline (not consulted); a malformed payload keeps the last known
lock and logs an `Error`; `ts` is not checked. The ant-mode subscription is made first on
every (re)connect, so the retained lock is applied before the retained `radio/state` can
resolve a select. Config: `[mqtt].ant_mode_slot` (default `ant-mode`; empty disables the
lock tier).

---

## 6. Cold-switch sequencing (model §6 — safety-critical)

The ant-switch is `hot_switch: false`. When the resolved `target` differs from
`ant-switch.state.selected`, the reconciler **must not** move the port under TX:

1. If `radio.state.tx == "tx"`, hold the change (do not emit `select`); wait for RX.
2. Emit `ant-switch/cmd {"select": <target>}`.
3. Confirm via `ant-switch/state.selected`; completion is `settled == true`.

**Implemented today:** step 1 (defer under TX) and confirmation via `selected`. The
reconciler receives `settled` but does not yet gate anything on it — the settled-wait
handshake lands together with the antswitchbridge implementation (see the stationa
compliance review backlog). `radio.state.tuning` is likewise not yet an input.

Enforcement remains **hardware** — the series interlock
`radio → rx-loop-ctrl → ant-ctrl → pa` (model §6). The reconciler owns the *ordering*
only, and never sits in the enforcement path. **Never trust retained state for this** —
act on `radio/state` only when the radio is online (model §10): `radio/status` (broker
LWT) must be `online` *and* `radio/state.device_online` must be `true`. `/status` alone is
the bridge-process liveness, not the radio-link liveness — it stays `online` while
flexbridge is up but the radio link is down, so it cannot gate on its own.
`device_online` (which flexbridge always publishes) is the radio-link signal; the
reconciler trusts radio-derived fields only when both are up.

---

## 7. Soft band-follow — the controller map (model §4, §7.1)

Because the reconciler already holds `radio/state`, it also drives a controlled antenna
to track the radio **when that antenna is the selected one**. Which antenna, and which
controller slot, is site configuration (`[band_follow]` — at Mühle: resource `ultrabeam`,
slot `ant-ctrl`), never code:

- Emit `<band_follow.slot>/cmd {"action":"frequency","freq_hz": <radio.freq_hz>}` on
  radio frequency change while `target == <band_follow.resource>'s port` and no
  antenna-mode lock is active (§5.1). Deduped against the last frequency pushed; the
  dedup is reset on unlock so the unchanged frequency re-extends the retracted Ultrabeam.

### 7.1 PA band-follow — `pa.set_band ← radio.band` (model §7.1 soft binding)

The reconciler also pre-positions the **PA** to the radio's band. The ACOM 1200S auto-bands
by sensing the RF drive (`band_source: rf_sense`), which by ACOM design **trips the amp on
the 1st transmit on a new band** — the amp is still on the old band when RF appears. Pushing
the band during RX, before the operator transmits, avoids that trip.

This binding is **not** the controller map: the PA is always in the RF path, so it is **not
gated on antenna selection** — it fires whenever the radio is online and reporting a band.
No TX guard is applied; PA hot-switch protection is handled in hardware (the same series
interlock the antenna cold-switch relies on, model §6). Gated by `[pa_follow].enabled`
(default `true` in the deploy seed; `false` in the built-in defaults).

- Emit `<pa_follow.slot>/cmd {"action":"set_band","value": <radio.band>}` on radio band
  change while `radio.status == online`. **Not retained** (QoS 1) — the PA `/cmd` contract
  is not retained (see `../../acom1200s-pa-bridge/docs/pa-mqtt-api.md`); self-heal comes from this
  reconciler re-resolving on the retained `radio/state` replay at its own reconnect, not
  from a retained `pa/cmd`. Deduped against the last band pushed.

PA keying is out of scope here (no MQTT keying path — the ACOM is keyed in hardware,
`key_input: hardware`). The `set_band` vocabulary matches acombridge's existing `/cmd`
contract; the PA bridge needs no change for this feature — it already dispatches `set_band`
and dedups `current == target`.

**Edge cases (v1):** if the amp is OFF when the band changes, `set_band` is rejected by
acombridge (`current band unknown`) and the amp later auto-bands by RF sense on its next TX
(the trip returns for that one transition); re-emitting on PA online is a future
enhancement. 60m is not an ACOM band, so a 60m `set_band` is rejected by acombridge and
logged once (deduped here); harmless.

### 7.2 Tuner in-line follow — `tuner.set_inline ← band_policy` (model §7.1 soft binding)

The reconciler also engages the **ATU** (Tuner Genius XL, slot `hf/tuner`) in-line for the
non-resonant bands, and bypasses it otherwise — so leaving a non-resonant band drops the
ATU out of line. This closes the model §10 residual (30/60/80/160 m on the fan-dipole were
routed to a non-resonant antenna with the ATU *assumed* but never driven).

Unlike the PA binding, this **is** gated on antenna selection: the ATU only matters when
one of its served resources (`[tuner_follow].resource` plus `[tuner_follow].resources`,
`fan-dipole` and `vertical` at Mühle) is the resolved target. The ATU engages when one of
these resources is selected **and** the band is in
`[tuner_follow].atu_bands` (`30m`, `60m`, `80m`, `160m` at Mühle); it is bypassed for any other
selection or band. A resource with an entry in `[tuner_follow.resource_bands]` uses that band
list in place of `atu_bands` (at Mühle the fan dipole: `30m`, `40m`, `60m`, `80m`, `160m`).
At Mühle this puts the ATU in line on 30 m with the vertical (the default) and with the fan
dipole (the alternate), and on 40 m with the fan dipole, and bypasses it for the vertical on 40 m. Gated on radio online + a known band (§10). The reconciler's cold-switch
sequencing already withholds a port change during TX, so the ATU is not re-keyed mid-TX.

- Emit `<tuner_follow.slot>/cmd {"action":"set_inline","value": <bool>}` on radio band or
  selection change while `radio.status == online`. **Not retained** (QoS 1) — self-heal
  comes from this reconciler re-resolving on the retained `radio/state` replay at its own
  reconnect, not from a retained `tuner/cmd`. Deduped against the last inline value pushed.
  `true` = ATU in line, `false` = bypass.
- No emit while the radio transmits (`radio/state.tx`): the intent waits for RX, like the
  switch port change. The TGXL may ignore a bypass under TX.
- In-line check: after an intent, the reconciler compares it with `<tuner_follow.slot>/state.inline`.
  While the two differ, it sends the intent again, 3 s apart, at most 3 times, within 2 min of
  the intent, and only while the tuner is online (`device_online`), not keying or tuning (`ptt`,
  `settling`) and the radio is in RX. Each re-send logs a Warn, and one more Warn follows when
  the tuner still differs after the last one. After the 2 min window the reported state stands,
  so a later operator INLINE/BYPASS press in hf_console is not reverted. A press inside the
  window is reverted.

Gated by `[tuner_follow].enabled` (default `true` in the deploy seed; `false` in the built-in
defaults). The `set_inline` vocabulary matches tgxl-tuner-bridge's `/cmd` contract.

---

## 8. Subscriptions summary

| Topic | Fields used |
|-------|-------------|
| `muehle/hf/radio/state` | `band`, `freq_hz`, `tx`, `device_online` (radio-link liveness) (`tuning`: future input, not yet used). `freq_hz` change or `tx == "tx"` marks the station active (idle-timeout input) |
| `muehle/hf/radio/status` | bridge liveness (LWT) — one half of the radio-online gate |
| `muehle/hf/antenna-select/cmd` | operator `request` — tier 2 |
| `muehle/hf/ant-switch/state` | `selected` — confirm (`settled`: received, gating is backlog) |
| `muehle/hf/<mqtt.ant_mode_slot>/state` | `ant_mode`, `lock.ground` via `shared/antmode` — lock tier (§5.1); `ant-mode` at Mühle |
| `muehle/hf/<tuner_follow.slot>/state` | `inline`, `device_online`, `ptt`, `settling`: only for the in-line check (§7); `tuner` at Mühle; subscribed only when `[tuner_follow].enabled` |
| `muehle/hf/<band_follow.slot>/state` | `device_online`, `retracted`, `lock` — only to re-send a lost unlock re-extend (§5.1); `ant-ctrl` at Mühle; subscribed only when the lock tier and band-follow are both configured |
| `muehle/hf/<idle.hold_slots[i]>/status` | holder liveness (its LWT) — a station hold is live only while `online` |
| `muehle/hf/<idle.hold_slots[i]>/state` | `station_hold`, `hold_until` (`holder`, `reason`: logs only) — a live hold is presence (idle-timeout input); `recorder` (bmrec) at Mühle |

**Emits:** `muehle/hf/ant-switch/cmd` (`select`, retained; sent at once for a new target or
a new position reported by the switch; while the switch keeps reporting the same other
position, for example offline with a stale retained `/state`, re-sent at most every 30 s with
one Warn per streak); `muehle/hf/<band_follow.slot>/cmd`
(`frequency`, while the followed antenna is selected and no antenna-mode lock is active —
`ant-ctrl` at Mühle; re-sent unchanged on unlock);
`muehle/hf/<pa_follow.slot>/cmd` (`set_band`, not retained — `pa` at Mühle, while the
radio is online and reporting a band; gated by `[pa_follow].enabled`);
`muehle/hf/<tuner_follow.slot>/cmd` (`set_inline`, not retained — `tuner` at Mühle, while
the tuner's resource is selected and the band is non-resonant, never under an
antenna-mode lock; gated by `[tuner_follow].enabled`).

**Idle timeout (walk-away safety, §10):** the reconciler infers `activity` itself — a
`freq_hz` change or `tx == "tx"` on a live radio link (`device_online=true`, `freq_hz>0`)
marks the station `active` — a link drop and its reconnect (`freq_hz` → 0 → back) does not,
nor does a `freq_hz` 0 reset followed by another frequency (a SmartSDR client connecting),
so a radio/client disconnect never wakes a powerseq standby; after `[idle].timeout_minutes`
(default 30m) with neither, it marks `inactive` and resolves `target = off` (tier 1). The
switch's `off` position shorts the open ports to ground (lightning protection). There is no
dedicated override command, but **an operator hold is presence**: a non-empty, non-`auto`
`{"request": …}` on `/cmd` resets the idle clock and marks the station `active`, so a hold
works as a manual re-arm even while the radio link is down or silent (previously tier 1
overrode every hold in exactly that state). The walk-away re-ground still fires
`[idle].timeout_minutes` after the last hold or radio activity. A release (`auto`) resets
nothing.

**Station hold (`[idle].hold_slots`):** a consumer that uses the radio for hours without
a VFO change or a transmit — bmrec's HF lab records from its own panadapter and DAX-IQ
stream, receive only — would be grounded (and then put into standby and shut down by
powerseq) in the middle of a recording. Such a consumer publishes an expiring hold on its
own sibling slot, and the reconciler treats a **live** hold as presence: on every hold
message and every idle tick it marks the station `active` and resets the idle clock. The
walk-away timeout therefore starts when the last hold ends, and a hold arriving on a
grounded station re-selects the antenna and publishes a fresh `last_activity` (which
wakes a powerseq standby). The hold is live only while all of these hold:

- the slot's `/status` is `online` (retained; the holder's last will sets `offline`, so a
  crashed holder or a lost broker connection releases at once);
- its `/state` (retained) has `"station_hold": true` and a `hold_until` (RFC 3339) in the
  future — the holder republishes it every heartbeat, so a hung holder expires;
- the `/state` was received less than 10 minutes ago (a cap on any `hold_until`).

A `/state` that says `station_hold: false`, a cleared retained topic, a hold without a
parseable `hold_until` and a malformed payload are all *no hold*: the safe default is the
walk-away grounding. The hold never outranks the antenna-mode lock (§5.1: a storm grounds
the antenna regardless) or the manual stand-down; it only keeps tier 1 from firing.
bmrec's payload (slot `muehle/hf/recorder`, held while its HF lab is connected to the
radio and recording, released when paused, replaying or stopping; heartbeat 20 s, TTL
60 s):

```json
{"ts":"2026-10-28T12:00:00Z","station_hold":true,"hold_until":"2026-10-28T12:01:00Z",
 "holder":"bmrec","reason":"hf lab recording 40m"}
```

Why an explicit hold and not "a GUI client named bmrec is connected to the radio":
bmrec stays connected while its recording is paused (waterfall and listening), so the
radio's client list cannot tell "recording" from "parked", flexbridge would have to grow
a client-list field, and a stuck client handle would keep the antenna up indefinitely.
The hold says exactly what the holder means and expires on its own.
