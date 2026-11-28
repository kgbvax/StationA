// The controls of the TV page, as on the hf_console 75AUTO page
// (`auto_controls.dart`, `auto_top_bar.dart`): the mode buttons with the
// feedback line, Arm CQ, and presence on the mode pill. Each is a focusable
// button for the Siri Remote. A button is off while the gate has a reason.
import SwiftUI

/// The look of a control button, with a clear focus ring for the TV.
struct ControlButtonStyle: ButtonStyle {
    var active = false
    var problem = false

    func makeBody(configuration: Configuration) -> some View {
        ControlBody(configuration: configuration, active: active, problem: problem)
    }

    private struct ControlBody: View {
        let configuration: Configuration
        let active: Bool
        let problem: Bool
        @Environment(\.isFocused) private var focused
        @Environment(\.isEnabled) private var enabled

        var body: some View {
            let line = focused ? Theme.txt : problem ? Theme.amber : active ? Theme.accent : Theme.cardLine
            configuration.label
                .frame(maxWidth: .infinity, maxHeight: .infinity)
                .background(active ? Theme.accentDim : Theme.pane, ignoresSafeAreaEdges: [])
                .overlay(RoundedRectangle(cornerRadius: 4 * Theme.k)
                    .strokeBorder(line, lineWidth: focused ? 2 * Theme.k : (active || problem ? 1.4 * Theme.k : 1)))
                .clipShape(RoundedRectangle(cornerRadius: 4 * Theme.k))
                .scaleEffect(focused ? 1.04 : configuration.isPressed ? 0.97 : 1)
                .opacity(enabled ? 1 : 0.8)
                .animation(.easeOut(duration: 0.12), value: focused)
        }
    }
}

/// The Mode card: Observe, Confirm, Auto, and the feedback line.
struct ModeCard: View {
    let store: AutoOpStore
    let commander: AutoCommander
    let live: AutoLive

    var body: some View {
        let gate = autoOperateGate(store, live, keyStored: commander.keyStored)
        let line = commander.line(gate: gate, now: Date())
        let problem = commander.problemControl(gate: gate, now: Date())
        let mode = store.view?.session?.mode
        AutoCard(title: "Mode") {
            Text(verbatim: line?.text ?? "")
                .font(Theme.mono(10, .semibold))
                .foregroundStyle(Theme.color(line?.tone ?? .mute))
                .lineLimit(1)
                .minimumScaleFactor(0.6)
        } content: {
            HStack(spacing: 3 * Theme.k) {
                ForEach(["observe", "confirm", "auto"], id: \.self) { m in
                    let c = AutoControl.mode(m)!
                    let active = mode == m
                    Button {
                        // A press on the active mode sends nothing.
                        if !active { commander.send(c, .string(m)) }
                    } label: {
                        Text(verbatim: c.label)
                            .font(Theme.display(13, .semibold))
                            .tracking(0.04 * 14 * Theme.k)
                            .foregroundStyle(active ? blend(Theme.accent, 0.8) : gate == nil ? Theme.txt : Theme.txtFaint)
                    }
                    .buttonStyle(ControlButtonStyle(active: active, problem: problem == c))
                    .disabled(gate != nil)
                }
            }
            .padding(2 * Theme.k)
        }
    }
}

/// Arm CQ: the rules may call CQ for 30 minutes. Only in auto mode.
struct ArmCqCard: View {
    let store: AutoOpStore
    let commander: AutoCommander
    let live: AutoLive

    var body: some View {
        let gate = autoOperateGate(store, live, keyStored: commander.keyStored)
        let auto = store.view?.session?.mode == "auto"
        let on = gate == nil && auto
        let t = armCqText(store.view, live)
        let problem = commander.problemControl(gate: gate, now: Date()) == .armCq
        let text = t.armed ? blend(Theme.accent, 0.9) : (on ? Theme.txt : Theme.txtFaint)
        Button {
            commander.send(.armCq)
        } label: {
            VStack(spacing: 0) {
                Text(verbatim: t.top)
                    .font(Theme.display(15, .bold))
                    .tracking(0.06 * 16 * Theme.k)
                    .foregroundStyle(text)
                if let sub = t.sub {
                    Text(verbatim: sub)
                        .font(Theme.mono(11, .semibold))
                        .foregroundStyle(t.armed ? text : Theme.txtMute)
                }
            }
        }
        .buttonStyle(ControlButtonStyle(active: t.armed, problem: problem))
        .disabled(!on)
    }
}

/// Stop TX: the operator stop, the latch and Halt Tx (`_StopTx` of
/// hf_console). It stays on with stale data and in a replay, and it never
/// locks. Red border while 75auto transmits.
struct StopTxButton: View {
    let store: AutoOpStore
    let commander: AutoCommander

    var body: some View {
        let gate = autoStopGate(store, keyStored: commander.keyStored)
        let on = gate == nil
        let line = commander.stopLine(gate: gate, view: store.view, now: Date())
        let hot = on && store.view?.station?.transmitting == true
        let label = hot ? Theme.txt : Theme.txtFaint
        Button {
            commander.send(.stop)
        } label: {
            VStack(spacing: 2 * Theme.k) {
                HStack(spacing: 8 * Theme.k) {
                    Rectangle().fill(label).frame(width: 13 * Theme.k, height: 13 * Theme.k)
                    Text(verbatim: "STOP TX")
                        .font(Theme.display(19, .bold))
                        .tracking(0.08 * 20 * Theme.k)
                        .foregroundStyle(label)
                }
                if let line, !line.text.isEmpty {
                    Text(verbatim: line.text)
                        .font(Theme.mono(10, .semibold))
                        .foregroundStyle(Theme.color(line.tone))
                        .lineLimit(1)
                        .minimumScaleFactor(0.6)
                }
            }
            .padding(.horizontal, 6 * Theme.k)
        }
        .buttonStyle(StopButtonStyle(hot: hot))
        .disabled(!on)
    }
}

struct StopButtonStyle: ButtonStyle {
    var hot: Bool

    func makeBody(configuration: Configuration) -> some View {
        StopBody(configuration: configuration, hot: hot)
    }

    private struct StopBody: View {
        let configuration: Configuration
        let hot: Bool
        @Environment(\.isFocused) private var focused

        var body: some View {
            let line = focused ? Theme.txt : hot ? Theme.red : Theme.cardLine
            configuration.label
                .frame(maxWidth: .infinity, maxHeight: .infinity)
                .background(hot ? blend(Theme.red, 0.12) : Theme.pane, ignoresSafeAreaEdges: [])
                .overlay(RoundedRectangle(cornerRadius: 4 * Theme.k)
                    .strokeBorder(line, lineWidth: (focused || hot ? 2 : 1.4) * Theme.k))
                .clipShape(RoundedRectangle(cornerRadius: 4 * Theme.k))
                .scaleEffect(focused ? 1.04 : configuration.isPressed ? 0.97 : 1)
                .animation(.easeOut(duration: 0.12), value: focused)
        }
    }
}
