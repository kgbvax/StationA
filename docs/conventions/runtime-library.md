# Runtime-library constraints (salvaged from the PRD)
> Salvaged from PRD/03-components/common-runtime-library.md + PRD/01-architecture.md (2026-09-03) before PRD deletion. Prose is verbatim PRD text unless marked.
> *Update 2026-10-23:* stale facts in the PRD prose were corrected in place to match the code: scope rules (`shared/logging`), reference queue capacities, the re-seed exception, the clean-session split, the device_online form, REQ-RT-7 backoff reference, the REQ-RT-9 ant-mode exception, the `CmdPayload` adoption note and the reference-shape line count. The verbatim PRD text is in `git log -p -- docs/conventions/runtime-library.md` (e18bc74).

## [requirement] Shared-library scope rules (what the library must and must not be)

**MUST** — The common runtime library provides exactly these behaviors, and nothing else:
abortable connect; inbound-message handler isolation through a bounded FIFO job queue with
one serialized worker; topic builders for the slot topic grammar; the structural
command-payload envelope; the connection-lifecycle pattern components assemble from it
(client ID, LWT, on-connect birth sequence, clean-session/retained-replay recovery,
reconnect-backoff ownership); and the station root log handler (`shared/logging`: slog
text to stderr, with the syslog priority prefix when systemd sets `JOURNAL_STREAM`, plus
the `Streak` one-Warn-per-outage helper; see logging.md).

**MUST NOT** — The library is *not* a shared MQTT client. It holds no broker address, no
credentials, no subscriptions, and publishes nothing itself. Every component constructs and
owns its own client, configured from its own config file.

**MUST NOT** — The library never touches secrets. Broker credentials flow only through
per-component configuration on the target host (0600 TOML files or supervisor environment
files). Any re-implementation must keep credential handling entirely outside shared plumbing.

**MUST** — Shared plumbing can be common across components; per-device logic cannot. One
component must never import another component's internal code — the only sanctioned
cross-component code is the common library.

**MUST** — The library defines no configuration keys and no defaults. It receives everything
as arguments: the already-configured client, the caller-created job queue and its capacity,
and explicit `site`/`station`/`slot` strings. Buffer sizes, timeouts, and cadences live in
components. The one exception is `shared/logging`, which reads `JOURNAL_STREAM` to detect a
journald stderr.

## [decision] Shared wire-contract code beside the runtime library (2026-10-22)

The scope rules above govern the *runtime* plumbing (`shared/mqtt`, `shared/schema`,
`shared/logging`). The `shared` module also holds **wire-contract code** for contracts
that more than one component speaks: `shared/pstrotator` (PstRotator UDP grammar plus a
reusable UDP listener that answers position queries; beamsteer, spid-ercm-rotator-bridge and
wrc-rotator-bridge use it through small Handler adapters), `shared/gs232` (the GS-232B TCP
server, used the same way by spid-ercm-rotator-bridge and wrc-rotator-bridge) and `shared/antmode` (a pure parser of the
`hf/ant-mode` lock read by wrc-rotator-bridge, ultrabridge, antennaselect, beamsteer and
powerseq). They follow the same MUST NOTs — no client, no broker, no subscriptions, no
config keys, no MQTT publishing, no secrets — and hold no policy: what a consumer does
with a parsed lock stays in the consumer. `shared/pstrotator` does do UDP I/O, on a bind
address and port the caller passes in. They exist so N consumers cannot drift apart on how
one contract is read.

## [requirement] Abortable connect: the ≤ 1 s bound

**MUST** — The component must be able to cancel a connect that is in progress. On a shutdown
signal, the in-flight connect call must return control to the caller promptly; a
re-implementation must keep the bound at ≤ 1 s. The return must happen whether or not the
broker is reachable or answering. Component shutdown MUST NOT depend on broker availability.

**MUST** — On cancellation, and on connect failure, the code must tear down the half-open
connection (disconnect the client) before it returns the error.

**MUST** — The library does no retry loop of its own. The component invokes connect once per
program start (or once per an outer retry loop it owns). The component configures automatic
reconnection *after* a successful connect on its own client.

Normative algorithm (stack-agnostic): start the connect on the fully pre-configured client;
await the outcome **concurrently** with the shutdown/cancellation signal — not as a blocking
call; outcome first (error → tear down, return the error; success → return success);
cancellation first (tear down, return the cancellation error). The wrapper must make the
*caller* prompt even if the underlying client library's connect is itself uncancellable —
abandon the stuck connect, because the process exits anyway.

## [requirement] Handler isolation: bounded queue, single serialized worker

**MUST** — An inbound MQTT message handler MUST NOT block on the messaging client's delivery
thread. It MUST NOT publish. It MUST NOT do device input or output. It MUST NOT do long work
there. A handler does at most cheap state capture and a non-blocking submit to the
component's job queue. Inline state capture inside the handler is legal only if it is
provably non-blocking and the queue stays the only publish path. This rule is
library-independent. Rationale: a blocked dispatch thread stalls all inbound delivery; with
the retained-message replay burst immediately after connect the component deadlocks after
the first message.

**MUST** — Submit must be non-blocking. When the queue is full, the queue drops the work
item, and the submit call returns immediately. Submit must never block, never error, never
panic. A blocking submit reintroduces the handler-deadlock incident through the back door.

**MUST** — Exactly one worker must drain the queue; each component (or each slot/client a
multi-slot component fronts) uses one queue and one worker. The worker serializes all state
mutation and publishing strictly FIFO, in submission order among items that were not
dropped. Reconciler-style consumers depend on this: their idempotency and decision logic
require strictly sequential, ordered updates. Do not fan out to a pool of workers.

**MUST** — The worker must stop cleanly on either exit condition: (a) the component's
cancellation token fires, or (b) its owner closes the queue. Receiving "closed" must stop
the worker without invoking an empty/nil work item and without hanging. (Guards a real
path: an owner that closes the queue on an early-return failure path that is not a
cancellation.) A queue item can assume nothing about delivery: no requeue, no
acknowledgment, no retry, no error reporting. Keep queued work items small and
side-effect-ordered; a panicking work item typically kills the worker and the process.

Reference queue capacities (per-component defaults, any non-zero bound conformant): 256 for
the reconciler, the antenna-controller bridge, the discovery renderer, the UHF radio
bridge and the UHF az/el rotator bridge; 64 for the power-plug bridge, the shack-PC agent,
antmode and beamsteer; 32 for the HF radio bridge, the logger-spot bridge and the vhfcam
overlay; 1024 for testui; 4096 for stationportal. The antenna-tuner, PA and HF-rotator
bridges run their own private bounded command queue of 8 items with one worker.

## [requirement] Drop-on-full recovery argument and its limit (change-only publishers)

The recovery argument, which any implementation MUST keep valid:

- Every input a component subscribes to is a **retained snapshot** topic (`…/meta`,
  `…/state`, `…/status`). The owner re-announces it on every change, on its own reconnect
  (retained replay to fresh subscribers), and/or on its own periodic heartbeat. So a dropped
  message is re-armed by the next announce of the same snapshot.
- **Limit (a real incident):** the argument holds only for inputs that eventually
  re-announce. A publisher that announces *only on change* never re-arms a drop. Live
  instance: the radio bridge published its `/state` only when a field changed, starving its
  consumers during radio-idle-but-healthy periods (antenna-select's recovery after an
  idle ground, for example).
- Therefore: any component that serves its state with a heartbeat MUST republish
  periodically; any consumer whose inputs are change-driven (not retained-snapshot-replayed)
  MUST NOT rely on the drop-on-full queue alone for correctness.
- Changing the state model away from single retained snapshots (per-field or delta topics)
  breaks the recovery argument entirely. The retained-snapshot model is a precondition for
  drop-on-full.

Code-check verdict: flexbridge now carries a 5 s `/state` heartbeat
(`Bridge.StateHeartbeat`, `DefaultStateHeartbeat = 5 * time.Second` in
flexbridge/internal/bridge/bridge.go) —
fixed in code at flexbridge/cmd/flexbridge/main.go:112 (0f79130, 2026-08-29) and deployed
(flexbridge has run on scmino since 2026-10-12).

## [requirement] Re-seed input state from retained replay on every reconnect

**MUST** — Every component MUST be able to re-seed its whole input state from retained
messages on every (re)connect. This is the recovery model that makes drop-on-full and
reconciler restarts survivable: a stateless consumer re-derives everything from the
retained replay of its inputs.

- **Stateless logic consumers** (the reconciler is the reference case) must re-seed all
  input state from retained replay on every (re)connect. The normal way is a **clean
  session**: with a persistent session the broker resumes existing subscriptions and does
  NOT replay retained messages for them, so the consumer can wake with empty inputs and
  never resolve. With a clean session, every (re)connect re-delivers the retained
  `state`/`status`/`meta` of every subscribed slot; messages published during a brief
  offline window are missed — acceptable for a stateless consumer.
- One deployed exception: the discovery renderer (hadiscovery) is a stateless logic
  consumer on a persistent session; it resubscribes unconditionally on every connect, and
  each subscribe packet makes the broker send retained messages for that filter again
  (testui, a non-slot passive consumer, does the same). The power sequencer used this
  pattern until 2026-10-18 (76b4cb6) and now uses a clean session. Its own `/cmd` stays
  QoS 0 so the broker cannot queue a one-shot start command while it is offline.
- **Device bridges** may use either session mode; their on-connect handler MUST (re)subscribe
  and their birth sequence MUST make them self-describing to fresh subscribers.

## [requirement] Clean-shutdown ordering (reference pattern)

1. Cancel the worker first (stops all queued work).
2. If the connection is open, publish a final retained `offline` on `<slot>/status` and
   disconnect with a short quiesce wait (a fixed wait that lets outbound packets leave
   before the socket closes). Reference values: 0 ms on the error and cancellation paths
   inside the library; 250 ms (reconciler, discovery renderer) or 500 ms (radio bridge,
   power-plug bridge) on the graceful-close path — non-normative shutdown-latency details.

## [requirement] Acceptance tests for any common-runtime re-implementation

1. Submitting to a full queue does not block (bounded-time assertion).
2. The worker runs queued items in order and exits when the cancellation token fires.
3. The worker exits cleanly — no hang, no nil-invocation — when its owner closes the queue
   independently of cancellation.
4. A cancelled/shutdown-signalled in-flight connect returns within ≤ 1 s of the
   cancellation signal even though the broker never answers, and the half-open connection
   was torn down. Hard pass/fail criterion.
5. Topic builders produce the exact strings of the slot grammar (`muehle/hf/radio`,
   `muehle/hf/radio/meta|state|status|cmd`, sibling `("muehle","hf","radio","state")` →
   `muehle/hf/radio/state`).
6. The command payload type round-trips exactly `{"action":"x","value":"y"}` and nothing
   else.

Topic-builder purity constraint (normative): the builders are pure concatenation with `/`
separators, **no validation, no trimming, no defaulting** — an empty part appears verbatim
(e.g. `("", "hf", "radio")` → `/hf/radio`). Defaulting and validation are each component's
config-layer job; a re-implementation may add validation as a non-silent startup failure,
but outputs for valid inputs are exact.

## [defect] Connect wrapper leaks a goroutine per interrupted connect

PRD evidence: the wrapper bridges the uncancellable paho connect wait with a goroutine +
select on ctx.Done; the goroutine blocked in the uncancellable wait leaks (one per
interrupted connect) until the client library's own TCP timeout ends the connect. Accepted
trade-off; the v1 library has no fix. A new stack must ideally make cancellation cancel the
actual connect.

Code-check verdict: still open — shared/mqtt/mqtt.go `Connect` spawns the goroutine with
`tok.Wait()` and no timeout/cleanup path on ctx cancellation.

## [defect] Queue drops have no telemetry beyond a log line

PRD evidence: drops were silent — no counter, no way for the submitter to distinguish
delivered from dropped; recommended fix was a visible drop counter plus rate-limited
warning while remaining strictly non-blocking.

Code-check verdict: partially fixed — shared/mqtt/mqtt.go `Enqueue` now logs
"[mqtt] jobs queue full: dropping job" (2026-09-03, motivated by a dropped retract leaving
its retained cmd armed to re-fire on reconnect); still open: no drop counter, no
rate limiting on the log line.

## [fixed] Clean stop left retained /status at "online"

A clean MQTT DISCONNECT suppresses the broker's will, so a bridge that only called
`Disconnect` on SIGTERM left its retained `/status` at "online" after a normal stop
(reported by opsotter, 2026-11-15). acom1200s-pa-bridge, flexbridge, shelly-power-bridge,
tgxl-tuner-bridge and wrc-rotator-bridge were affected. shared/mqtt.go `DisconnectOffline`
now publishes retained "offline" (QoS 1, 2 s bound) and then disconnects. Every bridge must
use it, or an equivalent publish, in its shutdown path in place of a bare `Disconnect`.
Test: shared/mqtt/mqtt_test.go TestDisconnectOffline*.

## [defect] Missing automated tests for two headline behaviors

PRD evidence: the reference's test coverage was minimal; the context-cancel-during-connect
path — the library's headline feature — had no automated test, and neither did the
worker-exits-on-close path.

Code-check verdict: still open — shared/mqtt/mqtt_test.go contains only
TestEnqueueNonBlocking and TestRunJobsRunsClosures (ctx-cancel exit); no test for the
closed-channel exit (acceptance test 3) and none for cancel-during-connect (acceptance
test 4). Separately, shared/schema/schema_test.go has only TestTopics (acceptance test 5);
no test round-trips `CmdPayload` (acceptance test 6).

## [unique] Incident-derived rationale for the three contracts

Three production incidents justify the contracts; any re-implementation that "simplifies"
them away reproduces the incidents:

1. **Uncancellable connect → SIGKILL.** The MQTT client's connect call blocks until the
   connect finishes and ignores cancellation; a bridge that received SIGTERM during a broker
   outage did not shut down and the supervisor force-killed it after its stop timeout. Hit
   the power-amplifier bridge live; the radio bridge carried the same latent risk.
2. **Handler deadlock → silent stop.** Inbound-message handlers running inline on the
   dispatch thread deadlock the dispatch loop when they call a blocking publish; the bridge
   silently stops consuming messages after the first one. Deadlocked the discovery renderer
   live; the antenna-selection reconciler carried the same latent bug before deployment.
3. **Wrong command-payload shape.** The antenna-tuner bridge originally parsed its command
   argument from a JSON key named after the action
   (`{"action":"set_inline","set_inline":"true"}`) instead of the station-wide `value` key —
   a live interoperability failure that motivated centralizing the envelope in the library.
   Adoption is partial: `shared/schema.CmdPayload` (string value) is decoded by
   acom1200s-pa-bridge, flexbridge, shelly-power-bridge and winpc-power-bridge.
   tgxl-tuner-bridge, beamsteer and antmode decode `value` as raw JSON
   (typed per action: tuner `set_inline` a bool and `tune` a string, beamsteer `aim` a
   number or numeric string, antmode `set_ant_mode` a string; antmode also reads `ts`).
   ultrabridge (value + freq_hz + ts), spid-ercm-rotator-bridge (value + ts) and powerseq
   keep local structs, and icom9700-radio-bridge takes action-only payloads. Some slots
   carry their argument under another key: wrc-rotator-bridge `set_az` uses `az`
   (declared in its `/meta` as `value_key`), and antennaselect's operator `/cmd` is
   `{"request": …}` with no `action` key (its `/meta` declares no actions). Neither one
   shared Go type nor the `value` key is universal on the bus.

(Short versions of all three live in shared/mqtt/mqtt.go and shared/schema/schema.go
package comments; the fuller rationale above is the design lineage.)

## [decision] Clean session: contradictory sources, still unresolved

The station integration document named the transport default "Clean session: No —
persistent session". The deployed code disagrees with itself: the reconciler (and, since
76b4cb6 on 2026-10-18, the power sequencer) sets clean session = **true** (a persistent
session does not replay retained messages for existing subscriptions; a stateless
reconciler would wake with empty inputs and never resolve), while the antenna-controller
bridge, the discovery renderer and the power-plug bridge explicitly set it **false**, and
the HF radio/PA/tuner/rotator bridges (flexbridge, acom1200s-pa-bridge, tgxl-tuner-bridge,
wrc-rotator-bridge) leave the paho default, which is clean session = true (paho v1.5.1
`NewClientOptions`); the UHF az/el rotator bridge (spid-ercm-rotator-bridge) sets it false
explicitly.

What must hold is the §re-seed requirement above; how each component achieves it (clean
session, explicit unsubscribe-then-resubscribe, or persistent session with unconditional
resubscribe) is the open decision. Resolved 2026-10-18 (76b4cb6): a power-sequencer comment
had claimed the persistent session itself replays retained values on reconnect. In MQTT the
replay comes from the unconditional resubscribe (each subscribe packet triggers retained
delivery), not from the session flag, and powerseq's comment now says so. It moved to a
clean session after a live failure: the HA broker stopped delivering QoS-1 messages to its
resumed persistent session. Relying on resubscribe-driven replay under a persistent session
can be semantically fragile, and still is for the components that do it (hadiscovery,
testui).

Code-check verdict: still open — the split persists in code (clean session = true:
antennaselect/internal/mqtt/client.go:194, powerseq (since 76b4cb6, 2026-10-18), antmode,
beamsteer, winpc-power-bridge, hf-mqtt-capture, vhfcam-restream, stationportal, plus
flexbridge/acom1200s-pa-bridge/tgxl-tuner-bridge/wrc-rotator-bridge through the paho
default; `SetCleanSession(false)`: ultrabridge, hadiscovery, shelly-power-bridge, testui,
spid-ercm-rotator-bridge, icom9700-radio-bridge, oscarwatch-sattrack-bridge;
the retired logger-spot-bridge was in this list too). The station-integration-model §8 now documents the
persistent-session/QoS-0-`/cmd` rules that came out of the 2026-09-03 offline-replay
incident, but the per-component session-flag choice is still not settled.

## [decision] device_online form: omitted-when-true vs explicit true

The integration model said (until 2026-10-23) the field is "omitted when true". Every
deployed Go device bridge publishes `device_online: true` explicitly. Consumers must
treat both forms as the same (absence = true), or the contract must mandate explicit true.
It is a bus-contract decision; the common library is affected only in that the two-layer
liveness model must be readable in both forms.

Code-check verdict (updated 2026-10-23): still open — the model's §3 template no longer
says "omitted when true"; it marks `device_online` optional with the form open and records
that every deployed Go device bridge publishes it explicitly (the ESPHome ant-switch omits
it). flexbridge asserts "device_online is always present (true/false)"
(flexbridge/internal/bridge/bridge.go:93). Consumers must treat a missing field as true
until the contract mandates one form.

## [decision] Ultrabeam antenna-switch port: 3 or 4 (station-wide)

Repo docs and tests say the Ultrabeam beam antenna is on antenna-switch port 3; the
antennaselect seed config and the console's antenna map say port 4. The live config on
shari (on scmino at `/etc/antenna-select/config.toml` since 2026-10-12) is authoritative
and was not read before this was recorded. Every document touching
the wiring must present port 3 or port 4 as an open decision pending on-device
confirmation.

Code-check verdict: still open on site. As seeded, the Ultrabeam is on port 4:
antennaselect/config.example.toml and antennaselect/deploy.sh seed `port4 = "ultrabeam"`,
and hf_console/lib/store/wiring.dart maps port4. Fan dipole port 6 and dummy load
port 1 as seeded. Port 3 remains only in the
antennaselect/internal/reconcile/reconcile_test.go fixtures and the Ultrabeam note in
stationportal/internal/inventory/inventory.toml. Resolution needs the live scmino config
(`/etc/antenna-select/config.toml`) or on-device confirmation; see docs/known-issues.md.

*Update 2026-10-23:* docs/station-integration-model.md and root CLAUDE.md now follow the
seed config (port 4 as seeded; on-site confirmation open), and the model's
passive-resources line says fan dipole port 6. The port-3 doc claim recorded
above is history (the fan-dipole port-2 claim is recorded in docs/known-issues.md).

## [decision] When to promote drop telemetry from recommendation to requirement

Silent drop-on-full was survivable in the current model because of the retained-replay
recovery argument; visible drop counters + rate-limited logging were recommended but not
required. The promotion condition: if the re-implementation keeps any change-driven
(non-replaying) input, drop telemetry must be promoted to a requirement — the
flexbridge `/state` heartbeat starvation was the live evidence that change-only inputs break
the drop-recovery assumption.

Status note: a log line now exists in shared/mqtt (see the defect section); a counter and
rate limiting do not, so the promotion question is still live for any future change-only
publisher.

## [decision] Heartbeat cadence for change-only publishers (pointer)

Each component spec fixes the live incident and demands: re-announce every consumed state
periodically, or give the consumer another liveness mechanism. The exact cadence (for
example ≤ 5 s radio-state heartbeat) lives in the per-bridge specs and the safety
requirements, not in the common library. The library takes no position on cadence.
(Reference value as implemented: flexbridge 5 s.)

---

# Runtime-library constraints from 01-architecture.md

*(Verbatim from PRD/01-architecture.md.)*
> Extracted from PRD (2026-09-03) before PRD deletion. Prose is verbatim PRD text unless marked.

## [requirement] REQ-RT-1..10 — runtime-library constraints (stack-independent)

These constraints exist because of production incidents with the reference stack's
MQTT client library (Eclipse Paho Go). But they are **stack-independent rules**.
Whatever messaging library an implementation uses, its threading and failure model
must satisfy them. The rationale quotes the live incidents.

1. **REQ-RT-1 (handlers never block or publish).** Inbound-message handler code must
   not block, do long work, or call a blocking publish on the messaging client's
   delivery thread. Handlers must only capture the message and enqueue work.
   *Rationale (live incident):* in the reference library, handlers run inline on the
   connection's dispatch thread. A handler that blocked on publish deadlocked the
   discovery consumer live after the first retained-message burst (the client
   deadlocks after the first message and consumes nothing further). The same
   latent bug existed in the reconciler before deploy.
2. **REQ-RT-2 (serialized single worker).** All state mutation and publishing for
   one component must run on exactly one worker, strictly FIFO, ordered as
   enqueued. The reconciler's deduplication and re-assertion logic depends on
   sequential, ordered updates. Do not fan out to a pool.
3. **REQ-RT-3 (bounded queue, drop-on-full, never block the delivery thread).** The
   handler→worker queue must have a bound. When it is full, the queue **drops the
   work silently** — a blocking submit can reintroduce REQ-RT-1 through the
   back door. This is safe only because of REQ-RT-5 (retained-snapshot replay):
   every dropped input gets a re-arm from the next change, or from the retained
   replay on reconnect.
4. **REQ-RT-4 (connect must be abortable on shutdown).** Process shutdown must
   interrupt an in-flight broker connection try within a stated small bound
   (the reference returns within milliseconds. Pick and pin a bound, for example
   less than 1 s, as an acceptance test), independent of broker reachability.
   On shutdown, the runtime must tear down the half-open connection on both the
   failure path and the cancellation path. *Rationale (live incident):* the
   reference library's connect call blocked, and ignored cancellation. A service
   that received a shutdown signal during a broker outage hung until the
   supervisor force-killed it (this hit the PA bridge live). A new stack must
   ideally make cancellation cancel the actual connect try, not just the caller's
   wait.
5. **REQ-RT-5 (retained-replay recovery).** On every (re)connect, a component must
   re-run its full birth sequence — publish retained `online` on `/status`,
   re-publish `/meta`, re-publish its retained `/state` snapshot, and re-subscribe
   to all inputs. The client's session semantics must re-deliver all retained
   input messages on every reconnect. A stateless consumer can then re-seed its
   inputs. Recovery after any outage is always "replay retained state and
   re-resolve", never "resume a persisted internal model".
   *Code-check note (2026-10-23):* inputs from other slots still re-seed from retained
   replay. Several components now persist their own state across a process restart,
   where no retained input can rebuild it: powerseq its sequencer phase and idle clocks
   (1cabf4a, `state_file`; a sequence in flight at the restart comes back as idle plus a
   fault, is never re-run and never emits a `/cmd`), antmode its mode state
   (`/var/lib/antmode/state.json`), ultrabridge the retract latch (471af95,
   `retract.json`) and wrc-rotator-bridge its finished-park record (12e173a,
   `park.json`). None of these restores re-runs a sequence or emits a `/cmd`. Whether
   REQ-RT-5 should be relaxed to allow such own-state persistence is an open decision for
   the owner.
6. **REQ-RT-6 (bounded publishes).** A publish must stay bounded in time (the
   sequencer uses a 10-second wait timeout), so a dead broker surfaces as an error
   and does not stall the component forever.
7. **REQ-RT-7 (auto-reconnect).** After a successful connect, connection loss must
   trigger automatic reconnection with backoff (reference: paho v1.5.1 starts at 1 s
   and doubles up to MaxReconnectInterval, which is 10 min by paho default; only
   winpc-power-bridge and stationportal set it, to 30 s. The curve itself is an
   implementation detail. The rule is recovery without a person present).
8. **REQ-RT-8 (no credentials in shared plumbing).** Any shared runtime library must
   stay credential-free. Broker addresses, users, and passwords flow only through
   per-component configuration.
9. **REQ-RT-9 (malformed input never crashes).** The component must log and drop
   malformed JSON on any input, and keep the previous inputs. A consumer that sees a
   malformed `/state` must delete that slot's cached snapshot (a good→bad
   transition must not leave a stale value poisoning decisions). *Exception:* the
   `hf/ant-mode` lock (shared/antmode, antmode/docs/ant-mode-mqtt-api.md). A malformed
   ant-mode `/state` keeps the last known lock and logs an Error, so a garbled payload
   can never unlock the antenna.
10. **REQ-RT-10 (worker robustness).** The worker must exit cleanly on
    cancellation or queue close, at any point in the component's lifecycle
    (including non-cancellation early returns), and must never invoke work after
    close.

Session-flag nuance behind REQ-RT-5 (from the PRD's open-decisions section): the
ecosystem convention is persistent sessions ("clean session: no"), so subscriptions
and queued messages survive client restarts. But stateless consumers (the
reconciler, the discovery consumer) deliberately use **clean sessions**, so retained
messages replay on every reconnect — without the replay they can wake with empty inputs
and never resolve. The stack-agnostic rule is REQ-RT-5; which session flag achieves it per
component is the decision.

Code-check note (2026-10-23): the PRD was wrong about the discovery consumer. hadiscovery
has always used a persistent session (hadiscovery/internal/mqtt/client.go:76,
`SetCleanSession(false)`) and gets the replay from an unconditional resubscribe in
`OnConnect`. Since 2026-10-18 (76b4cb6) the power sequencer also uses a clean session.

## [requirement] Acceptance tests for the messaging layer (normative)

A re-implementation must pass each test below for its messaging library:

1. A submit to a full queue does not block within a bounded time (REQ-RT-3).
2. The worker runs jobs in order and exits on cancellation (REQ-RT-2, REQ-RT-10).
3. The worker exits cleanly, with no call on a closed worker, when the queue
   closes without cancellation (REQ-RT-10).
4. A cancelled context returns from an in-flight connect within the bound that
   REQ-RT-4 states.
5. The topic builders produce the exact topic grammar strings
   (`<site>/<station>/<slot>` + `/meta`, `/state`, `/status`, `/cmd`).
6. The command envelope round-trips `{"action", "value"}`.

## [defect] Known fragilities of the reference implementation

PRD text: "silent queue drops have no counter and no telemetry, and a job that
panics kills the worker. A re-implementation can do better than the reference on
these two points, but must not do worse."

Code-check verdict (2026-09-03, shared/mqtt/mqtt.go): partially improved. Queue
drops are now **logged** (`[mqtt] jobs queue full: dropping job (worker
saturated)`) — added after the 2026-09-03 audit because a dropped `retract` left
its retained cmd armed to re-fire on reconnect — but there is still **no counter
and no telemetry**. And `RunJobs` invokes each closure with a bare `f()` and **no
`recover()`**: a job that panics still kills the worker goroutine. Both items are
still open against the "must not do worse" bar.

## [decision] Connection-lifecycle helpers in shared/mqtt (2026-12-11)

`shared/mqtt` gained the connection-lifecycle pieces that were copied into each bridge:
`Options` (broker, client ID, auto-reconnect, connect retry, the retained "offline" will,
a Warn on a lost connection), `PublishOnline`, `Subscribe` (bounded Wait, Warn on
failure), `CmdHandler` (drops a retained `/cmd` delivery and an empty payload), the
`Publisher` interface with `PahoPublisher` (retained at QoS 1, optional bounded Wait),
and the test recorder `shared/mqtt/memopub`. They follow the scope rules above:
`Options` sets no credentials (the caller sets them from its own configuration), and
the retry interval and the subscribe timeout are arguments from the component.
`DisconnectOffline` keeps its fixed 2 s publish bound.

## [decision] No shared config package (2026-12-11)

A shared config package (one `[mqtt]` section type, one `<PREFIX>_MQTT_*` env overlay, one
TOML loader, shared `-config`/`-log.level` flags) was surveyed across the 19 config packages
and rejected. Each component keeps its own `internal/config`. The reasons:

1. The scope rules above forbid it. The library defines no configuration keys or defaults,
   and it keeps credential handling outside shared plumbing. A shared `[mqtt]` type with an
   env overlay does both.
2. The differences between the modules are deliberate policy, not drift. There are four
   password policies: env only with a TOML `password` key as a hard error (icom9700, spid),
   env wins over a TOML fallback (ten modules), TOML only (antennaselect, antmode, beamsteer,
   hadiscovery, hf-mqtt-capture, ultrabridge), and the vhfcam `[overlay]` key. Missing-file
   handling differs, two TOML libraries are in use, and antmode rejects unknown keys.
3. One behavior for all would change the startup of every service against the configs
   that are already seeded on the devices, for an upper bound of about 680 lines.

The survey cleanups were done instead. Dead keys were removed (`discovery_prefix` in
wrc-rotator-bridge, powerseq, shelly-power-bridge and icom9700-radio-bridge,
`publish_ha_discovery` in wrc-rotator-bridge, testui `[mqtt] site`). The loaders of these
modules ignore unknown keys, so device configs that still have the keys keep loading. The
icom9700 `client_id` key is now passed to the bridge. The ultrabridge `-mqtt-password` flag
was removed. The host defaults of the bridges that moved to scmino now say scmino.

## [unique] Reference-implementation shape (non-normative, for design lineage)

The deployed system centralizes these in a ~90-line shared package (`shared/mqtt`; the
PRD's ~130 lines counted it together with `shared/schema`) that every bridge imports. It
contains a context-aware connect
wrapper (it races the library's connect token against process cancellation, and
disconnects the half-open client on either path) and a bounded jobs-queue with a
single worker goroutine (buffer sizes 32/64/256 depending on bridge). The
topic-string builders and the `{action, value}` payload type live in a sibling
schema package (`shared/schema`). Since then the shared module has also gained
`shared/logging` (root slog handler, 2026-10-10) and the wire-contract packages
`shared/pstrotator` (2026-09-26) and `shared/antmode` (2026-10-22); see the 2026-10-22
decision above. Each bridge still constructs and owns its own
MQTT client, options, and subscriptions. The shared layer is deliberately a thin
set of behavior workarounds, not a client wrapper. Visibility rules forbid
cross-bridge imports of device logic: shared plumbing can be common, per-device
logic cannot.
