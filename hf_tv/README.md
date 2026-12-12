# hf_tv

hf_tv shows the 75AUTO page of hf_console on the Apple TV in the shack. It is a SwiftUI app for tvOS 17 and later. It subscribes to the auto-op slot of 75auto (`muehle/hf/auto-op`) on the station broker. It also sends five signed commands on the `/cmd` topic of the slot, as the 75AUTO page does: Stop TX, presence, Arm CQ, the mode, and the band request.

The wire contract is `docs/interfaces/auto-op-mqtt-api.md` in the 75auto repository. The reference implementation is the 75AUTO page of hf_console (`../hf_console/lib/ui/auto/` and `../hf_console/lib/store/auto_op.dart`).

## What the screen shows

The layout follows the landscape 75AUTO page of hf_console, at twice its size for reading across the room:

- The status strip: the session state when the session does not run (OFFLINE, stopped, and so on), REPLAY, the mode with the presence countdown, TX or RX with the slot bar, and the age of the data in a pill of fixed width (RETAINED, the host and age, or DATA STALE).
- The readouts band and mode, and the dial, above the band column and the band activity. To their right, the RATE box: the logged QSOs per hour on the current band, as the mean of the last 30 minutes on that band, in the band color, with a graph of the last 60 minutes in the band colors and a tick for each QSO. A band needs 5 minutes before its rate shows. The TV collects the QSOs while it runs (75auto sends only 12 log lines), so after a start, a gap of more than 2 minutes, or a step back of the bwpc clock it shows less time. A replay adds nothing.
- The BUSY box, between the dial and the RATE box: the share of 200 to 3000 Hz that stations occupied in the last 6 minutes, in the periods of the next reply (`station.congestion`), and the occupancy at the TX offset (amber from 50%), with a clearer offset when one exists. "?" without data, "–" before the first received period.
- The band column with the band values, the current band, a band change in progress, and better bands (a thin green line). A band without a value shows a dash and is dimmed. Under the value, the beam sector of the needed stations of the band (`bands[].beam`, for example WSW), when 75auto has one.
- The band activity, the path map, and the DX card with the QSO stage chips, the callbook picture, name, and distance.
- The QSO stage chips CALL, RPT, R+RPT, RR73 and LOG follow the newest message between the DX and this station, in either direction (`station.qso_stage`). The current chip is filled and carries an arrow: → for a message 75auto sent, ← for one the DX sent (`station.qso_stage_from`). The chips before it are green, the chips after it dark, so the row steps back when the DX repeats a message. Before the first message with a new target, CALL shows with a wide accent outline: 75auto is about to call.
- The path map replaces the RX frequency list of hf_console. It draws the great circle (short path) from the own grid to the DX station on an Apple Maps map, with the bearing and the distance in its title. 75auto publishes both ends in `station.path`. Without them, the card shows "no position". While the radio is on 6 m to 20 m (the bands of the beam), the map also draws the radiation cone of the HF beam, light and mostly transparent, as on the compass of the hf_console HF page: the azimuth from `muehle/hf/rotator` (`az`, only while its `/status` is `online`) and the direction from `muehle/hf/ant-ctrl` (`direction`). The cones show only while the antenna switch has the beam selected (`muehle/hf/ant-switch`, `selected` is `port4`), or when the selection is unknown. Forward and reverse show one cone of ±30°, bidirectional two of ±45°; the back lobe is amber. The map stays framed on the path.
- The action log, or the error line with the input faults.

## Controls

Move the focus with the Siri Remote and press the touch surface to select. The focused control grows and glows, without a frame line, because a frame line on a band or a button shows its state. The focus starts on the mode pill. 10 s after the last touch or press on the remote, the glow goes away and the focus goes back to the mode pill, so a TV left alone shows only the states. The first touch or press after that only brings the glow back: a press within 0.4 s of it sends nothing, except on Stop TX, which always acts.

- The mode pill in the status strip sends presence (`touch`). In auto mode this restarts the presence time.
- The Mode card sends `mode` with `observe`, `confirm`, or `auto`. A press on the active mode sends nothing.
- A band of the band column sends `band` with that band, for example `17m`. It is a request, not a QSY: the rules change band when no QSO runs. The band shows with an amber border until the radio is on it. The feedback line of the Mode card shows BAND 17m SENT, ACCEPTED, REFUSED, or NO ANSWER. The current band and the bands outside the band table of 75auto take no focus.
- Arm CQ sends `arm_cq`. The rules may then call CQ for 1 hour. Each press while armed adds 25% to the share of cycles in which a CQ wins over the calls to needed stations. It is on only in auto mode, and it shows the time left and that share.
- Stop TX sends `stop`: the operator stop, the latch and Halt Tx. It has a red border while 75auto transmits. It stays on with stale data and in a replay. Its own line shows STOP SENT, STOP NOT CONFIRMED after 3 s without a result, STOP REFUSED, WSJT-X STILL SENDING, or LATCHED. A latched stop ends only at the station, or with the end of the session.

Stop TX is off only without the link, with 75auto offline, with the commands off at bwpc, or without a key. Every other control is also off while the data is stale or the session is a replay. The Mode card shows the reason: LINK DOWN, 75auto offline, DATA STALE, commands off at bwpc, stop only (replay or `commands = "stop"`), or no key. After a press it shows SENT, ACCEPTED, REFUSED with the reason, or NO ANSWER after 5 s without a result.

The controls of hf_console that hf_tv leaves out are Target, Approve, Reject, and Start. Without a session, the band activity column shows the session state.

## Settings

Press Play/Pause on the Siri Remote to open the settings. Without a stored login, the app connects to `scmino`, port 1883, as user `hf`, with the built-in password. If the build has no built-in password, the settings open by themselves.

- Broker host (default `scmino`), port (default 1883), user (default `hf`), and password. Leave the password empty to use the built-in password.
- The 75auto command key: the 64 hex digits of the file of `remote.key_file` on bwpc. A key entered here replaces the built-in key. Without any key, the controls stay off. The screen never shows a stored key. Leave the field empty to keep it, or use Remove key.

The broker password and the entered key are in the Keychain of the Apple TV.

## Built-in key and password

The build puts the 75auto command key and the broker password of user `hf` from `Config/Key.xcconfig` into the app, so the Apple TV needs no entry. Git ignores that file. Write it once on the Mac that builds:

```
// The 75auto command key, built into the app. Not in git.
HFTV_AUTO_OP_KEY = <64 hex digits of remote.key_file on bwpc>
// The broker password of user hf, hex of the UTF-8 text. Not in git.
HFTV_MQTT_PASSWORD_HEX = <hex of the password>
```

The password is hex because `//` starts a comment in an xcconfig file. To make the hex of a password in the clipboard:

```bash
pbpaste | tr -d '\n' | xxd -p | tr -d '\n'
```

`Config/Base.xcconfig` includes `Key.xcconfig` if it exists. Without it, the app has no built-in key and no built-in password. Both are in plain text in the Info.plist of the built app, so do not give the app to other people. If the key or the password changes, write the new value and build again.

The callbook picture in the DX card loads from the URL in `station.dx_image`, http or https, as in hf_console. So the app allows plain http loads (`NSAllowsArbitraryLoads` in `project.yml`).

## Build and install

The core (MQTT client, parser, store, command signing, and text rules) is in `Shared/`. It is also a Swift package, so its tests run on the Mac:

```bash
swift test
```

The Xcode project comes from `project.yml`. If you add or remove a source file, generate it again:

```bash
xcodegen generate
```

Build for the tvOS Simulator:

```bash
xcodebuild -project HFTV.xcodeproj -scheme HFTV -destination 'generic/platform=tvOS Simulator' build
```

To install on the Apple TV, open `HFTV.xcodeproj` in Xcode, select your team under Signing, pair the Apple TV under Window > Devices and Simulators, and run the HFTV scheme on it.

## Look at it without the station

`tool/fake_auto_op.sh` publishes a made-up session to a local broker:

```bash
mosquitto -p 18830
```

```bash
tool/fake_auto_op.sh 127.0.0.1 18830
```

Set the hf_tv login to host 127.0.0.1, port 18830, and an empty user. The Simulator reaches the Mac at 127.0.0.1. Stop the script to see DATA STALE after 6 s. Set `DX_IMAGE=<url>` for the script to show a callbook picture, for example a file served with `python3 -m http.server`. A Debug build stores a test key at launch from `SIMCTL_CHILD_HFTV_TEST_KEY=<64 hex>`. The script does not answer commands, so a press shows NO ANSWER after 5 s.

To send real commands through the client to the local broker:

```bash
HFTV_BROKER_PORT=18830 swift test --filter BrokerIntegrationTests
```

## Icon

The app icon is the 75auto icon (`assets/icon/icon-1024.png` in the 75auto repository), in the layered 16:10 form that tvOS wants. The top shelf images are a banner with a polar plot of the own station, the beam cone, DX paths, and the 75auto lettering. To build them again after the 75auto icon changes (needs Pillow):

```bash
python3 tool/make_icon.py ~/dev/75auto/assets/icon/icon-1024.png HFTV/Assets.xcassets
```

## License

AGPL-3.0, as the rest of the repository. The fonts in `HFTV/Fonts` are IBM Plex and Saira Condensed under the SIL Open Font License (`OFL-*.txt`), the same files as in hf_console, plus IBM Plex Mono ExtraLight from github.com/IBM/plex.
