# CLAUDE.md — powerseq

`powerseq` is the station startup/shutdown **sequencer** — a logic slot (no
device) implementing the integration-model `sequencer` role at
`muehle/hf/power-seq` (model §4, §7.1). It subscribes the `/status` of every
slot its sequence references (and the `/state` of every `wait_state` target)
and, on the operator one-button `/cmd` (`start`|`stop`, **not retained**), runs
an ordered sequence over those slots' retained `/cmd` with delays and liveness
confirmations at each step.

The sequence is **config-driven**, not hard-coded: a pair of ordered step lists
(`[[startup]]` / `[[shutdown]]`) in `config.toml` define it. Each step is one of
four kinds — `cmd` (emit a retained `/cmd`), `wait_status` (wait for N slots'
`/status`), `wait_state` (wait for a slot's `/state` field; implicit two-layer
liveness precondition — `/status` online AND `/state.device_online` not `false`
when present — so neither a dead bridge nor a dead device behind a live bridge
can pass on stale retained `/state`), or `delay` (a literal `duration_s` or a symbolic `network`/`stagger`
ref into `[timing]`). Any step can carry `skip_if_state = { slot, field, value }`
(skipped when that slot is live and its `/state` field equals `value`; a slot
that is not live skips nothing). `wait_state` also takes `below = <number>` (the
field is a number below it, instead of `value`) and `absent_ok = true` (a slot
that is not live, or a `/state` without the field, passes with a warning).
`Validate` rejects `hold_ms < 0` and a hold that is not shorter than the step
timeout. `config.example.toml` ships the model §7.1 sequence as the
default; edit it to change the order, targets, waits, or delays for a different
setup. The subscribed topics and the `/meta` `controls`/`watches` are derived
from the configured sequence, so adding a target in TOML extends subscriptions
with no Go change.

It is **one writer** of those slots but does **not** lock them — any channel
stays directly toggleable for troubleshooting while the sequencer is idle.

Its name follows the stationa bridge-naming convention (logic-slot / service
name `powerseq`; see `../docs/conventions/naming.md`).

---

## Commands

```bash
go build ./cmd/powerseq                          # local build
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 \
  go build -trimpath -ldflags="-s -w" \
  -o dist/powerseq-linux-arm64 ./cmd/powerseq    # Pi cross-compile
go test ./...                                    # unit tests (no network/hardware)
go test ./... -race                              # tests with race detector
go vet ./...                                     # vet
gofmt -s -w .                                    # fmt
./deploy.sh                                      # cross-compile, ship, install as hardened systemd service
./powerseq -check -config config.toml            # validate a config and exit
```

Run a single test:
```bash
go test ./internal/seq/... -run TestStartupOrder
go test ./internal/config/...
```

CLI flags:

| Flag | Default | Description |
|------|---------|-------------|
| `-config` | `/etc/powerseq/config.toml` | Path to TOML config file |
| `-log.level` | (from config) | `debug` \| `info` \| `warn` \| `error`; overrides config |

---

## Architecture

**Data flow:** station bus `/status` + `hf/pa/state` → `internal/mqtt`
(observations) → `internal/seq` (state machine) → `internal/mqtt` (`/cmd`
emission + own `/state`).

1. `cmd/powerseq/main.go` — flags, config load, signal ctx, mqtt connect, start
   the sequencer runner goroutine, wait on signal.
2. `internal/seq` — the state machine: a single **runner goroutine** that
   executes one sequence at a time (`runSequence` over the configured startup or
   shutdown step list), emitting retained `/cmd` and waiting on liveness (polling
   a mutex-guarded input map with a step-timeout deadline; optional `hold_ms`
   debounce). Subscriptions and `/meta` `controls`/`watches` are derived from the
   configured sequence. A broker disconnect gates cmd + wait steps (fault, no
   stall). Phase/step/fault are published as a retained `/state` snapshot.
   `Start()`/`Stop()` are non-blocking and phase-guarded.
3. `internal/mqtt` — paho wiring: ctx-aware connect, LWT on
   `power-seq/status`, subscribes the derived `/status` + `/state` topics + own
   `/cmd`, routes observations to the sequencer, publishes `/meta` on
   (re)connect, bounds `Publish` so a broker outage cannot stall the runner.
   A `/cmd` without a PUBACK within 10 s faults the step as `publish ...
   unconfirmed`: paho keeps the packet and may still deliver it after a
   reconnect, so the slot can switch after the sequence faulted.
4. `internal/config` — TOML config (incl. the `[[startup]]`/`[[shutdown]]`
   step lists), flags, `POWERSEQ_MQTT_*` env overrides, sequence validation.

**Default sequence** (shipped in `config.example.toml`, cold start 2026-10-10,
PC first since 2026-12-02): `power/shack-pc-mains` set_power on → 10 s (NIC
standby power) → WOL bwpc → `power/psu-13v8` (TRX PSU) set_power on → wait `hf/switch` online (retained-cmd collapse guard) →
`hf/switch` set_trx on → 1 s → `hf/switch` set_pa on → `power/antennas`
set_power on → wait `hf/radio` online → wait `hf/pa` `state.power` on →
`phase=running`.
The site master mains is out of scope (Home Assistant; it powers the Pis and
the network too) — no step touches it.
**Shutdown** is the reverse with short staggers for inrush, then the shack PC
(2026-12-02): `pc-wake` (wol + poke) → `wait-pc-online` → `pc-shutdown`
(`power/shack-pc` `shutdown`, `retain=false`) → `wait-pc-off` (`/status`
`offline`, `hold_ms = 150000`) → `wait-pc-power-off` (2026-12-21:
`power/shack-pc-mains` `/state.apower` below 10 W held 20 s, timeout 600 s,
`absent_ok`) → `pc-mains-off` → `phase=idle`. The mains go
off only after the PC is off: cutting mains is a hard power-off of Windows. The
agent goes offline only after Windows accepted the shutdown and reconnects
after 90 s when a program cancels it, so the 150 s hold cannot pass then. The
agent goes offline early in the Windows shutdown (at logoff), so the plug's
power reading is the positive check that Windows has powered off; a PC that
keeps drawing power faults the stop with the mains on. Without a live
`apower` (older shelly-power-bridge, plug or bridge offline) the step passes
with a warning and the 150 s hold is the guard, as before; the 10 W threshold
is not measured yet (`docs/known-issues.md`). A
failed shutdown faults the stop with the PC mains on. The agent has no idle
guard for `shutdown` (it shuts down also while someone uses bwpc). The four PC
steps before the check carry `skip_if_state` on `power/shack-pc-mains`
`power=off`: a stop on a station that is already off (mains off, reported by a
live bridge) skips them and ends `idle` at once instead of a `wait-pc-online`
fault after 180 s.
Standby and the idle shutdown never switch `power/shack-pc-mains` off.

**Idle standby** (optional `[[standby]]`/`[[wake]]` + `[idle]`): from `running`,
when `hf/antenna-select` reports `activity=inactive` (antenna grounded), no
`[[idle.watch]]` (UHF radio freq, UHF rotator position) moved and `running`
lasted `timeout_minutes` → `entering_standby` → antenna power off + shack PC
(bwpc) sleep (`retain=false`) → `standby`. A `last_activity` newer than the
standby entry, a watch moving, a live 75auto session (see Session hold) or
`start` → `waking` → WOL to bwpc + antenna
power on → `running`. A watch change during a sequence or within `[idle]
settle_s` (default 30) of a phase change only re-baselines the watch: the UHF
rotator readbacks step when standby cuts the antenna power (link still up),
which woke every standby ~2 s later until 2026-10-19. A wake logs its reason.
**Antenna-mode power hold** (`[mqtt] ant_mode_slot`, default `ant-mode`;
`""` disables; read only with idle standby): powerseq subscribes
`hf/ant-mode/state` and parses it with `shared/antmode` (`State.PowerHold`).
`power_hold=true` means "hold the idle logic", not only "antenna power
borrowed": antmode sets it while it borrows `power/antennas` to park the HF
beam, for the whole maintenance mode (borrowed or not: no power cut, no wake
power-up with someone at the mast) and in storm until the park is `parked` or
`failed` (see `../antmode/docs/ant-mode-mqtt-api.md`; `power_borrow` is the
borrow flag, powerseq does not read it). The hold applies in any phase.
While it is set, watch changes only re-baseline and `idleDecision` returns nothing (no
standby, wake or idle shutdown; operator `start`/`stop` still work). When the
hold ends, `settleUntil` restarts (`settle_s`) so the readback step from
switching borrowed power back off does not wake the station, and both idle
clocks restart (`holdEndedAt` in the running-phase standby check and in
`lastActivityLocked`, as for the session hold: watch changes during the hold
are not counted, so without the restart the first settled tick after a long
maintenance would enter standby, and a maintenance hold can outlast
`shutdown_minutes`). After a broker (re)connect `idleDecision` waits
until the ant-mode `/state` is re-delivered or 3 s pass (`SetBrokerOnline`
arms it; OnConnect sets the broker online before it subscribes). Empty/no retained
state = no hold; malformed = keep the last known hold + Error; `/status`
offline does not clear a valid hold. powerseq never locks other slots and
antmode does not change powerseq phases.
**Idle shutdown** (optional `[idle] shutdown_minutes`,
default example 120, + `[[idle_shutdown]]`): still in `standby` that long after
the last activity (antennaselect `last_activity`, a watch, the last start/wake)
→ `stopping` → shutdown list + bwpc sleep → `idle` with
`/state.stop_reason=idle_shutdown`; only `start` revives it. The idle check
runs on the runner goroutine (1 s ticker), so it serializes with start/stop through `begin()`. Step kind `wol` sends the
magic packet (UDP broadcast; `RestrictAddressFamilies=AF_INET` covers it).
The optional `poke = "host:port"` then opens one TCP connection to that
address and closes it (3 s limit, the result is ignored, since 2026-11-22):
bwpc sleeps in Modern Standby (S0), where a magic packet does nothing but a
TCP connect wakes the PC (the NIC has "wake on pattern match"). The example
config pokes `192.168.1.197:3389` in the startup and wake steps. A
step that times out → `fault` + `phase=idle`; the slots driven so far remain in
whatever state the retained `/cmd` last set them (self-healing, no rollback).

**auto_start chain** (optional `[[auto_start]]`, the 75AUTO Start of
hf_console): `/cmd {"action":"auto_start","value":{"requester":"<device id>"}}`
runs `[[startup]]` (from `idle`) or `[[wake]]` (from `standby`) first, then the
chain list; from `running` the chain only. Progress is `/state.chain` (`state`
`running|ready|failed`, `step`, `fault`, `requester`, `ts`), separate from
`phase`: a chain step failure leaves the phase as it was, so standby keeps
working. The step name is the page's progress row (`station` while the startup
or wake runs; `bwpc`, `aethersdr`, `wsjtx`, `75auto` in the example), so
consecutive `[[auto_start]]` steps may share a name (`validateStepList`).
Refusals: `busy: <phase>` in a transitional phase, `antenna mode
storm|maintenance` (the ant-mode slot is read with standby or an auto_start
list), `busy: session active`, `auto_start not configured` — each writes
`chain.state=failed`; a second `auto_start` while a chain runs or is queued is
only logged and `chain` stays unchanged. Refusals decided in `AutoStart()` (paho
goroutine) set `chain` under `mu` and call `RequestRepublish`; the runner
publishes them (`serviceRequests`, also served inside `sleepCtx`, so a running
sequence does not delay them). The chain runs under its own context
(`chainCancel`); `request("stop")` cancels it directly, so the chain ends
`failed` `stopped by the operator` before the shutdown runs and no `ready`
follows (`endChain` turns a late ready into that failure). `beginAutoStart`
creates the chain context and sets `chainCancel` under the same `mu` section
that sets `chain.state=running`, and `endChain` clears `chainCancel` and
`chainStopped` under `mu` before it publishes, so no stop falls between them
and no stale stop latch refuses the next `auto_start`. A queued `auto_start`
that a stop overtakes is refused `stopped by the operator` (nothing sent). A
stop on a `ready` chain turns it `failed` `stopped by the operator` in
`begin("stop")`. The example chain uses `wait_state` options `fresh = true`
and `fail_value = "failed"` (fail at once); a `wait_state` fault names the
`<field>_error` sibling. A fresh wait accepts `value` or `fail_value` only
after a `/state` received after the step started showed a non-terminal value
(the actuator publishes `starting` first; `stateHist` keeps the recent
`/state` docs of fresh-wait slots so a `starting` replaced between two polls
still counts). A `cmd` step to the same slot right before the wait counts as
the step start (`lastCmd`). A plain `wait_state` is unchanged.
**Session hold** (`[mqtt] auto_op_slot`, default `auto-op`, `""` disables;
`auto_op_beat_s`, default 30): `hf/auto-op` `/state` `session.source=live` and
`session.state` `connecting|running` with a `/beat` or live `/state` younger
than the beat age (a retained `/state` is not a beat), a running chain, or a
ready chain for 30 min (`ChainReadyHold`) hold the standby and the idle
shutdown (`sessionHoldLocked` in `idleDecision`). Unlike `power_hold` it does
not block the wake: in `standby` an active session wakes the station (75auto
can start on bwpc without the chain). A `replay` session counts for nothing
(no hold, no PA standby, no `busy: session active`), the same rule 75auto
uses for its station hold. An accepted `auto_start` sets
`sessionHeld`; when the hold ends `sessionHoldEndedAt` restarts both idle
clocks (standby check and `lastActivityLocked`). **PA standby** (`[mqtt]
pa_slot`, default `pa`): a live `/state` edge from not active to
`connecting|running` sets `paStandbyPending`; the runner sends `set_mode
standby` to `hf/pa/cmd`, not retained, once per session. A retained `/state`
only re-baselines the edge (restart or reconnect during a session sends
nothing). The mqtt layer subscribes `hf/auto-op/state` itself (it also feeds
`SetState` for the `75auto` row's `wait_status`) and `/beat`.

**Phase persistence** (`internal/seq/persist.go`, top-level `state_file`,
default `/var/lib/powerseq/state.json` in the unit's `StateDirectory=powerseq`;
`""` = off): the phase survives a deploy, crash or power cut. Saved: phase,
step, fault, stop_reason, the auto_start `chain` and the idle clocks
(`runningSince`, `standbySince`, `lastWatch`, `holdEndedAt`,
`sessionHoldEndedAt`). A chain that was `running` is restored `failed` with
`interrupted by a powerseq restart` (never resumed). Written atomically (temp file in the same dir,
fsync, rename, dir fsync) on the runner goroutine only: every phase/step
change at once (`begin()` writes the transitional phase **before** the first
step runs), clock-only changes (set on the paho goroutine) from the idle tick
at most every 10 s, and a final flush when `Run` exits (main waits up to 5 s
for the runner after SIGTERM). Restore in `New`: `idle`/`running`/`standby`
come back as they were, clocks included — so a station that was `running`
before a deploy still enters standby, and the idle-shutdown deadline stays
where it was. A transitional phase (`starting`/`stopping`/`entering_standby`/
`waking` — only after a kill, a SIGTERM aborts the sequence itself) becomes
`idle` + `fault "<step>: interrupted by a powerseq restart (<phase>)"`: **not**
re-run (half-done is unknown-done), nothing switched, the same end state as an
in-process abort; the operator recovers with `start` or `stop`. `standby`
without a `[[standby]]` config → `idle` + fault. Missing/corrupt file → `idle`
+ Error log. A restart never emits a `/cmd`. After a restore watches
re-baseline (`settleUntil` = now + `settle_s`), and the idle shutdown waits for
the activity slot's retained `/state` (`idleDecision` needs it: its
`last_activity` is part of the clock). The ant-mode `power_hold` is not saved —
its retained `/state` is re-read on connect (3 s wait).

**Concurrency:** the paho message handlers run on paho's dispatch goroutine and
only do a quick mutex update + (for `/cmd`) a non-blocking send to the
sequencer's `cmdCh` — they **never publish**, so they never block (the stationa
memory: a paho handler must not call a blocking `Publish`). The runner goroutine
does all the `/cmd` emission + `/state` publishing; blocking the runner in a
liveness wait is safe — it is never a paho handler. `Sequencer.mu` guards the
status/state maps, the broker-online flag, and phase/step/fault.

**Busy guard:** `start` is honored when `phase=idle` (startup) or
`phase=standby` (= wake); `stop` when `phase=running`, `phase=standby` or `phase=idle` — the shutdown is an idempotent teardown that
can only de-energize (on a station that is already off the PC steps are
skipped through `skip_if_state`, so it ends without a fault), and it must not depend on the `fault` latch: a missing
or corrupt state file loses it, and stop is then the only teardown path for
the still-energized slots a faulted sequence left behind (no rollback by
design). The guard is checked twice: once in `request()`
(a fast-path drop so an obviously-busy command never enqueues) and again
authoritatively in the runner's `begin()` (under `mu`, atomically transitioning
phase) — the re-check closes the TOCTOU window between `request()`'s phase
read and the runner's phase transition, so two rapid same-type commands can't
both replay the full sequence. A command that arrives mid-sequence is dropped
(logged).

---

## MQTT topics

```
muehle/hf/power-seq/meta     retained  birth certificate (capabilities + expose)
muehle/hf/power-seq/state    retained  { phase, step, fault?, stop_reason?, chain?, ts }
muehle/hf/power-seq/status   retained  online | offline (LWT — the service)
muehle/hf/power-seq/cmd      not retained   start | stop (operator one-button) | auto_start
```

`/cmd` is **not retained** (a one-shot operator command; a stale retained
`start` replaying on service restart could re-energize the station
unexpectedly). It is also **subscribed at QoS 0** so the broker never queues a
`/cmd` for replay. Every received `/cmd` and every phase change is logged at
Info. The MQTT session is **clean** (`CleanSession=true`): all inputs are
retained and replay on each subscribe. The persistent session it replaced
stopped receiving every QoS-1 message on the HA broker (then the station broker) on 2026-10-18 (only
the PLC's QoS-0 bridged topics arrived), so `hf/radio`/`hf/pa` were never seen
and cold starts timed out. A wait timeout now names what was seen, e.g.
`wait-radio-online: timeout (hf/radio status=none state=none)`. On (re)connect the runner re-publishes the retained
`/state` (in addition to `/meta` and `/status=online`) so a broker wipe that
drops retained messages restores an idle sequencer's `/state`. The controlled
slots' `/cmd` (which the sequencer *emits*) **are** retained — power slots and
the remote-on slots hold steady-state intent. See
`docs/powerseq-mqtt-api.md` for the full on-the-wire contract, including the
watched topics it subscribes.

---

## Configuration and secrets

Config is TOML (`/etc/powerseq/config.toml` by default, or `-config <path>`):
the sequencer's own address (site/station/slot), `[timing]` (network delay,
step timeout, shutdown stagger) and the phase `state_file` (default
`/var/lib/powerseq/state.json`, no migration needed). The MQTT password is **not** in the TOML — it
is loaded from an `EnvironmentFile`:

```bash
# /etc/powerseq/powerseq.env  (0600, owned by powerseq user)
POWERSEQ_MQTT_PASSWORD=<password>
```

The systemd unit contains `EnvironmentFile=/etc/powerseq/powerseq.env`. Env
overrides: `POWERSEQ_MQTT_BROKER`/`_CLIENT_ID`/`_USER`/`_PASSWORD`/`_SITE`. See
`../docs/conventions/config-and-secrets.md`.

---

## Deployment

Target: Raspberry Pi **scmino** (`192.168.1.178`, user `io`) since 2026-10-18.
The shari copy (`192.168.1.139`) is disabled, not removed (rollback). Never run
both: they share the client_id and the one-button `/cmd`.

```bash
./deploy.sh              # cross-compile, ship, install as a hardened systemd service
```

Config is seed-once, with one exception: **config migrations**. When a release
needs a new config section, `migrate-config.sh` (run by `deploy.sh` on the
target) adds it to the existing `/etc/powerseq/config.toml` in place. It is
idempotent, backs the file up first (`config.toml.pre-migrate-<ts>`) and the
migrated file must pass `powerseq -check` with the new binary before the
service is stopped — otherwise the backup is restored and the deploy aborts.
Migrations: 1. idle shutdown (`shutdown_minutes`, env `SHUTDOWN_MINUTES`
default 120, + `[[idle_shutdown]]` = the live `[[shutdown]]` without its
shack PC steps (wol, anything on `power/shack-pc*`) + bwpc sleep);
2. auto_start chain (`[mqtt]` `auto_op_slot`/`auto_op_beat_s`/`pa_slot` + the
example `[[auto_start]]` list; its bwpc `wol` step copies mac/broadcast/poke
from the live `[[startup]]` wol step, so the real MAC stays); 3. PC shutdown
on stop (the five `pc-*` steps appended to `[[shutdown]]`, same MAC copy;
deploy winpc-power-bridge with the `shutdown` action first); 4. PC first on
start (`[[startup]]` reordered to `pc-mains-on`, `pc-mains-settle` 10 s,
`pc-boot`, `psu-on`; `psu-settle` dropped; skipped when the live list has
no `psu-on` < `psu-settle` < `pc-boot`).
Migrations are sticky: each one that ran, or whose section was already
there, leaves a `# migrated: N` comment line at the top of the config, and a
migration with its line present never runs again, so a section the operator
removed (for example the idle shutdown) is not added back by the next deploy.
Keep those lines. A config from before them gets them on its next deploy (a
comment-only change, backed up and validated like any migration).
Add future migrations to that script as their own idempotent block, with its
own marker number.

The unit is hardened like tgxl-tuner-bridge (network-only):
`ProtectSystem=strict`, `PrivateDevices=true` (no serial devices),
`RestrictAddressFamilies=AF_INET AF_INET6`, `MemoryMax=256M`, `TasksMax=64`.
Its only writable path is `StateDirectory=powerseq` (`/var/lib/powerseq`,
owned by the service user) for the phase state file. The first start after a
deploy that adds persistence logs one Error (state file missing) and starts
`idle`, like before; from then on restarts keep the phase.
See `../docs/conventions/deployment.md`.

---

## Station model and shared conventions

Shared documentation lives in `../docs/` (this component is a subdirectory of the stationa monorepo).

| Document | Path |
|---|---|
| Station integration model (§4 `sequencer` role, §7.1 `hf/power-seq` slot + the startup/shutdown sequence) | `../docs/station-integration-model.md` |
| Config and secrets convention | `../docs/conventions/config-and-secrets.md` |
| Deployment convention | `../docs/conventions/deployment.md` |
| Bridge-naming convention | `../docs/conventions/naming.md` |

This project implements the `muehle/hf/power-seq` slot and must conform to those
conventions. Component-specific schema lives in `docs/powerseq-mqtt-api.md`.