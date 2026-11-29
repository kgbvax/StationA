# CLAUDE.md: hf_tv

hf_tv is the 75AUTO page of hf_console on the Apple TV, with Stop TX, presence, Arm CQ, the mode, and the band request: SwiftUI, tvOS 17 and later, Swift 6, no third-party packages. See `README.md` for what it shows and how to build it.

## Rules

- hf_tv sends only five commands: `stop` (Stop TX), `touch` (the mode pill), `mode`, `arm_cq`, and `band` (a band of the band column, under the operate gate). Each is signed as hf_console signs it (`Shared/AutoCommand.swift`, contract §7.2) and goes out only on a press, never on its own. The gates (`autoStopGate`, `autoOperateGate`) follow the stop and operate gates of hf_console: Stop TX stays on with stale data and in a replay, and never locks. The key is read at each press, from the Keychain or else the built-in key of `Config/Key.xcconfig`, and never shown. The broker password is from the Keychain, or else the built-in password of the same file. Never commit `Config/Key.xcconfig`.
- The wire contract is `docs/interfaces/auto-op-mqtt-api.md` in the 75auto repository. The reference behavior is the 75AUTO page of hf_console. When hf_console changes a display rule of the page, port the change here.
- `Shared/` is platform-neutral (Foundation, Network, Observation, CryptoKit). It holds no SwiftUI and no colors: text rules return a `Tone`, and `HFTV/UI/Theme.swift` maps it to the `dc` tokens of `../hf_console/lib/ui/theme.dart`.
- Reading rules of the parser (`Shared/AutoOp.swift`), as in hf_console: a type guard per key, nil for a wrong type, a missing decode boolean is false, a wrong structure makes the document malformed, and the store keeps the last good view.
- Freshness (`Shared/AutoOpStore.swift`): fresh after a `/beat` or a non-retained `/state` with a new `seq`; stale after 6 s while a session runs or connects, 25 s otherwise, and at once when the link is down. Never compare `ts` with the local clock.
- Text from outside (decode text, calls, reasons) shows with `Text(verbatim:)`, never as Markdown.
- Backgrounds use `.background(color, ignoresSafeAreaEdges: [])`, so a box at the edge of the safe area does not paint into the TV overscan area.

## Commands

- Core tests on the Mac: `swift test`
- Project: `xcodegen generate` after you add or remove a source file
- Build: `xcodebuild -project HFTV.xcodeproj -scheme HFTV -destination 'generic/platform=tvOS Simulator' build`
- Test data: `mosquitto -p 18830`, then `tool/fake_auto_op.sh 127.0.0.1 18830`
