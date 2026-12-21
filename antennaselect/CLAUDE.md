# CLAUDE.md — antennaselect

antennaselect is the **antenna-selection reconciler** for the HF station. It implements the
`muehle/hf/antenna-select` logic slot (integration model §5, §7.1). It has **no device**:
it subscribes to state (radio, station, switch, antenna mode, operator), applies a priority
ladder over a wiring map and band policy, and emits one intent stream to the `ant-switch`.

Runs on `scmino` (since 2026-10-12; was `shari`).

> **Status: live on `scmino`** as the systemd unit `antenna-select` (deployed and
> grounding observed live since 2026-08-28; manual stand-down 2026-09-23; `unknown`-band
> hold 2026-10-10). Antenna-mode lock tier deployed 2026-10-22 per the PR #24 rollout
> (antmode unit live on scmino 2026-10-23; antenna-select binary version not checked).

---

## Commands

```bash
go build ./...                 # build
go test ./...                  # all tests
go test ./internal/reconcile   # decision-logic tests (the important ones)
go vet ./... && gofmt -l .     # vet + format check

# Run locally against a broker (no hardware needed — it is pure logic over MQTT)
go run ./cmd/antennaselect -config ./config.example.toml
go run ./cmd/antennaselect -broker tcp://192.168.1.178:1883    # broker via flag
```

## Layout

| Path | Purpose |
|---|---|
| `cmd/antennaselect/main.go` | entry point: config load + flag overrides, connect, run |
| `internal/config` | TOML config (`state_dir`, `[mqtt]` incl. `ant_mode_slot`, `[wiring_map]`, `[band_policy]` incl. `alternates`, `[band_follow]`, `[pa_follow]`, `[tuner_follow]`) + `Validate()` |
| `internal/reconcile` | **the heart** — priority ladder (§5), cold-switch sequencing (§6), band-follow + PA/tuner bindings (§7); pure logic, fully unit-tested |
| `internal/mqtt` | thin bus layer: subscribes to inputs (§8), feeds the reconciler, emits its actions |
| `docs/antenna-select-mqtt-api.md` | **authoritative** slot contract + decision logic |
| `config.example.toml` | wiring map, band policy, ladder |

The `[priority]` section in the example config is documentation only — the ladder order is
fixed in code (`internal/reconcile`).

## Deploying to scmino

`deploy.sh` cross-compiles for `linux/arm64`, copies the binary + systemd unit + seed
config to `scmino`, and installs the `antenna-select` service (seed-once; see
`../docs/conventions/deployment.md`). antennaselect is pure logic over MQTT — no serial
device, no HTTP server — so the unit carries no `DeviceAllow`/`SupplementaryGroups`.

```bash
./deploy.sh                                      # defaults: scmino, broker tcp://192.168.1.178:1883 (scmino station broker)
MQTT_PASSWORD=... ./deploy.sh                    # seed the password on first deploy
ssh io@192.168.1.178 'journalctl -u antenna-select -f'
```

The seed config bakes the Mühle wiring map and band policy (matching
`config.example.toml`); the MQTT connection details, `location`/`host`, the
`[band_follow]` controller map (`resource`/`slot`), and the `[tuner_follow]` binding
(`resource`/`resources`/`slot`/`atu_bands`, and `resource_bands` for `resource`) are env-overridable. After the first deploy, edit
`/etc/antenna-select/config.toml` on the device — `deploy.sh` will not overwrite it.


## The rules that must not drift (integration model)

- **React to state, emit intent** (§1). Never assume a `select` took — confirm via
  `ant-switch/state`.
- **Ladder order is fixed**: lock > manual-standdown > idle > operator > auto (§5). `mode` is
  *derived* (`manual` iff a hold is active), never a separate switch. The `manual` /cmd
  request is the operator stand-down (tier 0): the reconciler resolves nothing and emits
  nothing — it must **never** move the antenna automatically while in manual (hard
  requirement; includes idle grounding and all follow bindings).
  That includes a restart: after every (re)subscribe the client emits nothing until its
  own retained `/cmd` is known (its first message, or 2 s with none; `cmdPending` in
  `internal/mqtt/client.go`). Before this gate the retained radio replay moved the
  switch before the retained `manual` arrived (2026-12-04).
- **The antenna-mode lock outranks manual** (`hf/ant-mode` storm/maintenance, read via
  `shared/antmode`; contract `../antmode/docs/ant-mode-mqtt-api.md`): `lock.ground` →
  target `off`, source `lock`, even in manual — the one automatic move manual does not
  block. While locked: no `ant-ctrl` band-follow, no tuner follow; PA band-follow
  continues (band memory only, behind the grounded switch; not in manual).
  The lock is **not activity** (never touches the idle clock / `last_activity`). On
  unlock the follow dedup is reset so the unchanged frequency is re-sent — the only path
  that re-extends the Ultrabeam; until `ant-ctrl/state` shows the elements out, an RCU-06
  `device_online` false→true edge (still `retracted`) re-sends it again (ultrabridge
  drops a frequency it cannot deliver), and a controller that reports itself online,
  `retracted` and unlocked (`lock` "") for 15 s re-gets it once (the frequency was
  refused under a stale lock — mirror replay order). No retained ant-mode state = normal; malformed = keep
  last known + Error; `ant-mode/status` is not consulted (a dead owner never unlocks).
- **Cold-switch sequencing** (§6): the ant-switch is `hot_switch: false`. Do not move the
  port under TX — wait for RX, emit `select`, confirm via `selected` (`settled`-gating is
  backlog, lands with antswitchbridge). A switch that keeps reporting another port (offline
  with a stale retained `/state`; `ant-switch/status` is not read) gets the `select` again at
  most every 30 s (`selectResendInterval`), with one Warn per streak. Enforcement is hardware; the reconciler owns
  ordering only, never the enforcement path.
- **Never trust retained state for safety** (§10): act on `radio/state` only when the
  radio is online — `radio/status` (broker LWT, bridge liveness) `online` **and**
  `radio/state.device_online` (radio-link liveness) `true`. `/status` alone is not enough:
  it stays `online` while flexbridge is up but the radio link is down, which is exactly when
  `radio/state` carries a stale/empty `band` (reconnect Reset). An empty `band` holds the
  last selection; only a known-but-unmatched band (160m, `gen`) reaches the `fallback`.
- **Idle overrides operator** (§10): station-inactive beats an operator port hold
  (walk-away safety). Documented, deliberate. The `manual` stand-down is the one
  exception (tier 0 > tier 1): idle grounding is itself an automatic move.
- **Band choice** (`[band_policy.alternates]`, `internal/mqtt/choice.go`): 30m and 40m default
  to the vertical (port3); the operator may choose the fan dipole (port6) with the one-shot
  `/cmd` `{"choose": {"band", "port"}}` (hf_console). Auto tier only, that band only;
  stored in `/var/lib/antenna-select/band-choice.json` (`StateDirectory=`), so it survives
  band changes and restarts. `/state.band_choice` shows it while on that band.
- **Unmatched bands** (incl. 160m, `gen`) → `fallback` (fan-dipole via ATU; §11 item #1).
  `""` and `unknown` are flexbridge's no-information states (reconnect, 0 Hz) — they
  hold the last selection and emit no PA/tuner follow; resolving `unknown` to the
  fallback flipped the antenna on every radio reconnect (fixed 2026-10-10).

---

## Known dependencies / residuals

- The station `activity` flag is **inferred** by this reconciler (not operator-set): a
  `freq_hz` change or `tx == "tx"` on a live radio link marks `active` (a link drop and
  reconnect, `freq_hz` → 0 → back, does not); after `[idle].timeout_minutes` (default 30)
  with neither, it marks `inactive` and resolves `target = off` (walk-away lightning
  protection). No dedicated override command, but an operator **hold is presence**: a
  non-empty non-`auto` `/cmd` request resets the idle clock, so a hold doubles as a manual
  re-arm while the radio is down (tier 1 would otherwise override it there);
  `[idle].timeout_minutes` later, tier 1 retakes the antenna.
- **Station holds** (`[idle].hold_slots`, `internal/mqtt/hold.go`): a sibling slot's
  expiring `station_hold` (bmrec's HF lab, slot `recorder`; 75auto, slot `auto-op`, while a session connects or runs) is presence while live
  (`/status` online, `hold_until` in the future, received < 10 min ago); the idle timeout
  runs from when it ends. Anything malformed is no hold. Never above the lock tier.
- 30/40/60/80/160m on the fan dipole, and 30m on the vertical, need the ATU; the
  `[tuner_follow]` binding (`resource` + `resources`: fan-dipole, vertical) engages
  the `hf/tuner` ATU in-line for those bands and bypasses it otherwise. The fan dipole
  has its own band list in `[tuner_follow.resource_bands]`, the vertical uses `atu_bands` (integration model
  §7.1 soft binding `tuner.set_inline ← band_policy`), closing the former §10 residual.
- The tuner intent waits for RX, and the reconciler re-sends it (3 s apart, at most 3 times,
  within 2 min) while `<tuner>/state.inline` differs. The TGXL can miss a single
  `set_inline` (2026-12-07: the ATU stayed in line on the vertical on 40m). After the window
  the reported state stands, so an operator press in hf_console is not fought.
- This reconciler is a coordination single point (§10): if it dies, band-follow, tuner
  inline-follow, and antenna selection stop and the station degrades to manual —
  acceptable only because safety is hardware. Consider supervision/restart and an
  explicit "reconciler offline" indication.

---

## Station model and shared conventions

Shared docs live in `../docs/` (this repo is a subdirectory of the `stationa` meta-repo).

| Document | Path |
|---|---|
| Station integration model | `../docs/station-integration-model.md` |
| Config and secrets convention | `../docs/conventions/config-and-secrets.md` |
| Deployment convention | `../docs/conventions/deployment.md` |
| Canonical band/mode reference | `../docs/conventions/band-mode-reference.md` |
| MQTT schema template | `../docs/templates/mqtt-schema.md` |
