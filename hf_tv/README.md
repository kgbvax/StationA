# hf_tv

hf_tv shows the 75AUTO page of hf_console on the Apple TV in the shack. It is a SwiftUI app for tvOS 17 and later. It is read only. It subscribes to the auto-op slot of 75auto (`muehle/hf/auto-op`) on the station broker and never publishes. So it holds no command key and cannot send a command to the station.

The wire contract is `docs/interfaces/auto-op-mqtt-api.md` in the 75auto repository. The reference implementation is the 75AUTO page of hf_console (`../hf_console/lib/ui/auto/` and `../hf_console/lib/store/auto_op.dart`).

## What the screen shows

The layout follows the landscape 75AUTO page of hf_console, at twice its size for reading across the room:

- The status strip: session state or OFFLINE, REPLAY, the mode with the presence countdown, the UTC time, and the age of the data (RETAINED, the host and age, or DATA STALE).
- The readouts: band and mode, the dial, and TX or RX with the slot bar.
- The band column with the band values, the current band, a band change in progress, and better bands.
- The band activity, the RX frequency list, and the DX card with the QSO stage chips, the callbook picture, name, and distance.
- The action log, or the error line with the input faults.

The controls of hf_console are left out: Target, Mode, Arm CQ, Stop TX, Approve, Reject, and Start. Without a session, the band activity column shows the session state.

## Broker account

Use the read-only broker user `tv` (`../mqtt-broker/acl.conf.example`). It can read the four auto-op planes and write nothing. If the user is not on the scmino broker yet, add it there as the broker README describes.

Press Play/Pause on the Siri Remote to open the settings: host (default `scmino`), port (default 1883), user, and password. The settings open by themselves while no login is stored. The password is in the Keychain of the Apple TV.

## Build and install

The core (MQTT client, parser, store, and text rules) is in `Shared/`. It is also a Swift package, so its tests run on the Mac:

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

Set the hf_tv login to host 127.0.0.1, port 18830, and an empty user. The Simulator reaches the Mac at 127.0.0.1. Stop the script to see DATA STALE after 6 s.

## License

AGPL-3.0, as the rest of the repository. The fonts in `HFTV/Fonts` are IBM Plex and Saira Condensed under the SIL Open Font License (`OFL-*.txt`), the same files as in hf_console.
