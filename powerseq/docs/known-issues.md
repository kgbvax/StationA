# Salvage: powerseq.md
> Extracted from PRD/03-components/powerseq.md (2026-09-03) before PRD deletion. Prose is verbatim PRD text unless marked.

## [defect] Deploy seed config omits the step lists — first deploy crash-loops

The config file that the deploy script seeds on a fresh device holds `host`, `location`, `[mqtt]`, `[timing]`, `[log]`. It has **no `[[startup]]`/`[[shutdown]]` step lists**, which validation needs. A first-deploy service therefore crashes at startup with `at least one [[startup]] step is required`. With `Restart=on-failure`/`RestartSec=5`, it crash-loops until an operator hand-adds the step lists from the example config. The example file has them. The seed generator does not copy them. **A re-implementation must ship a full seed config (or a built-in default sequence) so a fresh deploy boots green.**

Code-check verdict (2026-09-03): **still open** — `powerseq/deploy.sh` (the `SEED_CONFIG` heredoc, ~lines 100–128) emits only `host`/`location`, `[mqtt]`, `[timing]`, `[log]`; no step lists.

## [decision] Seed mechanism choice

Full step lists in the seed config vs. built-in default sequence — both resolve the crash-loop above. The deployed system has neither. The fix needs one deliberate choice.

## [defect] No cancel of an in-progress sequence

There is **no cancel command**. A `stop` issued during `starting`, or a `start` during `stopping`, is silently dropped (logged at warn). An operator who wants to cancel must wait out the current run (up to roughly 30 s + 3 × 120 s worst case with default timeouts) or fault it indirectly. The deployed system documents this as *intent*, not as an oversight. A change there is a deliberate contract change, not a bug fix.

Code-check verdict (2026-09-03): **still open** — `powerseq/internal/seq/seq.go` `begin()` only honors `start` from `phase=idle` and `stop` from `running`/`idle+fault`; no cancel path exists.

Update 2026-10-23: still open (no cancel). `begin()` now honors `start` from `idle`/`standby` and `stop` from `running`/`standby`/`idle`.

## [decision] Cancel support

Keep the drop-on-busy contract, or add an explicit cancel command that safely runs the shutdown list from wherever startup stands? Any change is deliberate, not a fix.

## [defect] The sequencer drops `stop` from `idle` without a fault

Even when the station is fully hot. That can happen when an operator started it by hand, or when a previous process lifetime did. There is no way to shut it down through the sequencer.

Code-check verdict (2026-09-03): **still open** — same `begin()` guard in `powerseq/internal/seq/seq.go`: `stop` is honored only from `running` or `idle` **with a fault**.

Update 2026-10-23: **fixed** 2026-09-18 (e860506) — `stop` is honored from `idle` with or without a fault (idempotent teardown, de-energize only).

## [decision] Unconditional `stop`

Whether the sequencer must honor `stop` from `idle` regardless of fault state, closing the hand-started-station hole above.

## [defect] Fire-and-forget publishes on connect

`/status` and `/meta` publishes on (re)connect go out with no log line and without a bounded retry. A failure there is invisible. Only the `/state` republish goes through the bounded publisher.

Code-check verdict (2026-09-03): **still open** — `powerseq/internal/mqtt/client.go` `OnConnect` publishes `online` and `/meta` with plain `cl.Publish(...)` (no `WaitTimeout`, no error logging); only the `/state` republish routes through the bounded `Publisher`.

## [defect] Stale subscriptions accumulate across config changes

With a persistent MQTT session (`CleanSession=false`), changing the config (and thus the derived subscription set) re-subscribes on top of the old session. Subscriptions for slots no longer referenced are never unsubscribed, so the broker keeps delivering (and the sequencer keeps discarding) their messages until the session is reset.

Resolved 2026-10-18: the session is clean (`CleanSession=true`), so every connect starts with only the current subscription set. Same change fixed the live failure where the resumed persistent session received no QoS-1 messages at all.

## [defect] No self-watchdog

There is no metric or heartbeat beyond `/status`. A wedged-but-connected process (for example a deadlocked runner) stays undetected on the bus.

Code-check verdict (2026-09-03): **still open** — no watchdog/heartbeat mechanism exists in the code.

## [defect] Legitimate operator double-presses log at warn

The fast-path guard logs a normal repeated `start` at warn level. This puts noise into the log.

Code-check verdict (2026-09-03): **still open** — `powerseq/internal/seq/seq.go` `request()` logs `cmd %s ignored: phase=%s fault=%q` at warn for the benign fast-path case.

## [defect] `stop` on a station that is already off ends in a fault (fixed 2026-12-21)

`stop` is accepted from `idle` (idempotent teardown). The PC teardown at the end of `[[shutdown]]` still ran `pc-wake` and `wait-pc-online` (180 s): with `power/shack-pc-mains` already off, bwpc cannot wake, so a second stop (or a replayed console press) spent 3 minutes in `stopping`, refused `start`, and ended `idle` with `fault="wait-pc-online: timeout ..."`.

Fixed: the step option `skip_if_state = { slot, field, value }`. The four PC steps (`pc-wake`, `wait-pc-online`, `pc-shutdown`, `wait-pc-off`) carry `skip_if_state = { slot = "power/shack-pc-mains", field = "power", value = "off" }`. A step is skipped only when the slot is live (`/status` online, `device_online` not `false`) and the field matches. A mains bridge that is offline, or a device link that is down, skips nothing, so a station that is on keeps the full guard. Migration 5 of `migrate-config.sh` adds the lines to a deployed config.

## [decision] PC mains cut: positive power-off check (2026-12-21)

Before 2026-12-21 the stop cut `power/shack-pc-mains` after `wait-pc-off` only: the agent `/status` offline, held 150 s. The agent goes offline when the user session ends, early in the Windows shutdown, so that hold does not prove the PC is off. Windows can still be busy after the logoff (services stopping; update servicing, if this shutdown path applies updates, which is not confirmed for `ExitWindowsEx(EWX_POWEROFF)`). Cutting the mains then is a hard power-off.

Decision: a positive check, kept fail-safe.

- shelly-power-bridge publishes `/state.apower` (whole watts) for Gen2+ plugs (the shack-pc-mains plug is a Plug S Gen3).
- powerseq `wait_state` has two new options: `below = <number>` (the field is a number below this, instead of `value`) and `absent_ok = true` (a slot that is not live, or a `/state` without the field, passes the step with a warning).
- `[[shutdown]]` has `wait-pc-power-off` between `wait-pc-off` and `pc-mains-off`: `apower` below 10 W, held 20 s, timeout 600 s, `absent_ok`.
- If the PC keeps drawing power, the step times out, the stop faults and the PC mains stay on (no hard power-off). The operator sees the fault with the reading (`apower=<W>`) and runs `stop` again later.
- If the signal is missing (an older shelly-power-bridge, the mains bridge offline, the plug offline), the step passes and the 150 s offline hold stays the guard, as before. The check never blocks a stop because of a missing signal.

Open: the 10 W threshold is not measured. Read `/state.apower` of `power/shack-pc-mains` with bwpc shut down (standby draw with Wake-on-LAN armed) and set `below` above it, with a margin, before relying on the check. It also needs the Shelly to send a status announce when the draw falls (Gen2 "Generic status update over MQTT"); verify on the first live stop.

## [decision] Hold and timeout of wait steps are validated (2026-12-21)

`hold_ms < 0` made a wait edge-triggered (on `wait-pc-off` that removed the 150 s guard of the mains cut), and a hold equal to or longer than the step timeout could never pass. Both passed `powerseq -check`. `Validate` now rejects a negative `hold_ms` and a hold (explicit or `[timing] default_hold_ms`) that is not shorter than the step timeout (explicit `timeout_s` or `[timing] step_timeout_s`).

## Notes on items dropped as fixed or duplicated (not salvage-worthy)

- `wait_state` trusting an arbitrarily old `/state` snapshot — **fixed**: `powerseq/internal/seq/seq.go` now requires the target's `/state.device_online` to not be `"false"` (absent field does not block), with a regression test in `seq_test.go`.
- Doc lag (`stop` honored only from `running`) — live docs (`powerseq/CLAUDE.md`, `docs/powerseq-mqtt-api.md`) now match the code's `idle+fault` behavior (since e860506, 2026-09-18: `idle` with or without a fault).
- Broker migration to shari (`192.168.1.50` → `192.168.1.139`) — historical. The shari-local broker was never deployed (shari runs no mosquitto). The station broker is Mosquitto on scmino; powerseq runs on scmino and `deploy.sh` seeds `tcp://127.0.0.1:1883` (that broker).
- QoS-0 own-`/cmd` + non-retained rationale, busy-guard truth table, step-kind schema, timing defaults, topic tables, deployment knobs — all covered by `powerseq/CLAUDE.md`, `powerseq/docs/powerseq-mqtt-api.md`, and the station-wide convention docs.
- Station-wide question on `device_online` explicitness — resolved in practice: flexbridge states `device_online` is always present (true/false).