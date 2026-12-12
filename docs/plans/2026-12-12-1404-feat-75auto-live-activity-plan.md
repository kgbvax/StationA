---
title: 75auto Live Activity on the iPhone - Plan
type: feat
date: 2026-12-12
artifact_contract: ce-unified-plan/v1
product_contract_source: ce-plan-bootstrap
execution: code
---

# 75auto Live Activity on the iPhone - Plan

## Goal Capsule

- Objective: While a live 75auto session runs, the operator sees what 75auto does on the lock screen and in the Dynamic Island of the iPhone, current to about a minute, without opening hf_console. The card also tells when 75auto went offline or stopped.
- Means: A new Go logic slot `autopush` on scmino reads the 75auto slot from the broker and drives an ActivityKit Live Activity through APNs push (KTD1, KTD2). hf_console gets a Swift widget extension and Swift token code (KTD6, KTD7).
- Authority: The Product Contract wins on behavior. A KTD wins on mechanism within its cited R-IDs. The stationa conventions stay in force: `docs/conventions/config-and-secrets.md`, `docs/conventions/deployment.md`, `docs/conventions/logging.md`, `docs/conventions/runtime-library.md`, `docs/station-integration-model.md`, and `hf_console/CLAUDE.md`.
- Execution profile: two PRs in this repository (PR1 relay, PR2 hf_console). 75auto itself does not change.
- Stop conditions: stop and ask the operator when an R-ID cannot be met as written, when Apple refuses push for the team (no paid program, no push capability), or when a change would put the 75auto command key on scmino.
- Who finishes: the executor builds, tests, and opens both PRs. The operator places the APNs key on scmino, deploys the relay, and installs the app build on the iPhone.

---

## Product Contract

### Summary

A card on the lock screen and in the Dynamic Island shows the live state of a 75auto session. It starts by itself when a live session starts and ends when the session ends. A small relay on scmino reads the state from the broker and sends the card updates through Apple's push service, because iOS closes the broker connection of hf_console in the background. The card shows data only. A tap opens the 75AUTO page.

### Problem Frame

The operator controls the station from the phone, often away from home. hf_console shows the 75auto session only while the app is in front: `onAppPaused()` disconnects MQTT (`hf_console/lib/main.dart`). So the operator must unlock the phone and open the app to learn whether 75auto still works a QSO, waits for an approval, or stopped. The presence reminder (`hf_console/lib/platform/presence_reminder.dart`) covers one case, the end of the presence time. Nothing tells the operator that bwpc went offline, which happens after a reboot without logon (`docs/solutions/integration-issues/bwpc-tailscale-offline-after-reboot-without-logon.md`).

### Requirements

Card content

- R1. The card shows the session state (connecting, running, stopped, ended), the mode (observe, confirm, auto), the band, the DX call, the QSO stage, the BUSY percent of the next periods, and the presence time left.
- R2. The presence time counts down on the phone between updates, from the presence end that 75auto publishes.
- R3. When a proposal waits for Approve or Reject, the card shows that, with the call of the proposal.
- R4. When the stop latches, the card shows STOPPED with the stop reason.
- R5. When 75auto is offline, or its data is not fresh, the card shows OFFLINE with the time it went dark. When the relay itself stops sending, the card shows that its data can be old.
- R6. A tap on the card opens hf_console on the 75AUTO page.

Lifecycle

- R7. The card starts by itself when a live session starts, also when hf_console is not running.
- R8. The card ends when the session ends. It stays on the lock screen for 15 minutes with the final state.
- R9. A session that runs longer than the 8-hour limit of iOS gets a new card before the limit.
- R10. A replay session gives no card.

Freshness and rate

- R11. A change of the session state, the DX call, the QSO stage, a waiting proposal, the stop latch, or online and offline reaches the card within about 15 seconds.
- R12. Changes of the BUSY percent alone reach the card at most once a minute.

Registration and security

- R13. The phone registers its push tokens with the relay without the 75auto command key. The key stays on the phone and on bwpc.
- R14. The APNs key stays only on scmino, in a file that only the relay user can read. The repository never holds it.

### Key Decisions

- The card is view-only. It has no Stop TX or Approve button, because a button in the widget would need the 75auto command key in the widget extension. (session-settled: user-approved — chosen over buttons on the card: the command key stays out of the widget.) Governs R6, R13.
- The card starts by push when a session starts, not only when the operator starts a session from the phone. (session-settled: user-approved — chosen over a card that only the app starts: the operator also sees sessions started at the station or by a schedule.) Governs R7.
- The phone reaches scmino over Tailscale. (session-settled: user-directed — chosen over an open port to the internet.) Governs R13.

### Scope Boundaries

- No change to 75auto. The relay reads the existing `auto-op` contract (75auto `docs/interfaces/auto-op-mqtt-api.md`).
- No Android widget, no home screen widget, no Apple Watch.
- No alert sound or banner on updates. Only the start carries the alert that iOS requires.
- Considered and not built: a signature on token registrations. A forged token cannot receive pushes, because APNs binds a token to the bundle and team. The network limit of KTD5 covers the rest. Evidence that would change this: the relay port becomes reachable outside the LAN and tailnet.
- Considered and not built: more than one session card per phone. 75auto runs one session at a time.

#### Deferred to Follow-Up Work

- A Stop TX button through an App Intent, once a key design for the widget exists.
- A narrow MQTT account for the relay instead of `hf` (`mqtt-broker/acl.conf.example`), together with the other services.

---

## Planning Contract

### Key Technical Decisions

- KTD1. The relay is a new Go logic slot `muehle/hf/autopush` on scmino, component `autopush`, built on the antmode template. antmode already reads sibling slots, makes outbound HTTPS calls, keeps state in a JSON file in `StateDirectory`, and has the hardened unit of `shared/deploy`. (session-settled: user-approved — chosen over a relay inside 75auto on bwpc: the relay must report 75auto offline when bwpc sleeps or dies.) Governs R5, R7.
- KTD2. The APNs client uses `net/http` over HTTP/2 with an ES256 JWT signed by the Go standard library. `sideshow/apns2` has had no release since 2024-10 and cannot build `start` payloads. The JWT is reused for 45 minutes: Apple refuses refreshes more often than every 20 minutes and tokens older than 60. The APNs environment (sandbox or production) is a config key, because a development IPA from `hf_console/tool/build-ios.sh` gets sandbox tokens.
- KTD3. The relay judges 75auto by what it receives, never by the clock of bwpc. A retained `/state` is fresh only after a `/beat` or a new `seq` arrives, as `BusStore.stateFresh` in hf_console does. `/status` `offline` means offline. Without it, 10 seconds without a fresh message mean offline while a card is active, because 75auto sends `/beat` every 2 seconds in a session. With no card, the limit is 25 seconds, the value of the 75auto contract. The clock of bwpc was off by up to 2.8 s in 2026-12. Governs R5, R11.
- KTD4. A session start is a fresh state with `session.source` `live` and `session.state` `connecting` or `running`, after a fresh state without an open session, or with no card on record. A card record older than 7 h 30 min counts as no card on record. The relay keeps one card record (start time, update tokens, last pushed content) in its state file, so a restart of the relay continues the card and sends no second start. iOS limits starts by push to a small, unpublished number, so the relay sends one start per card. A renewal (R9) starts a new card, so one long session can have two starts. After a transport error, 429, or 5xx, the relay sends the start again with the backoff of U3, until APNs answers 200 or the session ends. After a 200, it never sends that start again. Governs R7, R9, R10.
- KTD5. The phone uploads its tokens over HTTP to the relay, from Swift, not over MQTT. iOS wakes the app in the background when a token changes, and MQTT is down then. The tokens also stay off the `muehle/#` mirror to the HA broker. The handler accepts requests only from the source ranges of the config key `allowed_sources` (default: the LAN, `100.64.0.0/10`, `fd7a:115c:a1e0::/48`, and loopback). It refuses others with 403 before it reads the body. A systemd `IPAddressAllow` cannot do this, because it filters all traffic of the unit and would also block APNs. The handler checks the format of each token, keeps at most 8 devices, removes the device with the oldest upload when a ninth arrives, and drops a token after APNs answers 410. Governs R13.
- KTD6. The Live Activity code is hand-written Swift, not the `live_activities` package. That package passes the content through App Group storage under a fixed type name, and its README advises against server-driven starts. The Swift side starts its token observers in the app delegate at every launch, before Dart runs. A MethodChannel `hf_console/live_activity` carries the relay address from Dart to Swift, and the tap URL from Swift to Dart (KTD11). The address is the broker host of the settings on port 8097, because the relay runs on the broker computer and that host also works over Tailscale, where the card gets new update tokens. Without a stored broker host it is the scmino entry of `hf_console/lib/store/station_hosts.dart`. There is no new setting. The operator turns the card off in the iOS settings of the app, so hf_console needs no switch of its own.
- KTD7. The content state uses plain JSON numbers and strings that the default Swift decoder reads. Times are Unix seconds as numbers, and Swift converts them. A Swift `Date` in the content state would decode from seconds since 2001. The countdown uses `Text(timerInterval:countsDown:)`, so it needs no pushes. Governs R2.
- KTD8. Updates go out at priority 5, which does not count against the hourly budget of iOS. A new proposal, a latched stop, and offline go out at priority 10. Each update sets `stale-date` to 5 minutes ahead, and the relay sends an update at least every 2 minutes while the card lives, so a dead relay shows as stale. Governs R5, R11, R12.
- KTD9. The Live Activity needs iOS 17.2, the version of starts by push. The app keeps its deployment target of iOS 15.0 and gates the code with `@available`. The widget extension has its own minimum of 17.2.
- KTD10. The extension target gets the same committed `DEVELOPMENT_TEAM` as Runner (`8SXNY6X74V`, in `project.pbxproj` since commit e485602). An Apple team ID is not a secret: every signed app carries it. `hf_console/CLAUDE.md` and the comment in `tool/build-ios.sh` change to match the practice.
- KTD11. A tap opens `hfconsole://75auto`. Swift keeps the URL as pending, from `connectionOptions.urlContexts` at a cold launch and from `scene(_:openURLContexts:)` while the app runs. Dart pulls it with a `takeLaunchUrl` channel call at startup and on resume, and sets `consolePageRequest`, as the presence reminder does with its launch details. `FlutterDeepLinkingEnabled` is false in the Runner Info.plist, so the Flutter navigator does not also handle the URL. Governs R6.

### High-Level Technical Design

Components and data flow:

```mermaid
flowchart TB
  A[75auto on bwpc] -->|/state /beat /status| B[mosquitto on scmino]
  B -->|subscribe muehle/hf/auto-op/#| C[autopush on scmino]
  D[hf_console Swift on iPhone] -->|HTTP token upload over Tailscale or LAN| C
  C -->|HTTP/2 + JWT| E[APNs]
  E -->|start / update / end| F[Live Activity on iPhone]
  F -->|tap: hfconsole://75auto| G[hf_console 75AUTO page]
```

Card lifecycle in the relay:

```mermaid
stateDiagram-v2
  [*] --> Idle
  Idle --> Active: fresh live session open (start push once)
  Active --> Active: content change (update, KTD8)
  Active --> Offline: /status offline or no fresh message 10 s (update, prio 10)
  Offline --> Active: fresh state again (update)
  Active --> Renewing: card age 7 h 30 min
  Renewing --> Active: end old card, start new card
  Active --> Ending: fresh state shows the session closed
  Offline --> Ending: fresh state shows the session closed
  Offline --> Idle: card age 7 h 30 min (end push, record dropped)
  Ending --> Idle: end push with dismissal in 15 min
```

The content state of the card, as directional guidance: `state`, `mode`, `band`, `dx_call`, `stage`, `busy_pct`, `presence_end` (Unix s), `pending_call`, `stop_reason`, `offline_since` (Unix s), `updated` (Unix s). The static attributes hold the station call.

### Output Structure

```text
autopush/
  cmd/autopush/main.go
  internal/config/        config.toml, defaults, key file path
  internal/summary/       pure: /state to card content, freshness, lifecycle (KTD3, KTD4)
  internal/apns/          JWT, HTTP/2 client, error mapping (KTD2)
  internal/tokens/        HTTP endpoint and token store (KTD5)
  internal/engine/        wiring, pacing (KTD8), state file
  internal/mqtt/          thin paho layer, /meta, /status
  docs/autopush-mqtt-api.md
  deploy.sh
  CLAUDE.md
hf_console/ios/
  LiveActivityExtension/  widget extension: views, Info.plist
  Runner/LiveActivity/    attributes (shared with the extension), token observers, upload
```

### Assumptions

- The operator has a paid Apple Developer Program membership for team `8SXNY6X74V` and can create an APNs key (.p8). Push does not work without it.
- Tailscale on the iPhone stays connected in the background, so a token upload during a background wake reaches scmino.

---

## Implementation Units

### PR1: autopush relay on scmino

Waits on: nothing.

### U1. autopush service skeleton

- **Goal:** A deployable logic slot that connects to the broker, publishes `/meta` and `/status`, subscribes to the 75auto slot, and runs nothing else yet.
- **Requirements:** R14; KTD1.
- **Dependencies:** none.
- **Files:** `autopush/go.mod`, `autopush/cmd/autopush/main.go`, `autopush/internal/config/config.go`, `autopush/internal/config/config_test.go`, `autopush/internal/mqtt/client.go`, `autopush/internal/mqtt/client_test.go`, `autopush/deploy.sh`, `autopush/CLAUDE.md`, `go.work`.
- **Approach:**
  1. Copy the shape of antmode: config shape (a) with go-toml/v2 and unknown keys as an error, `-config` and `-broker` flags, `shared/logging`, `shared/mqtt` with `Enqueue` and `RunJobs`.
  2. Config keys: broker and MQTT credentials as antmode, APNs `key_file`, `key_id`, `team_id`, `topic` (`codeberg.kgbvax.hfConsole.push-type.liveactivity`), `environment` (`sandbox` or `production`), the HTTP listen address, and `allowed_sources`.
  3. `deploy.sh` from `antmode/deploy.sh`: `StateDirectory`, `ConfigurationDirectory`, hardened unit, and no `IPAddress*` lines, as in antmode (KTD5 limits the sources in the handler). The deploy never copies the .p8. It only warns when the file is missing.
- **Patterns to follow:** `antmode/`, `antmode/internal/mqtt/client_test.go`, `hadiscovery/internal/mqtt/client.go`.
- **Test scenarios:**
  - A config with an unknown key fails to load with the key name in the error.
  - A config without `key_file` loads, and the service starts in a mode that logs one warning and sends no push.
  - `environment` other than `sandbox` or `production` fails to load.
  - The paho options have a clean session, the LWT `offline` on `muehle/hf/autopush/status`, and the client id of the slot.
- **Verification:** the service starts against a local broker, shows `online` and `/meta`, and stops with `offline`.

### U2. Card content, freshness, and lifecycle

- **Goal:** Pure logic that turns the received 75auto messages into the card content and the lifecycle decisions of the state diagram.
- **Requirements:** R1, R3, R4, R5, R7, R8, R9, R10, R11, R12; KTD3, KTD4, KTD7, KTD8.
- **Dependencies:** U1.
- **Files:** `autopush/internal/summary/summary.go`, `autopush/internal/summary/summary_test.go`, `autopush/internal/summary/lifecycle.go`, `autopush/internal/summary/lifecycle_test.go`.
- **Approach:**
  1. Parse only the fields of the `/state` contract that the card needs, with type guards. A malformed document keeps the last content. Cut `stop_reason` to 160 bytes and calls to 20 bytes on a UTF-8 boundary, so a payload stays under 4 KB.
  2. Freshness from receive times and `seq`, as KTD3. Inputs carry the time of receipt from an injected clock.
  3. Lifecycle as a function of the record, the fresh view, and now: it returns start, update (with priority), end, or nothing. It enforces the pacing of KTD8 and the renewal of R9.
- **Patterns to follow:** `antmode/internal/policy` (pure logic with a fake clock), hf_console `BusStore.stateFresh` and `presenceLeftMs` for the freshness and presence rules.
- **Test scenarios:**
  - A retained running `/state` alone after a restart is not fresh, and gives no start.
  - The same `/state` followed by a `/beat` with its `seq` gives one start.
  - A fresh replay session gives nothing (R10).
  - A new DX call gives an update at once at priority 5. A second change 3 s later waits until 10 s after the first.
  - A new proposal and a latched stop give an update at priority 10 with the call or the stop reason.
  - A change of only the BUSY percent gives at most one update per minute.
  - `/status` `offline` gives an update with `offline_since` at priority 10. With a card active, 10 s without a fresh message gives the same. With no card, nothing happens before 25 s.
  - A fresh running state after an offline period gives an update that clears `offline_since`.
  - A fresh state that shows the session closed, while the card is offline, gives an end.
  - A card that stays offline until age 7 h 30 min gets an end and its record is dropped. A fresh running live state after that gives one start.
  - A start that gets a 503 is sent again after the backoff. A start that gets a 200 is never sent again for that card.
  - A stop reason of 1000 bytes in `/state` comes out as 160 bytes, cut on a UTF-8 boundary.
  - A fresh state that shows the session ended gives an end with a dismissal 15 minutes later.
  - A card of age 7 h 30 min gives an end and one new start.
  - With a card on record and a fresh running state after a relay restart, the lifecycle gives an update, not a start.
  - With no change for 2 minutes, an update goes out (KTD8).
- **Verification:** all lifecycle paths of the state diagram have a test.

### U3. APNs client

- **Goal:** Send start, update, and end pushes to APNs with token auth, and report token errors.
- **Requirements:** R7, R8, R14; KTD2, KTD7.
- **Dependencies:** U1.
- **Files:** `autopush/internal/apns/jwt.go`, `autopush/internal/apns/client.go`, `autopush/internal/apns/payload.go`, `autopush/internal/apns/client_test.go`, `autopush/internal/apns/payload_test.go`.
- **Approach:**
  1. Read the PKCS#8 .p8 once at start. Sign the JWT with ES256 and reuse it for 45 minutes.
  2. Headers `apns-push-type: liveactivity`, the topic from config, the priority from the lifecycle.
  3. A start carries `attributes-type`, `attributes`, the `alert` that iOS requires, and `input-push-token: 1`.
  4. Map responses: 200 confirms the push, 410 drops the token, `BadDeviceToken` and `DeviceTokenNotForTopic` drop the token and log the environment, 413 and 400 log and drop the push, 429 and 5xx back off. `ExpiredProviderToken` renews the JWT once.
- **Patterns to follow:** `antmode/internal/nina` (one HTTP client per remote service, backoff).
- **Test scenarios:**
  - Against an HTTP/2 TLS test server, an update has the four headers and a bearer JWT whose header names the key id and whose claims name the team.
  - Two pushes within 45 minutes use the same JWT. A push after 46 minutes uses a new one.
  - A 410 reply reports the token as gone. A 429 reply reports back off and does not drop the token.
  - A start payload has `event` start, `attributes-type`, `attributes`, `alert`, `input-push-token` 1, and stays under 4096 bytes with all text fields at the maximum lengths of U2.
  - Times in `content-state` are Unix seconds as numbers.
- **Verification:** all client tests pass against the HTTP/2 test server. The first real send to the APNs sandbox happens in the end-to-end check of U8.

### U4. Token endpoint and store

- **Goal:** Accept token uploads from the phone and keep them across restarts.
- **Requirements:** R13; KTD5.
- **Dependencies:** U1.
- **Files:** `autopush/internal/tokens/handler.go`, `autopush/internal/tokens/store.go`, `autopush/internal/tokens/handler_test.go`, `autopush/internal/tokens/store_test.go`.
- **Approach:**
  1. One POST endpoint with JSON: device id, environment, push-to-start token, and the update tokens of the active cards. One GET for a health check.
  2. Refuse a source outside `allowed_sources` with 403 (KTD5). Validate: hex tokens of a sane length, and an environment equal to the `environment` of the config. A different environment is refused with 400 and logged. A new upload for a device replaces its old entry. With a ninth device, remove the device with the oldest upload time.
  3. Store with the atomic JSON file of antmode (`internal/store/store.go`: 0600, temp file, fsync, rename) in `StateDirectory`.
  4. The handler only validates and enqueues, as the runtime rules require. The engine owns the store.
- **Patterns to follow:** `antmode/internal/store/store.go`, `shared/mqtt` `Enqueue`.
- **Test scenarios:**
  - A valid upload for a new device is stored and survives a reload of the store.
  - An upload with a token that is not hex is refused with 400 and changes nothing.
  - A ninth device is stored, and the device with the oldest upload time is removed.
  - A request from 203.0.113.5 gets 403 and changes nothing.
  - An upload with `environment` `production` to a relay configured for `sandbox` gets 400 and changes nothing.
  - An upload from a known device replaces its tokens.
  - A token reported gone by U3 is removed from the store.
- **Verification:** a curl upload from the Mac over Tailscale is stored.

### U5. Engine wiring

- **Goal:** Connect messages, lifecycle, store, and APNs into the running service.
- **Requirements:** R1 to R12; KTD3, KTD4, KTD8.
- **Dependencies:** U2, U3, U4.
- **Files:** `autopush/internal/engine/engine.go`, `autopush/internal/engine/engine_test.go`, `autopush/cmd/autopush/main.go`.
- **Approach:**
  1. MQTT handlers enqueue. One worker feeds the lifecycle, writes the card record, and hands pushes to a separate sender goroutine, so a slow APNs call never stalls the bus.
  2. A start goes to every push-to-start token. Updates and ends go to the update tokens on record.
  3. A one-second tick drives the pacing and the offline timeout of KTD3.
  4. `/state` of the slot shows the counts of devices and tokens, the card state, the time of the last start, and the last APNs error, for the console and for diagnosis.
- **Patterns to follow:** `antmode/internal/engine/engine.go` and its test with `fakePub`.
- **Test scenarios:**
  - With a fake APNs sender, a fresh live session gives one start to each push-to-start token.
  - An update token that arrives after the start receives the next update.
  - A relay restart in the middle of a session, with the record on disk, sends no start.
  - The sender blocking for 30 s does not delay the processing of the next MQTT message.
  - The slot `/state` shows the last APNs error after a 400 reply.
- **Verification:** with 75auto in a replay on a test broker, the engine logs the expected sequence of start, updates, and end.

### U6. Station documentation for the new slot

- **Goal:** Register the slot as the deploy checklist requires.
- **Requirements:** R13, R14.
- **Dependencies:** U1.
- **Files:** `autopush/docs/autopush-mqtt-api.md`, `docs/station-integration-model.md`, `docs/conventions/mqtt-topology.md`, `stationportal/internal/inventory/inventory.toml`, `CLAUDE.md`, `README.md`.
- **Approach:**
  1. New role in §4 and a slot block in §7.1 of the integration model, next to `hf/auto-op`.
  2. The API doc names the HTTP endpoint, the token format, and where the .p8 lives on scmino.
- **Patterns to follow:** the `hf/auto-op` block of the integration model, `docs/templates/mqtt-schema.md`.
- **Test scenarios:**
  - The inventory test of stationportal passes with the new slot and software entries.
- **Verification:** the checklist in `docs/conventions/deployment.md` ("Adding a new service") is complete.

### PR2: Live Activity in hf_console

Waits on: PR1, merge order only. The end-to-end check of U8 needs PR1 deployed on scmino.

### U7. Widget extension and card views

- **Goal:** The Live Activity that iOS shows on the lock screen and in the Dynamic Island.
- **Requirements:** R1 to R6; KTD7, KTD9, KTD10, KTD11.
- **Dependencies:** none in PR2.
- **Files:** `hf_console/ios/LiveActivityExtension/` (bundle, views, Info.plist), `hf_console/ios/Runner/LiveActivity/AutoOpAttributes.swift`, `hf_console/ios/Runner.xcodeproj/project.pbxproj`, `hf_console/ios/Runner/Info.plist`, `hf_console/ios/Runner/Runner.entitlements` (new, with `CODE_SIGN_ENTITLEMENTS` set in the project), `hf_console/CLAUDE.md`, `hf_console/tool/build-ios.sh`.
- **Approach:**
  1. A widget extension target with a minimum of iOS 17.2 and the team of KTD10. `AutoOpAttributes.swift` belongs to both targets.
  2. Lock screen view: state, mode, band, DX call and stage, BUSY, the countdown of R2, and the proposal, stop, or offline line. Compact and minimal Dynamic Island views show the state and the DX call or the countdown.
  3. `context.isStale` shows the data age line of R5.
  4. In the Runner Info.plist: `NSSupportsLiveActivities`, the `hfconsole` URL scheme, `FlutterDeepLinkingEnabled` false (KTD11), and `NSAppTransportSecurity` with `NSAllowsLocalNetworking` true, so the plain HTTP upload to `scmino` works. Do not set `NSAllowsArbitraryLoads`. The push entitlement `aps-environment` goes into the new entitlements file.
  5. Colors and fonts follow `hf_console/docs/console-design-notes.md`, within what WidgetKit allows.
- **Patterns to follow:** the 75AUTO readouts (`hf_console/lib/ui/auto/auto_readouts.dart`) for labels and texts.
- **Test scenarios:**
  - A SwiftUI preview for each state: running with DX, waiting proposal, stopped, offline, stale, ended.
  - A content state with missing optional fields decodes and shows `?` in their place.
  - A content state with times as Unix seconds decodes to the right dates.
- **Verification:** `flutter build ios --release --no-codesign` builds both targets, and the previews render.

### U8. Token observers, upload, settings, and deep link

- **Goal:** The phone gives its tokens to the relay and opens the 75AUTO page on a tap.
- **Requirements:** R6, R7, R13; KTD5, KTD6, KTD11.
- **Dependencies:** U7.
- **Files:** `hf_console/ios/Runner/LiveActivity/TokenObserver.swift`, `hf_console/ios/Runner/LiveActivity/TokenUploader.swift`, `hf_console/ios/Runner/AppDelegate.swift`, `hf_console/ios/Runner/SceneDelegate.swift`, `hf_console/lib/platform/live_activity.dart`, `hf_console/lib/store/station_hosts.dart`, `hf_console/lib/store/wiring.dart`, `hf_console/lib/main.dart`, `hf_console/test/platform/live_activity_test.dart`, `hf_console/README.md`.
- **Approach:**
  1. At launch, the app delegate starts the observers on iOS 17.2 and later: the push-to-start token, `activityUpdates`, and the token updates of each activity.
  2. Each new token triggers an upload of the full set, with the device id and the environment of the build. Swift reads the device id from the UserDefaults key `flutter.console_device_id`, which `consoleDeviceId()` in `hf_console/lib/store/device_id.dart` uses. If the key is missing, Swift makes an id in the same `hf-console-<id>` format and writes it there. The upload runs inside a background task, so a short background wake can finish it. A failed upload retries on the next launch and on the next token.
  3. As a guard against the token delivery bug of iOS 18, the observer also reads the current tokens 5 seconds after launch and uploads when they differ from the last upload.
  4. Add the autopush slot to `station_hosts.dart`. The relay address follows KTD6. The slot is optional in `wiring.dart`, so an absent relay raises no fault. Dart sends the relay address over the MethodChannel at each start, and Swift keeps it in `UserDefaults` for background wakes.
  5. The tap URL follows KTD11: Swift keeps it as pending, and Dart takes it with `takeLaunchUrl`.
- **Patterns to follow:** `hf_console/lib/platform/presence_reminder.dart` (platform gating, settings key in `settings_sheet.dart`), `hf_console/lib/platform/app_quit.dart` (MethodChannel on the Dart side).
- **Test scenarios:**
  - Dart: at start, the channel gets the relay address from `station_hosts.dart`.
  - Dart: a pending launch URL `hfconsole://75auto` from `takeLaunchUrl` sets `consolePageRequest` to `75auto`. An unknown page is ignored.
  - Dart: with the channel missing (Android, tests), nothing throws.
  - Dart: the station hosts test passes with the new slot.
  - Swift: the uploader builds the documented JSON from a set of tokens, and skips an upload equal to the last one.
  - Swift: with `flutter.console_device_id` set, the uploader uses it. Without it, the uploader writes a new `hf-console-` id and uses it.
- **Verification:** on the iPhone with a development build, the relay stores the push-to-start token after the first launch, a session start on bwpc shows the card with the app closed, a tap opens the 75AUTO page from a cold launch, and the end of the session ends the card. During one full QSO, note the delay from each stage change in `/state` to the lock screen, to compare with R11.

---

## Verification Contract

| Scope | Command or check |
|---|---|
| Relay | `go vet ./...` and `go test -race ./...` in `autopush/` |
| Workspace | `go test ./...` in `stationportal/` (inventory test) |
| hf_console | `flutter analyze` and `flutter test` in `hf_console/` |
| iOS build | `flutter build ios --release --no-codesign` in `hf_console/` |
| Deploy script | `shared/deploy/dryrun.sh` for `autopush/deploy.sh`, compared with `dryrun-compare.sh` |
| End to end | U8 verification on the iPhone, with the relay on scmino in the sandbox environment |

## Definition of Done

- Every unit meets its verification line.
- The relay runs on scmino as `autopush`, with the .p8 in place and `environment` matching the installed build.
- A full session on bwpc shows start, live updates, an offline period (bwpc network off for a minute), and the end on the lock screen of the iPhone.
- `hf_console/CLAUDE.md` and `tool/build-ios.sh` no longer contradict the committed team ID.
- No code from abandoned attempts is left in the diff.

---

## Risks & Dependencies

| Risk | Mitigation |
|---|---|
| iOS refuses a start by push without a sign, because of the small budget | One start per card (KTD4). The slot `/state` shows the last start time, so the operator can compare with the phone. |
| The update token of a card started by push arrives only after the operator taps Allow on the first card | The README tells the operator to allow Live Activities for hf_console once. Until then, the card shows the start state and turns stale. |
| Sandbox and production tokens mixed | One `environment` in config. An upload for the other environment is refused with 400, and `BadDeviceToken` is logged with the environment (KTD2). |
| Tailscale on the phone is down during a background wake | The card still starts, because the push-to-start token is already on the relay. But a card started by push gets no updates until its update token reaches the relay, at the latest at the next launch. The card then turns stale (R5). |
| Apple changes ActivityKit push in iOS 27 | The relay keeps the payload builder in one file (`internal/apns/payload.go`). |

## Sources & Research

- Apple: "Starting and updating Live Activities with ActivityKit push notifications", "Sending notification requests to APNs", "Establishing a token-based connection to APNs", read on 2026-12-12.
- Relay template: `antmode/` (engine, store, deploy), `hadiscovery/internal/mqtt/client.go`.
- 75auto contract: 75auto `docs/interfaces/auto-op-mqtt-api.md`, sections 3, 5, and 6 (staleness rule).
- bwpc offline after reboot: `docs/solutions/integration-issues/bwpc-tailscale-offline-after-reboot-without-logon.md`.
- `live_activities` 2.6.1 (MIT, 2026-11-22), not used (KTD6).
