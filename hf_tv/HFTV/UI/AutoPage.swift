// The 75AUTO page for the TV (`auto_page.dart`, landscape):
//
//   status strip: mode pill (a press sends presence) | transmit | age
//   band and mode | dial          | rate                   |
//   band column   | band activity | path map     | DX card |
//                 | Mode card     | Arm CQ | Stop TX |
//   action log, or the error line
//
// Without a session, the band activity column shows the session state in
// place of the start panel of hf_console.
import SwiftUI

struct AutoPage: View {
    let store: AutoOpStore
    let commander: AutoCommander

    /// The widths of the band column and the band activity column, with the
    /// Mode and Dial readouts on top of them.
    static let bandWidth = 94 * Theme.k
    static let activityWidth = 213 * Theme.k
    static let readoutHeight = 50 * Theme.k

    /// The mode pill has the focus: the resting place of the focus, because
    /// a press there only sends presence.
    @FocusState private var pillFocused: Bool
    @Environment(RemoteActivity.self) private var activity

    var body: some View {
        TimelineView(.periodic(from: .now, by: 0.25)) { ctx in
            let live = store.live(at: ctx.date)
            let st = store.view?.station
            let gap = 4 * Theme.k
            VStack(spacing: gap) {
                if !store.linkUp {
                    LinkDownBanner(reason: store.linkReason)
                }
                StatusStrip(store: store, commander: commander, live: live, pillFocus: $pillFocused)
                // The readouts span the page, as in hf_console: Mode over the
                // band column, Dial over the band activity, RATE over the
                // path map and the DX card.
                HStack(spacing: gap) {
                    ReadoutBox(label: "Mode", value: st?.band ?? "?", sub: st?.mode ?? "?")
                        .frame(width: Self.bandWidth)
                    ReadoutBox(label: "Dial", value: st?.dialHz.map(dialText) ?? "?",
                               sub: "TX DF \(st?.txDf.map(String.init) ?? "?")")
                        .frame(width: Self.activityWidth)
                    BusyBox(station: st).frame(width: 150 * Theme.k)
                    RateBox(store: store)
                }
                .frame(height: Self.readoutHeight)
                HStack(spacing: gap) {
                    BandColumn(store: store, commander: commander, live: live)
                        .frame(width: Self.bandWidth)
                    VStack(spacing: gap) {
                        if sessionOpen {
                            BandActivity(store: store)
                        } else {
                            NoSession(store: store)
                        }
                        ModeCard(store: store, commander: commander, live: live).frame(height: 70 * Theme.k)
                    }
                    // Narrower without the offset column. The path map takes the rest.
                    .frame(width: Self.activityWidth)
                    VStack(spacing: gap) {
                        PathMap(store: store)
                        HStack(spacing: gap) {
                            ArmCqCard(store: store, commander: commander, live: live)
                            StopTxButton(store: store, commander: commander)
                        }
                        // As tall as the mode buttons, and level with them: the
                        // Mode card is 70 high, with a 22 title strip and a
                        // padding of 2 around the buttons.
                        .frame(height: 44 * Theme.k)
                        .padding(.bottom, 2 * Theme.k)
                    }
                    DxCard(store: store, live: live).frame(width: 256 * Theme.k)
                }
                Group {
                    if let e = errorLineText(error: store.view?.error, faults: store.inputFaultsNow) {
                        ErrorLine(text: e)
                    } else {
                        ActionLogStrip(store: store)
                    }
                }
                .frame(height: 36 * Theme.k)
            }
        }
        .background(Theme.page)
        // The focus starts on the mode pill, and goes back to it when the
        // focus look fades, so a later press without looking only sends
        // presence. The pill is off without data, so try again shortly.
        .task {
            for _ in 0..<20 where !pillFocused {
                pillFocused = true
                try? await Task.sleep(for: .milliseconds(500))
            }
        }
        .onChange(of: activity.shown) { _, shown in
            if !shown { pillFocused = true }
        }
    }

    /// hf_console shows the start panel while no session is open.
    private var sessionOpen: Bool {
        guard let s = store.view?.session?.state else { return store.view == nil }
        return s == "running" || s == "connecting"
    }
}

struct NoSession: View {
    let store: AutoOpStore

    var body: some View {
        AutoCard(title: "Session") {
            VStack(alignment: .leading, spacing: 6 * Theme.k) {
                Text(verbatim: sessionPill(store).text)
                    .font(Theme.display(17, .bold))
                    .foregroundStyle(Theme.color(sessionPill(store).tone))
                Text(verbatim: "Start a session at the station or in hf_console.")
                    .font(Theme.body(11))
                    .foregroundStyle(Theme.txtMute)
            }
            .padding(8 * Theme.k)
        }
    }
}

struct LinkDownBanner: View {
    let reason: String

    var body: some View {
        Text(verbatim: reason.isEmpty ? "LINK DOWN" : "LINK DOWN · \(reason)")
            .font(Theme.display(13, .semibold))
            .foregroundStyle(Theme.red)
            .lineLimit(1)
            .frame(maxWidth: .infinity)
            .frame(height: 24 * Theme.k)
            .background(blend(Theme.red, 0.12), ignoresSafeAreaEdges: [])
            .overlay(Rectangle().strokeBorder(blend(Theme.red, 0.7), lineWidth: 1))
    }
}
