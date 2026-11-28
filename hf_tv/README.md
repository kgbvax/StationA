# hf_tv

hf_tv shows the 75AUTO page of hf_console on the Apple TV in the shack. It is a SwiftUI app for tvOS 17 and later. It subscribes to the auto-op slot of 75auto (`muehle/hf/auto-op`) on the station broker. It also sends three signed commands on the `/cmd` topic of the slot, as the 75AUTO page does: presence, Arm CQ, and the mode.

The wire contract is `docs/interfaces/auto-op-mqtt-api.md` in the 75auto repository. The reference implementation is the 75AUTO page of hf_console (`../hf_console/lib/ui/auto/` and `../hf_console/lib/store/auto_op.dart`).

## What the screen shows

The layout follows the landscape 75AUTO page of hf_console, at twice its size for reading across the room:

- The status strip: session state or OFFLINE, REPLAY, the mode with the presence countdown, the UTC time, and the age of the data (RETAINED, the host and age, or DATA STALE).
- The readouts: band and mode, the dial, and TX or RX with the slot bar.
- The band column with the band values, the current band, a band change in progress, and better bands.
- The band activity, the RX frequency list, and the DX card with the QSO stage chips, the callbook picture, name, and distance.
- The action log, or the error line with the input faults.

## Controls

Move the focus with the Siri Remote and press the touch surface to select:

- The mode pill in the status strip sends presence (`touch`). In auto mode this restarts the presence time.
- The Mode card sends `mode` with `observe`, `confirm`, or `auto`. A press on the active mode sends nothing.
- Arm CQ sends `arm_cq`. The rules may then call CQ for 30 minutes. It is on only in auto mode, and it shows the time left.

A control is off while 75auto cannot take the command. The Mode card shows the reason: LINK DOWN, 75auto offline, DATA STALE, commands off at bwpc, stop only (replay or `commands = "stop"`), or no key. After a press it shows SENT, ACCEPTED, REFUSED with the reason, or NO ANSWER after 5 s without a result.

The controls of hf_console that hf_tv leaves out are Target, Stop TX, Approve, Reject, the band request, and Start. Without a session, the band activity column shows the session state.

## Settings

Press Play/Pause on the Siri Remote to open the settings. The settings open by themselves while no login is stored.

- Broker host (default `scmino`), port (default 1883), user (default `hf`), and password.
- The 75auto command key: the 64 hex digits of the file of `remote.key_file` on bwpc. Without a key, the controls stay off. The screen never shows a stored key. Leave the field empty to keep it, or use Remove key.

The broker password and the key are in the Keychain of the Apple TV.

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

Set the hf_tv login to host 127.0.0.1, port 18830, and an empty user. The Simulator reaches the Mac at 127.0.0.1. Stop the script to see DATA STALE after 6 s. A Debug build stores a test key at launch from `SIMCTL_CHILD_HFTV_TEST_KEY=<64 hex>`. The script does not answer commands, so a press shows NO ANSWER after 5 s.

To send real commands through the client to the local broker:

```bash
HFTV_BROKER_PORT=18830 swift test --filter BrokerIntegrationTests
```

## License

AGPL-3.0, as the rest of the repository. The fonts in `HFTV/Fonts` are IBM Plex and Saira Condensed under the SIL Open Font License (`OFL-*.txt`), the same files as in hf_console.
