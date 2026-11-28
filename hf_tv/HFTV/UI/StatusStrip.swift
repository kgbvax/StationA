// The status strip of the 75AUTO page (`auto_top_bar.dart`): session,
// REPLAY, mode with the presence countdown, and the age of the data. The
// mode pill only shows: hf_tv sends no presence touch.
import SwiftUI

struct StatusStrip: View {
    let store: AutoOpStore
    let live: AutoLive

    var body: some View {
        HStack(spacing: 6 * Theme.k) {
            Text(verbatim: "75AUTO")
                .font(Theme.display(15, .bold))
                .tracking(0.1 * 16 * Theme.k)
                .foregroundStyle(Theme.txt)
                .padding(.trailing, 6 * Theme.k)
            PillView(pill: sessionPill(store))
            if store.view?.session?.source == "replay" {
                PillView(pill: Pill(text: "REPLAY", tone: .amber, filled: true))
            }
            PillView(pill: modePill(store.view, live))
            Spacer(minLength: 0)
            Text(verbatim: "UTC " + utcHms(Date()))
                .font(Theme.mono(13, .semibold))
                .foregroundStyle(Theme.txtMute)
                .padding(.trailing, 6 * Theme.k)
            PillView(pill: agePill(host: store.meta?.host, live))
        }
        .frame(height: 36 * Theme.k)
    }
}

struct PillView: View {
    let pill: Pill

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
                .lineLimit(1)
        }
        .padding(.horizontal, 10 * Theme.k)
        .frame(height: 36 * Theme.k)
        .background(RoundedRectangle(cornerRadius: 4 * Theme.k).fill(pill.filled ? c : Theme.pane))
        .overlay(RoundedRectangle(cornerRadius: 4 * Theme.k).strokeBorder(blend(c, 0.7), lineWidth: 1))
    }
}
