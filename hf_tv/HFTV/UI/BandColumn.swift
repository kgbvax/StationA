// The band column of the 75AUTO page (`band_selector.dart`). It only shows:
// the current band, a band change in progress, a better band (more than
// 10 % more points), and the fixed HF bands outside the band table.
import SwiftUI

struct BandColumn: View {
    let store: AutoOpStore

    var body: some View {
        let rows = bandRows(store.view, metaBands: store.meta?.bands)
        AutoCard(title: "Band") {
            GeometryReader { g in
                let h = rows.isEmpty ? 0 : min(g.size.height / CGFloat(rows.count), 44 * Theme.k)
                VStack(spacing: 0) {
                    ForEach(rows, id: \.band) { r in
                        BandRowView(row: r).padding(.vertical, 1.5 * Theme.k).frame(height: h)
                    }
                }
            }
            .padding(3 * Theme.k)
        }
    }
}

struct BandRowView: View {
    let row: BandRow

    var body: some View {
        let (border, width, label, valueColor, fill): (Color, CGFloat, Color, Color, Color) = switch row.state {
        case .current: (Theme.accent, 1.4 * Theme.k, Theme.accent, Theme.txt, Theme.accentDim)
        case .pending: (Theme.amber, 1.4 * Theme.k, Theme.amber, Theme.txt, .clear)
        case .better: (Theme.green, 1.4 * Theme.k, Theme.txt, Theme.green, .clear)
        case .off: (Theme.cardLine, 1, Theme.txtFaint, Theme.txtFaint, .clear)
        case .normal: (Theme.cardLineHi, 1, Theme.txt, Theme.txt, .clear)
        }
        HStack(spacing: 6 * Theme.k) {
            Rectangle()
                .fill(row.inTable ? Theme.bandColor(row.band) : blend(Theme.bandColor(row.band), 0.3))
                .frame(width: 4 * Theme.k)
            Text(verbatim: row.label).font(Theme.mono(13, .bold)).foregroundStyle(label)
            Spacer(minLength: 0)
            if row.inTable {
                if let v = row.value {
                    Text(verbatim: String(v)).font(Theme.mono(12, .semibold)).foregroundStyle(valueColor)
                } else {
                    Text(verbatim: "–").font(Theme.mono(12, .semibold)).foregroundStyle(Theme.txtFaint)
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
