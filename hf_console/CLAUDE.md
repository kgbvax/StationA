# hf_console — Mühle HF station tablet/phone console

Flutter console for operating the HF portion of the Mühle station from an Android tablet or an iPhone. Connects directly to the MQTT broker — raw TCP on Android/iOS, WebSocket via the Go bridge on web. The settings sheet and the web bridge both default to the station broker on scmino (`scmino:1883`, see `../mqtt-broker/README.md`; web: see "Web channel on scmino"). It mirrors `muehle/#` both ways to the Home Assistant broker; the console keeps working when the shack↔house link is down. shari runs no broker.

## Design

See `../sas/tablet_console_hybrid_preview.html` for the approved high-fidelity reference. Direction: DCs color scheme + controls (near-black cards, cyan/green/amber/red semantic palette, monospace readouts) combined with the at-a-glance console-grid layout from the design handoff.

## Architecture

- `lib/main.dart` — app entry, orientation (responsive: phones may rotate, tablets stay landscape), theme, root provider
- `lib/mqtt/mqtt_service.dart` — `mqtt_client` wrapper: connect, subscribe `muehle/#`, publish, retained semantics, reconnect
- `lib/mqtt/client_factory*.dart` — platform-appropriate MQTT client (`MqttServerClient` on Android, `MqttBrowserClient` over WebSocket on web)
- `webbridge/` — Go HTTP server + WebSocket-to-MQTT bridge for the web deployment
- `lib/platform/top_strip.dart`: in kiosk mode the console keeps the height of the Android status bar free at the top.
  A transient status bar can stay over the app, takes all touches there, and adds no padding to `MediaQuery`
- `MqttService.undecodedStates`: /state topics that the console does not decode because no panel reads them and they
  are large (`hf/chase`, about 800 kB each second). Remove a topic there before a panel reads its /state
- `lib/store/bus_store.dart` — `ChangeNotifier` holding all slot state; computed offline list. The app builds it with
  `coalesceNotify: true`: the bus messages of one frame give one notification at the next frame (fallback 100 ms when
  no frame runs, for example a hidden browser tab), not one per message. Tests keep the default, one per message
- `lib/store/wiring.dart` — `ANTENNA_MAP`, `CMD_RETAIN`, cmd payload builders, value-key deviations; `bandAntennaPorts` mirrors the antennaselect band policy (default + alternates, fallback fan dipole; `wiring_test.dart` cross-checks `../antennaselect/config.example.toml`). In auto the antenna panel enables only the ports for the radio's band (30 m and 40 m: Vertical, Fan dipole); manual, an unknown band or antennaselect offline enables all
- `lib/ui/theme.dart` — color/type tokens, `AppTheme.bandColor(...)` for the
  compass (see below)
- `lib/ui/screens/console_screen.dart` — single-screen layout (Station/HF/UHF/CAM pseudo-tabs)
- `lib/ui/widgets/*.dart` — compass, PA meter, tuner, antenna, power, tx indicator, confirm dialog
- `lib/ui/widgets/station_schematic.dart` + `lib/store/station_schematic.dart` — the Station page's left pane (tablet
  only): a read-only process-control schematic of the whole station (see "Station schematic" below)
- `lib/store/ant_mode.dart` — the antenna-mode snapshot (`muehle/hf/ant-mode`) parsed per the slot's reading rules;
  `BusStore.antMode` holds the last valid one (see "Antenna mode" below)
- `lib/store/auto_op.dart`: the 75auto slot (`muehle/hf/auto-op`, contract `auto-op-mqtt-api.md` in the 75auto
  repository): `AutoOpView` parsed from /state, /beat and /meta, and `autoOpCmd`, which signs each command with
  HMAC-SHA256. `BusStore.stateFresh` / `stateAge` give the freshness: a retained /state at the subscribe is not fresh
  until a /beat or a live /state with a new `seq` arrives. The command key (64 hex digits) is in the secure storage,
  entered in the settings sheet. A normal build carries no key and no broker login. A private phone build (Bauwagen)
  can carry both: `flutter build ios --release --dart-define-from-file=provision.local.json`. Git ignores that file.
  `CredentialStore.seedFromBuild` stores its values once per seed, and later entries in the settings sheet stay.
  Never share such a build, because anyone with the app file can read the password and the key out of it.
- `lib/ui/auto/auto_start_panel.dart`: the Start of the 75AUTO page, shown while no session is open. The tap
  publishes `auto_start` (requester = the device id from `lib/store/device_id.dart`) to `hf/power-seq`, outside the
  page gate; the rows follow `/state.chain` of powerseq. When the chain of this device is `ready` within 30 min of the
  tap, the page sends one signed `start_session` (rule set and mode from the pickers, default `/state.start.last` of
  75auto) under the page gate. Off in storm and maintenance and without a key; a `busy` refusal offers END SESSION
  (`end_session`). The pending start is in memory only. The Station tab Start stays the station start only.
- `lib/ui/auto/presence_card.dart`: the presence card of the 75AUTO page on a phone in portrait: the mode, the
  presence time left (amber at 5 min, red at 1 min, HALT ARMED at 0) and RENEW PRESENCE, which sends the signed
  `touch` under the page gate.
- `lib/platform/presence_reminder.dart`: the iOS presence reminder, one local notification (flutter_local_notifications)
  a set time before `/state.presence_end_ms` in auto mode (see the iPhone section).
- `lib/ui/widgets/ant_mode_panel.dart` — the antenna-mode strip under the antenna switch (HF page)
- `lib/store/station_hosts.dart` — slot → component/host map for the schematic's hosts row; mirrors the stationportal
  inventory `[[software]]` table (`test/store/station_hosts_test.dart` cross-checks it)
- `lib/vhfcam/*.dart` — antenna-cam feed client: HLS player state + poller for
  vhfcam-restream's preview server (`:8083` on scmino). Bus-independent HTTP;
  `muehle/hf/vhfcam` is deliberately NOT in `expectedSlots` — the cam is an
  accessory, not a station slot, its silence is not a station fault.
- `lib/dxspot/world_geometry.dart` — singleton loader for the bundled
  Natural Earth 50m coastline outlines (`assets/geo/world.geojson`,
  ~3 MB raw / ~1 MB gzipped). Lazy-loads once at startup; the compass
  painter AEQD-projects the rings against the same `Aeqd` instance that
  positions the DX spots, so the continent outlines line up with the spot
  dots.

## MQTT

Uses `mqtt_client` v10.x, MQTT 3.1.1, direct TCP to the broker in the settings sheet (default `scmino:1883`; see the intro). Credentials stored in `flutter_secure_storage` (web: SharedPreferences, per browser origin); use the dedicated `console` account below.

There is one settings sheet (`lib/ui/widgets/settings_sheet.dart`, the gear in the top bar) and no separate setup screen. It holds every setting: broker host, port, username and password, colour scheme, DX overlay, cam URL and the 75auto key. The boot shows the console and opens the sheet over it when no broker login is stored. A changed login reconnects on SAVE. Do not add a first-launch-only screen: settings that only show once cannot be seen or changed later.

Create a dedicated broker user `console` with narrow ACL (as in `../mqtt-broker/acl.conf.example`; not seeded on the scmino broker yet, whose only local account is `hf`):
- subscribe: `muehle/+/+/state`, `muehle/+/+/meta`, `muehle/+/+/status`, `muehle/hf/auto-op/beat` (75AUTO
  freshness and the lost-state refetch) and `muehle/hf/station-log/working` (the selected-station pin and chip; four
  levels, so `+/+/state` does not match it)
- publish: `muehle/+/+/cmd`

The console subscribes `muehle/#`, and Mosquitto drops a message the ACL does not allow without an error, so a missing
read pattern shows only as a feature that stays empty. `BusStore.consoleReadTopics` lists the topics the console
consumes; `test/store/console_acl_test.dart` checks that `acl.conf.example` allows each one. The console does not
need to read `/cmd`: the store keeps the retained `/cmd` but no panel shows it.

Do NOT reuse the broad `hf` user; do not embed station-wide credentials in the APK.

## Map modules

Two map modules share `DxMapContainer`:

- **HF** (`DxMapContainer(rotator: hfRotator)`, HF tab): azimuthal
  compass with a Mercator toggle; beam, tap-to-aim and STOP live on the compass.
  The Station tab has no map: its left pane is the station schematic (the
  two-column split stays so the top-bar toggles don't move).
- **VHF/UHF** (`DxMapContainer.vhf()`, UHF + CAM tabs): Mercator only, opens at
  zoom 7 on the station (up to 12), draws the UHF az rotator's great-circle
  beam (±20°) and target line, aims by tap (great-circle bearing from the
  station, `goto` to `uhf/az-rotator`), and carries PARK (one bridge-side
  `park` intent — both sat axes to the bridge's configured park, az 200° /
  el 0°, shown on the sat panel's key from /meta; it also retunes the IC-9700 when its bridge advertises a park target, and selects vertical polarization — retained `set_pol v` to `uhf/pol-ctrl` when online) and a STOP that stops both
  sat axes. It also draws the satellite OscarWatch is tracking
  (`muehle/uhf/sat-track`, `lib/store/sat_track.dart`): a green diamond on
  the sub-satellite point with `name  EL n°  range km`, the footprint circle
  (horizon distance for `alt_km`) and the great circle from the station —
  dimmed below the horizon, hidden unless tracking + device_online + bridge
  online + link up. While a satellite is tracked the view auto-frames the
  station and the sub-satellite point (`lib/dxspot/map_fit.dart`, zoom capped
  at the opening zoom 7) and the rotator beam/target line draws amber instead
  of cyan; the first pan/pinch/zoom hands the view to the operator until the
  next pass or the crosshair (RESET). One finger pans, two fingers pinch-zoom
  about their centre. Bearings are only
  as good as the station locator — use 6 characters (the settings dialog
  warns on 4).

Beam, footprint and station line are great circles drawn by
`lib/dxspot/overlay_geometry.dart`: sampled by arc length (≤ 2°), projected
continuously across the antimeridian seam (repeated per world copy) and clipped
to the world rectangle, with latitudes up to ±89.5° projected for real so a ray
over a pole leaves the map at the edge and re-enters on the far meridian. The
beam reaches the farthest viewport point, capped at 4000 km (`_kBeamMaxKm`). `test/tool/overlay_render_test.dart` renders a zoom × pole grid to PNGs
for eyeballing (`OVERLAY_RENDER=1 flutter test test/tool/overlay_render_test.dart`,
output in `/tmp/overlay`).

The Mercator painter also draws `assets/geo/places.json` — cities from Natural
Earth 10m populated places (public domain, Europe), generated by
`tool/make_places.py`, thinned by zoom and label overlap. Cities only: small
towns are not in the dataset.

## Station schematic (Station tab)

On tablets the Station page's left pane is `StationSchematic` instead of a map (phones keep the power card + faults
column). One fixed 760×790 sheet, scaled to the pane: hosts on the LAN, the power path (house mains → the three Shelly
plugs → the 13.8 V TRX PSU bus feeding FLEX, TGXL, antenna switch, PLC #1 and IC-9700; the antenna plug feeding the
G-450, RCU-06 and the UHF rotators), the HF RF chain into the antenna switch (wiper on the selected port) and the UHF
chain. Read-only: a tap opens a details popover (bridge, host, liveness, every /state field); commands stay in the
panels. Drawn in the console's own idiom — powered lines green, selected RF path cyan, carrier orange.

Liveness comes from `StationSchematicModel` (`lib/store/station_schematic.dart`) and follows the faults bar: the same
two-layer rule, the same standby / antenna-plug suppression (`antPoweredSlots`, shared with `faults_bar.dart`), the
sleeping shack PC and the idle IC-9700 session are not faults. It goes one step further than the fault list: a feed
confirmed off explains its devices — the 13.8 V PSU (`psuPoweredSlots`; PLC #1 and the ESPHome switch drop their LWT
with it, so their bridge-down reads unpowered too), and the PA remote-on relay for the ACOM. Plug power is three-state:
a dead plug bridge or unreachable Shelly draws its bus unknown (grey), never on. SWR thresholds are the tuner panel's
(2.0 warn, 3.0 alarm); the PA's only count while keyed. Plugs show `/state.apower` in W once shelly-power-bridge
publishes it (the metering gap in `../shelly-power-bridge/docs/known-issues.md`), the relay word until then.

Eyeball real renders (bundled fonts, every scheme × scenario) with
`SCHEMATIC_RENDER=1 flutter test test/tool/station_schematic_render_test.dart` → `/tmp/schematic/*.png`
(`SCHEMATIC_TAP=muehle/hf/pa` also opens that block's popover in the running scenario). The whole tablet Station page
(top bar, schematic, power card, faults) renders with `PAGE_RENDER=1 flutter test test/tool/station_page_render_test.dart`
→ `/tmp/station-page/*.png` (plus the other pages, and the HF page under a storm lock as `page-hf-storm.png`). The HTML idiom study that led
to this design is `../sas/station_schematic_variants.html`.

## Antenna mode (HF tab)

The station antenna mode — `normal` | `storm` | `maintenance` — lives on the logic slot `muehle/hf/ant-mode`
(component `antmode`, contract `../antmode/docs/ant-mode-mqtt-api.md`). In storm and maintenance the switch is
grounded, the Ultrabeam elements are retracted and the HF rotator is parked; the **bridges** refuse motion and execute
the park themselves. The console only mirrors the lock so a refused tap is never silent:

- `BusStore.antMode` reads `/state` per the slot's rules (same as `shared/antmode.Parse`): no retained state →
  normal; a locked snapshot holds while antmode's `/status` is offline (a dead owner never unlocks); a malformed one
  keeps the last known mode (counted in `malformedPayloads`); `ts` is not checked.
- `AntModePanel` — on the **Station** page, under the power card in the rail (phones: after it in the scroll
  column); it left the HF page to make room for the DVK keys. The HF page still sees the lock (the locked panels'
  pill bands, the compass pill) and the storm suggestion (faults list). NORMAL / STORM /
  MAINT. keys, each change behind a confirmation dialog (`set_ant_mode`); REPARK (confirmed) while locked; phase,
  park/drift, source, auto exit, wind, presence and the active DWD warnings as mono lines; the storm suggestion
  (`storm_suggested`) as a banner with ENTER STORM (same confirmation) / DISMISS (`dismiss_suggestion`). With antmode
  down the keys are off and a line names the mode that is still enforced.
- Locked controls (greyed, with the reason in the card's pill band): Ultrabeam FORWARD / 180° / BI-DIR / AUTO and
  the 6 m forward correction (RETRACT stays live); the antenna-switch port keys (AUTO/MANUAL stay live — they act
  once the lock is gone); compass tap-to-aim, Mercator tap-to-aim and the selected-station chip in storm **and**
  maintenance (the chip reads `STORM LOCK · parked n°`, or `MAINTENANCE · NUDGE ±5° ONLY`). The HF map rail has
  STOP, which always stays live, plus `+5°` / `−5°` nudge keys in maintenance with `lock.nudge`. The reason
  states only what is confirmed: `parked n°` needs antmode phase `parked` (else `parking → n°` / `parking`, or
  `PARK FAILED`); the switch card's `grounded`
  needs ant-switch `selected: off` (else `grounding…`); the Ultrabeam card's `elements held in` needs ultrabridge
  `retracted` and not `moving` (else `elements not confirmed in`).
- Every `/cmd` to `hf/ant-mode` carries `ts` (UTC, whole seconds): antmode drops a request older than 30 s or more
  than 5 s ahead, so a request retained while antmode was dead never applies hours later. The panel re-checks
  antmode's liveness when the confirmation dialog closes.
- Aiming (`lib/store/aim.dart`, `aimRoute`): under any lock an HF aim (disc, map or chip tap) sends nothing — a tap
  can name any bearing, and one stray tap would slew the brakeless G-450 a full sweep with people at the mast. In
  maintenance with `lock.nudge` the rail's `+5°` / `−5°` keys (`publishNudge`, `maintenanceNudgeStepDeg`) send
  `set_az` = readback ± 5° (step bounded to 5°, target clamped to 0..450, never wrapped mod 360) with
  `"override":"maintenance"` straight to `hf/rotator`, never through beamsteer (even with AUTO on); they are off
  without a readback, the rotator bridge or the link. The rotator bridge does not bound the override itself. The sat
  rotators are not locked by the antenna mode.
- The faults bar carries an amber lock banner or the storm suggestion above the list (station state, not faults); a
  failed park still lands in the list via the slot's `/state.fault`. The station schematic draws an `Ant mode` pill
  beside Beam steer (warn while locked or suggesting, alarm on a fault).

## Split cross-band strip (all pages)

flexbridge's `/state` is the TX slice; while a slice other than slice A holds the TX flag it adds `split`,
`rx_freq_hz` / `rx_band` (slice A = VFO A, where the operator listens and where a logger spot click lands) and
`cross_band` (the two on different ham bands). `BusStore.splitCrossBand` is non-null only while the radio is live
(bridge + device online, link up) and `cross_band` is true; `SplitBandBanner` (`console_screen.dart`, under the
LINK DOWN strip, every page and form factor) then shows an amber full-width line:
`SPLIT CROSS-BAND — RX 17m 18100.0 · TX 20m 14105.0 — TRANSMIT GOES OUT ON 20m`. The TRX pill says `SPLIT` while
split and not keyed. Informational by design — the antenna chain follows the TX slice, cross-band is legal and has
legitimate uses, so nothing is blocked and there is no button; the fix is split-off in SmartSDR or the logger
(`../docs/known-issues.md`, "Split cross-band: warn, do not block").

## Antenna cam (CAM tab)

The CAM tab plays vhfcam-restream's live HLS preview (`/hls/live.m3u8` on the
cam server, default `http://scmino:8083`) and mirrors its radio-audio
controls (`POST /api/cmd/{audio_on,audio_off,power_on}` — audio_on takes the
IC-9700 CI-V session, exactly like the :8083 reference page). Its RECORDING
card starts/stops a server-side recording of the preview (`POST
/api/rec/start|stop`; progress = the `rec` block of `/api/radio-status`, a
REC badge also sits on the feed header). The server enforces the limits and
holds the radio audio while recording; downloads happen on the :8083 page.
Two deliberate platform notes:

- The base URL is a user setting, key `vhfcam_base_url` (CredentialStore,
  editable in the settings sheet, default `http://scmino:8083`). A saved
  value still pointing at shari (`.139`/`.140`/`shari`, pre-2026-09-30 host)
  is treated as unset and resolves to the scmino default
  (`resolveVhfcamBaseUrl`).
- `macos/Runner/Info.plist` carries `NSAppTransportSecurity →
  NSAllowsLocalNetworking` — AVPlayer refuses the cleartext LAN URL without
  it. This is the LAN-scoped exception and deliberately NOT set on iOS
  (see the iPhone section); the web build gets a placeholder instead of the
  feed (no HLS/TS decoder in the browser player).

## Quick reference (docs/quickref/)

`docs/quickref/hf-console-quickref.html` (+ `.pdf`, A4 landscape, one sheet per page) is the operator quick
reference: a seeded tablet render (2x) of each page (Overview, HF, Station, UHF, CAM) with numbered markers and a
legend underneath. A call-out says what the control does or the gesture the label does not show (tap, hold, double-tap), in one or two
short, complete phrases with no background detail; the rest is covered by the sheet's note that unlabeled things do what you think. Generated — do not edit it. Call-outs (title, text, which control) live in
`test/tool/quickref_sheets.dart`, layout in `docs/quickref/template.html`; rebuild with `docs/quickref/build.sh`
(render test + headless Chrome). A call-out names its control by label/tooltip/type/key and the render resolves it to
the control's rect, so markers follow the layout (`marker:` picks the side when the default covers a neighbour). `test/tool/quickref_callouts_test.dart` runs in the normal
`flutter test` and fails when a call-out no longer finds its control — fix the call-out and rebuild the sheets.
Painted content (compass disc, satellite marker, schematic RF path) uses fractional points and is not checked.
`build.sh` also copies the HTML and PDF into the station portal, which serves them at `http://scmino/quickref` and
`/quickref.pdf` (redeploy stationportal to publish; its `go test` fails while a copy is stale).

## Band colors (horstreporter convention)

`AppTheme.bandColor(String band)` in `lib/ui/theme.dart` is the canonical
band-color entry point for this app. The palette is hard-coded to match
horstreporter's `static/utils.js:577-592` `bandColors` table — NOT to the
DC/Paper/Forest theme palettes. Reason: the visual correspondence
with the horstreporter web frontend is deliberate; a spot a user noticed on
the web stays recognizable when it appears on the tablet, regardless of
which theme is active. Grey fallback (`#555555`) matches horstreporter's
`bandColors.all` and is used for unknown / unbanded labels. The full table
and rationale live in `docs/conventions/band-mode-reference.md` — that file
is the source of truth; this app's palette must be kept in sync with it.

## Retained /cmd policy

Retained cmd slots (self-healing steady state): `power/psu-13v8`, `power/antennas` (rotators + Ultrabeam controller plug, ANT PWR toggle), `power/shack-pc-mains` (bwpc mains plug, PC PWR toggle — off asks for confirmation; so do PSU 13.8V off, TRX off and the station STOP, which shuts bwpc down and cuts its mains; the on direction and START publish at once), `hf/switch`, `hf/ant-switch`, `hf/antenna-select`, `hf/beam-steer` (`enable`/`disable` — the smart-rotation toggle survives a beamsteer restart), `uhf/pol-ctrl` (`set_pol` — desired phase re-applies after a controller reboot or broker reconnect, KTD13's deliberate contrast with the one-shot sat rotators).

Retained but one-shot (consumer clears the topic after every execution — a command does NOT re-apply if the bridge restarts): `hf/ant-ctrl`, `hf/ant-mode` (`set_ant_mode` / `repark` / `dismiss_suggestion`; antmode applies, then clears — a request sent during a short antmode restart is applied once it is back, within the 30 s window of the `ts` the console stamps on it).

Non-retained (one-shot): `power/shack-pc` (`sleep` — retained, it would re-sleep the PC on every wake), `hf/pa`, `hf/rotator`, `hf/tuner`, `hf/power-seq` (`start`, `stop`, `auto_start`), `hf/radio` (DVK `play`/`stop`, `set_band`/`set_mode`/`set_mic_profile`/`select_rx`), `uhf/az-rotator`, `uhf/el-rotator` (sat `goto`/`stop` — a stale retained or queued motion must never replay against real antennas), `uhf/radio` (icom9700-radio-bridge, receive-only since 2026-09: the action set is exactly `audio_on`/`audio_off`/`power_on`/`monitor_on`/`monitor_off`/`park_radio` — `park_radio` retunes via the bridge's rigctld on scmino; there is no PTT/arm/tuning path anymore), `hf/auto-op` (75auto: signed `stop`/`approve`/`reject`/`mode`/`touch`/`target`/`arm_cq`/`less_cq`/`band`/`start_session`/`end_session`. 75auto drops a retained command, and each command carries its own `ts` and `cmd_id`).

The machine-readable source of truth is `cmdRetain` in `lib/store/wiring.dart`; keep this list in sync with it.

## Value-key deviations

- `ant-switch` / `antenna-select`: value-key-only, no `action`
- `uhf/radio` actions carry no `value` — the action name is the whole intent (receive-only posture, 2026-09; the per-VFO string-value deviation is gone with the removed tuning actions)
- `tuner.set_inline`: value is a real JSON **bool**
- `tuner.tune`: value is a **string** `"auto"` (legacy `"mem"` / `"full"` accepted by the bridge)

## Build

### Android tablet (APK)

Run the prebuild gate before every release APK:

```bash
cd hf_console
tool/prebuild.sh      # flutter analyze + flutter test
flutter build apk --release
```

Sideload `build/app/outputs/flutter-apk/app-release.apk` onto the tablet.

### Web channel on scmino

There is also a web deployment on scmino (on shari until
2026-10-02) for browser access from the LAN:

```bash
cd hf_console
./deploy.sh           # flutter prebuild + flutter build web + Go bridge + deploy
```

This builds the Flutter web app and a small Go HTTP/WebSocket bridge, then
installs them on scmino as the `hf-console-web` systemd service on port `8091`:

```
https://scmino:8091/
```

The port serves https with the scmino certificate from the station CA (`../pki/README.md`), and the page then uses
`wss://` for `/mqtt`. `deploy.sh` turns TLS on when `/etc/ssl/stationa/` on the host holds the certificate
(`TLS=auto`, or force `TLS=on|off`); the unit gets `SupplementaryGroups=stationa-tls`. A plain-http request on :8091
gets a 308 redirect to https, so old bookmarks keep working. The bridge reloads the certificate files after a renewal
(lego timer) without a restart. A browser must trust the station root, else it shows a certificate warning. The web
login is stored per origin, so the first visit on `https://` asks for the broker login again.

The browser cannot open raw TCP sockets, so the web build uses WebSocket. The
Go bridge (`webbridge/`) serves the static Flutter build at `/` and forwards
the `/mqtt` WebSocket stream byte-for-byte to the station broker
(`-mqtt-broker`, default `scmino:1883` — the scmino station broker,
since 2026-10-31; it was `.50` before, so every redeploy then wrote `.50` into
the unit). The bridge forwards the browser's login unchanged, so that
account must exist on the scmino broker (the web console logs in as `hf`). The page
derives its WebSocket endpoint from its own origin (`Uri.base`), so the build
works on whichever host serves it. The Android APK continues to connect
directly over TCP.

`/mqtt` accepts only a same-host `Origin` (or none, for raw clients): a page from another site gets 403. One
WebSocket message from the browser is limited to 256 KiB; a larger one ends the session. When either side of the relay
ends, the bridge closes both: a broker restart sends the browser a close frame at once (it reconnects), and a browser
that vanished frees its broker connection at once. `webbridge/relay_test.go` covers these.

The web build registers **no service worker** (custom `web/flutter_bootstrap.js`): Flutter's caching worker kept
serving the previous build after a deploy. `deploy.sh` replaces the generated `flutter_service_worker.js` with
`tool/web/flutter_service_worker.js`, a kill switch that clears and unregisters the worker older builds left in
browsers. A plain reload picks up a new deploy (the bridge sends `Cache-Control: no-cache`).

Load size: `deploy.sh` writes a `<file>.gz` next to each compressible file and deletes the `*.symbols` debug files;
the bridge serves the `.gz` with `Content-Encoding: gzip` to browsers that accept it (main.dart.js 3.3 MB → 0.95 MB).
The build uses `--no-web-resources-cdn`, so CanvasKit and the fallback font come from scmino, not gstatic.com: a cold
load needs no internet. Bundled fonts all load before the first frame, so declare only weights the code uses
(SairaCondensed has only 600 and 700).

### iPhone (IPA, self-sideloaded)

The same Flutter app targets iOS. On iPhone the console reflows into a single
vertical scroll (DX map on top, then every control panel) via the
`shortestSide < 600` branch in `_HfPage`; tablets keep the side-by-side grid.
On both, the HF page's DVK keyer (`DvkPanel`: the memory keys + STOP) sits at
the bottom left, pinned and never scrolled: on tablets it closes the left pane
under the antenna stack, on phones it is a bar under the scroll column. A
DVK auto-repeat loop (long press on a key, `DvkAutoRepeat`) is shown and stopped
only there, so a change to another page pauses an armed loop and cuts its own
message off; it stays armed, and a tap on the key back on the HF page resumes it. Band
row, RX antenna (`RxAntennaButton`, ANT 1 ↔ RX A via flexbridge `select_rx`,
label from `/state.rx_input`; RX A on a band above 40m — 30m and up, the
listened-on `rx_band` in split — pulses amber like the Ultrabeam 180°) and mic profiles are the TRX card (`TrxPanel`)
in the right rail / scroll column.

The 75AUTO page has its own phone layout in portrait (`AutoPage._phone`, shortest side under 600 dp): the
status strip with the presence chip, the readouts, and the busy map (`BusyMapStrip`, `lib/ui/auto/busy_map.dart`,
from `/state.station.busy_maps`; a tap shows the other periods) on top. Under them segments fill the height that is
left: NOW (default: the presence card with RENEW PRESENCE, the DX card in short, `DxSummary`, no QRZ picture, and the
newest log lines; marked amber while a proposal waits), DECODES, RX, LOG, and CONTROL (Target, Mode, band pills).
While no session is open, the Start panel takes the place of the segments. Pinned at the bottom: the session line
(`AutoPhoneSessionBar`: END SESSION with a confirmation dialog, and the stop latch with its reason) and Arm CQ and
Stop TX. Tablet portrait keeps the old portrait layout, with the busy map under the readouts. The console stores the
page it shows (`console_page` in shared preferences) and opens on it again; a presence notification still wins.

The presence reminder (`lib/platform/presence_reminder.dart`, iOS only) schedules one local notification before the
presence time of 75auto ends: set in the settings sheet to off, 2, 5 (default) or 10 min, key
`presence_reminder_min`. It schedules only while a live session runs in auto mode with fresh data, and it computes
the time from the view time of bwpc (`now_ms`), never from the phone clock against `ts`. A renewal moves it. Another
mode, the end of the session, a replay or 75auto offline cancel it. Stale data and a link down keep it, because that
is the case of a locked phone. When the lead time already passed, it goes 1 min before the end. The phone sees only
the last state it received, so a renewal from another device while the phone sleeps can make it come too early. A
tap opens the console on the 75AUTO page (`consolePageRequest`). It never sends a command: the operator taps RENEW
PRESENCE. iOS asks for the notification permission the first time a reminder is scheduled. `AppDelegate.swift` sets
the notification-center delegate for the plugin. The plugin is pinned to 19.x: 23.x pulls androidx.core 1.19, which
needs Android Gradle plugin 9.1. Android builds with core library desugaring for it, but the Android app schedules no
reminder (the tablet keeps the console in front in kiosk mode).

Raw-TCP MQTT bypasses iOS App Transport Security (ATS governs only
NSURLSession/HTTP/WS), so **no `NSAllowsArbitraryLoads` is set** — adding it
would be an App-Review red flag and is unnecessary. The DX-spot HTTPS feed is
ATS-safe. Credentials go to the iOS Keychain (`flutter_secure_storage`); no
Keychain Sharing entitlement is needed for a single-app install.

One-time signing setup (interactive, in Xcode — do NOT commit your Apple team
ID to the repo): open `ios/Runner.xcworkspace` → Runner target → Signing &
Capabilities → "Automatically manage signing" → pick your Apple ID. A free
Apple ID yields a 7-day-expiring profile (and 3-apps/week limit); a paid
account gives 1 year.

```bash
cd hf_console
tool/build-ios.sh       # prebuild gate + regen launcher icons + flutter build ipa --release
```

Sideload `build/ios/ipa/hf_console.ipa` via Xcode → Devices and Simulators, or
`ios-deploy --bundle build/ios/ipa/hf_console.ipa`.

A no-signing smoke build (compile + plugin-link check, no Apple ID needed):

```bash
flutter build ios --release --no-codesign
```

## Verification

- `tool/prebuild.sh` passes (`flutter analyze` + `flutter test`)
- `flutter build apk --release` succeeds
- `flutter build ios --release --no-codesign` succeeds (iOS compile + plugin link, no signing needed)
- On the LAN tablet: enter `console` broker creds, confirm subscription traffic via `mosquitto_sub -t 'muehle/#' -v`
- Offline fonts render correctly (no `google_fonts` runtime fetch)
- Reduced motion disables animated transitions
- All touch targets ≥48dp
