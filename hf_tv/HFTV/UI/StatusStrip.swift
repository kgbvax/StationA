// The status strip of the 75AUTO page (`auto_top_bar.dart`): the session
// pill unless the session runs, REPLAY, mode with the presence countdown,
// transmit with the slot bar, and the age of the data. The TV page leaves
// out the UTC clock of hf_console. A press on the mode pill sends presence
// (`touch`) while the gate is open.
import SwiftUI

struct StatusStrip: View {
    let store: AutoOpStore
    let commander: AutoCommander
    let live: AutoLive
    /// The page keeps the focus on the mode pill when the remote rests.
    var pillFocus: FocusState<Bool>.Binding
    @Environment(RemoteActivity.self) private var activity

    var body: some View {
        let gate = autoOperateGate(store, live, keyStored: commander.keyStored)
        HStack(spacing: 6 * Theme.k) {
            Text(verbatim: "75AUTO")
                .font(Theme.display(15, .bold))
                .tracking(0.1 * 16 * Theme.k)
                .foregroundStyle(Theme.txt)
                .padding(.trailing, 6 * Theme.k)
            // A running session needs no pill; OFFLINE, stopped and the
            // other states still show.
            if store.view?.session?.state != "running" || store.status != "online" {
                PillView(pill: sessionPill(store))
            }
            if store.view?.session?.source == "replay" {
                PillView(pill: Pill(text: "REPLAY", tone: .amber, filled: true))
            }
            Button {
                guard activity.pressAllowed() else { return }
                commander.send(.presence)
            } label: {
                // A fixed width, so the pill does not move with its text
                // (the countdown digits of the font are not all one width).
                PillView(pill: modePill(store.view, live), width: 160 * Theme.k)
            }
            .buttonStyle(PresenceButtonStyle(problem: commander.problemControl(gate: gate, now: Date()) == .presence))
            .disabled(gate != nil)
            .focused(pillFocus)
            // The transmit box moves faster than the page.
            TimelineView(.periodic(from: .now, by: 0.1)) { ctx in
                TransmitBox(store: store, live: store.live(at: ctx.date))
            }
            // A fixed width, so the pill does not change size with its text.
            PillView(pill: agePill(host: store.meta?.host, live), width: 140 * Theme.k)
        }
        .frame(height: 36 * Theme.k)
    }
}

struct PillView: View {
    let pill: Pill
    /// A fixed width, or nil to fit the text.
    var width: CGFloat? = nil

    var body: some View {
        let c = Theme.color(pill.tone)
        HStack(spacing: 5 * Theme.k) {
            if pill.dot {
                Circle().fill(c).frame(width: 9 * Theme.k, height: 9 * Theme.k)
            }
            Text(verbatim: pill.text)
                .font(Theme.display(13, .semibold))
                .tracking(0.06 * 14 * Theme.k)
                .foregroundStyle(pill.filled ? Theme.activeButtonText : c)
                .monospacedDigit()
                .lineLimit(1)
                .minimumScaleFactor(0.7)
        }
        .padding(.horizontal, 10 * Theme.k)
        .frame(width: width, height: 36 * Theme.k)
        .background(RoundedRectangle(cornerRadius: 4 * Theme.k).fill(pill.filled ? c : Theme.pane))
        .overlay(RoundedRectangle(cornerRadius: 4 * Theme.k).strokeBorder(blend(c, 0.7), lineWidth: 1))
    }
}

/// The mode pill as the presence button, with the TV focus look.
struct PresenceButtonStyle: ButtonStyle {
    var problem = false

    func makeBody(configuration: Configuration) -> some View {
        PresenceBody(configuration: configuration, problem: problem)
    }

    private struct PresenceBody: View {
        let configuration: Configuration
        let problem: Bool
        @Environment(\.isFocused) private var focused

        var body: some View {
            configuration.label
                .overlay {
                    if problem {
                        RoundedRectangle(cornerRadius: 4 * Theme.k)
                            .strokeBorder(Theme.amber, lineWidth: 1.4 * Theme.k)
                    }
                }
                .tvFocus(focused, pressed: configuration.isPressed)
        }
    }
}
