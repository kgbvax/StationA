// The band column of the 75AUTO page (`band_selector.dart`): the current
// band, a band change in progress, a better band (more than 10 % more
// points, a thin green line), and dimmed the bands without a value and the
// fixed HF bands outside the band table.
//
// A press on a band of the table sends a signed `band` request to 75auto.
// The rules change band when no QSO runs, so the press is a request, not a
// QSY: the requested band shows with an amber border until the radio is on
// it. The press needs the same gate as the mode buttons. The current band
// and the bands outside the table take no focus.
import SwiftUI

struct BandColumn: View {
    let store: AutoOpStore
    let commander: AutoCommander
    let live: AutoLive

    var body: some View {
        let current = store.view?.station?.band
        let rows = bandRows(store.view, metaBands: store.meta?.bands,
                            requested: commander.requestedBand(current: current))
        let on = autoOperateGate(store, live, keyStored: commander.keyStored) == nil
        AutoCard(title: "Band") {
            GeometryReader { g in
                let h = rows.isEmpty ? 0 : min(g.size.height / CGFloat(rows.count), 44 * Theme.k)
                VStack(spacing: 0) {
                    ForEach(rows, id: \.band) { r in
                        Group {
                            if on && r.inTable && r.state != .current {
                                Button {
                                    commander.send(.band, .string(r.band))
                                } label: {
                                    BandRowView(row: r)
                                }
                                .buttonStyle(BandButtonStyle())
                            } else {
                                BandRowView(row: r)
                            }
                        }
                        .padding(.vertical, 1.5 * Theme.k)
                        .frame(height: h)
                    }
                }
            }
            .padding(3 * Theme.k)
        }
    }
}

/// A band row as a button: the row look, with a clear focus ring for the TV.
struct BandButtonStyle: ButtonStyle {
    func makeBody(configuration: Configuration) -> some View {
        BandButtonBody(configuration: configuration)
    }

    private struct BandButtonBody: View {
        let configuration: Configuration
        @Environment(\.isFocused) private var focused

        var body: some View {
            configuration.label
                .overlay(Rectangle().strokeBorder(Theme.txt, lineWidth: focused ? 2 * Theme.k : 0))
                .scaleEffect(focused ? 1.04 : configuration.isPressed ? 0.97 : 1)
                .animation(.easeOut(duration: 0.12), value: focused)
        }
    }
}

struct BandRowView: View {
    let row: BandRow

    var body: some View {
        let (border, width, label, valueColor, fill): (Color, CGFloat, Color, Color, Color) = switch row.state {
        case .current: (Theme.accent, 1.4 * Theme.k, Theme.accent, Theme.txt, Theme.accentDim)
        case .pending: (Theme.amber, 1.4 * Theme.k, Theme.amber, Theme.txt, .clear)
        // A better band keeps the normal line width: the green line and value
        // are enough, the row must not stand out as the current band does.
        case .better: (Theme.green, 1, Theme.txt, Theme.green, .clear)
        case .empty, .off: (Theme.cardLine, 1, Theme.txtFaint, Theme.txtFaint, .clear)
        case .normal: (Theme.cardLineHi, 1, Theme.txt, Theme.txt, .clear)
        }
        HStack(spacing: 6 * Theme.k) {
            Rectangle()
                .fill(row.inTable ? Theme.bandColor(row.band) : blend(Theme.bandColor(row.band), 0.3))
                .frame(width: 4 * Theme.k)
            Text(verbatim: row.label).font(Theme.mono(13, .bold)).foregroundStyle(label)
            Spacer(minLength: 0)
            if row.inTable {
                // The value in extra light, and under it the beam sector of
                // the needed stations of the band ("WSW").
                VStack(alignment: .trailing, spacing: 0) {
                    if let v = row.value {
                        Text(verbatim: String(v)).font(Theme.mono(10, .extraLight)).foregroundStyle(valueColor)
                    } else {
                        Text(verbatim: "–").font(Theme.mono(10, .extraLight)).foregroundStyle(Theme.txtFaint)
                    }
                    if let beam = row.beam {
                        Text(verbatim: beam).font(Theme.mono(8)).foregroundStyle(Theme.txtMute)
                    }
                }
            }
        }
        .padding(.trailing, 6 * Theme.k)
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .background(fill, ignoresSafeAreaEdges: [])
        .overlay(Rectangle().strokeBorder(border, lineWidth: width))
        .lineLimit(1)
        .minimumScaleFactor(0.6)
    }
}
