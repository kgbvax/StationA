// The readouts row of the 75AUTO page (`auto_readouts.dart`): band and
// mode, the dial, and the transmit box with the slot bar.
import SwiftUI

struct Readouts: View {
    let store: AutoOpStore

    var body: some View {
        let st = store.view?.station
        HStack(spacing: 4 * Theme.k) {
            // The widths of the band column and the band activity column
            // below (`AutoPage`), so the transmit box lines up with the path
            // map and the DX card.
            ReadoutBox(label: "Mode", value: st?.band ?? "?", sub: st?.mode ?? "?")
                .frame(width: AutoPage.bandWidth)
            ReadoutBox(label: "Dial", value: st?.dialHz.map(dialText) ?? "?", sub: "TX DF \(st?.txDf.map(String.init) ?? "?")")
                .frame(width: AutoPage.activityWidth)
            // The transmit box moves faster than the page.
            TimelineView(.periodic(from: .now, by: 0.1)) { ctx in
                TransmitBox(store: store, live: store.live(at: ctx.date))
            }
        }
        .frame(height: 50 * Theme.k)
    }
}

struct ReadoutBox: View {
    let label: String
    let value: String
    let sub: String

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            Text(verbatim: label.uppercased()).font(Theme.display(11)).foregroundStyle(Theme.txtMute)
            HStack(alignment: .firstTextBaseline, spacing: 8 * Theme.k) {
                Text(verbatim: value).font(Theme.mono(23, .semibold)).foregroundStyle(Theme.txt)
                Text(verbatim: sub).font(Theme.mono(11)).foregroundStyle(Theme.txtMute)
            }
            .lineLimit(1)
            .minimumScaleFactor(0.5)
        }
        .padding(EdgeInsets(top: 3 * Theme.k, leading: 10 * Theme.k, bottom: 4 * Theme.k, trailing: 10 * Theme.k))
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .leading)
        .background(Theme.card, ignoresSafeAreaEdges: [])
        .overlay(Rectangle().strokeBorder(Theme.cardLine, lineWidth: 1))
    }
}

struct TransmitBox: View {
    let store: AutoOpStore
    let live: AutoLive

    var body: some View {
        let st = store.view?.station
        let tx = st?.transmitting
        let onAir = tx == true && live.live
        let (text, color): (String, Color) = switch tx {
        case nil: ("TX ?", Theme.txtMute)
        case true?: ("TX", live.live ? Theme.red : blend(Theme.red, 0.55))
        case false?: ("RX", Theme.txtMute)
        }
        HStack(spacing: 10 * Theme.k) {
            // Built as the other readout boxes, so it fits the same height.
            VStack(alignment: .leading, spacing: 0) {
                Text(verbatim: "TRANSMIT").font(Theme.display(11)).foregroundStyle(Theme.txtMute)
                HStack(alignment: .firstTextBaseline, spacing: 10 * Theme.k) {
                    Text(verbatim: text).font(Theme.mono(20, .bold)).foregroundStyle(color)
                    if store.view?.stopUnconfirmed == true {
                        Text(verbatim: "WSJT-X STILL SENDING").font(Theme.mono(12, .bold)).foregroundStyle(Theme.red)
                    }
                }
                .lineLimit(1)
                .minimumScaleFactor(0.5)
            }
            // Only as wide as its text, so the slot bar fills the rest.
            .fixedSize()
            SlotBar(fraction: slotFraction, color: !live.live ? Theme.txtFaint : (tx == true ? Theme.red : Theme.accent))
        }
        .padding(EdgeInsets(top: 3 * Theme.k, leading: 10 * Theme.k, bottom: 4 * Theme.k, trailing: 10 * Theme.k))
        // minHeight 0: never taller than the row, whatever the text.
        .frame(maxWidth: .infinity, minHeight: 0, maxHeight: .infinity, alignment: .leading)
        .background(Theme.card, ignoresSafeAreaEdges: [])
        .overlay(Rectangle().strokeBorder(onAir ? Theme.red : Theme.cardLine, lineWidth: onAir ? 1.4 * Theme.k : 1))
    }

    private var slotFraction: Double {
        guard let o = live.slotOffsetMs, let p = live.periodMs, p > 0 else { return 0 }
        return Double(o) / Double(p)
    }
}

struct SlotBar: View {
    let fraction: Double
    let color: Color

    var body: some View {
        GeometryReader { g in
            ZStack(alignment: .leading) {
                RoundedRectangle(cornerRadius: 2 * Theme.k).fill(Theme.pane)
                RoundedRectangle(cornerRadius: 2 * Theme.k).fill(color)
                    .frame(width: g.size.width * min(max(fraction, 0), 1))
                RoundedRectangle(cornerRadius: 2 * Theme.k).strokeBorder(Theme.cardLineHi, lineWidth: 1)
            }
        }
        .frame(height: 7 * Theme.k)
    }
}
