// Band activity (`decode_list.dart`) and the RX frequency list
// (`rx_list.dart`) of the 75AUTO page. Decode text is plain text.
import SwiftUI

struct DecodeRow: View {
    let decode: AutoOpDecode
    let style: DecodeStyle

    var body: some View {
        HStack(spacing: 0) {
            Text(verbatim: snrText(decode.snr))
                .font(Theme.mono(11)).foregroundStyle(Theme.txtFaint)
                .frame(width: 28 * Theme.k, alignment: .leading)
            Text(verbatim: decode.df.map(String.init) ?? "")
                .font(Theme.mono(11)).foregroundStyle(Theme.txtMute)
                .frame(width: 38 * Theme.k, alignment: .trailing)
            Spacer().frame(width: 8 * Theme.k)
            Text(verbatim: decode.text ?? "")
                .font(Theme.mono(13, style.bold ? .semibold : .regular))
                .foregroundStyle(Theme.color(style.tone))
                .lineLimit(1)
                .truncationMode(.tail)
            Spacer(minLength: 4 * Theme.k)
            ForEach(Array(style.tags.enumerated()), id: \.offset) { _, t in
                Tag(text: t.0, color: Theme.color(t.1)).padding(.leading, 3 * Theme.k)
            }
        }
        .padding(.horizontal, 6 * Theme.k)
        .frame(height: 24 * Theme.k)
        .background(fill, ignoresSafeAreaEdges: [])
        .overlay(alignment: .bottom) { Rectangle().fill(Theme.cardLine).frame(height: 1) }
    }

    private var fill: Color {
        switch style.fill {
        case .none: .clear
        case .target: Theme.accentDim
        case .toMe: blend(Theme.red, 0.12)
        }
    }
}

struct TxRow: View {
    let line: AutoOpTxLine

    var body: some View {
        HStack(spacing: 0) {
            Text(verbatim: "TX").frame(width: 28 * Theme.k, alignment: .leading)
            Text(verbatim: line.df.map(String.init) ?? "").frame(width: 38 * Theme.k, alignment: .trailing)
            Spacer().frame(width: 8 * Theme.k)
            Text(verbatim: line.text ?? "").lineLimit(1)
            Spacer(minLength: 0)
        }
        .font(Theme.mono(13))
        .foregroundStyle(Theme.orange)
        .padding(.horizontal, 6 * Theme.k)
        .frame(height: 24 * Theme.k)
        .overlay(alignment: .bottom) { Rectangle().fill(Theme.cardLine).frame(height: 1) }
    }
}

struct BandActivity: View {
    let store: AutoOpStore

    var body: some View {
        let groups = decodeGroups(store.view)
        let dx = store.view?.station?.dxCall
        AutoCard(title: "Band activity") {
            if groups.isEmpty {
                EmptyLine(text: store.view == nil ? "no data" : "no decodes")
            } else {
                // Clipped at the bottom: the newest period is at the top.
                VStack(spacing: 0) {
                    ForEach(Array(groups.enumerated()), id: \.offset) { _, g in
                        HStack {
                            Text(verbatim: g.header)
                                .font(Theme.mono(10)).tracking(0.08 * 11 * Theme.k)
                                .foregroundStyle(Theme.txtFaint)
                            Spacer()
                        }
                        .padding(.horizontal, 6 * Theme.k)
                        .frame(height: 16 * Theme.k)
                        .background(Theme.pane, ignoresSafeAreaEdges: [])
                        ForEach(Array(g.decodes.enumerated()), id: \.offset) { _, d in
                            DecodeRow(decode: d, style: decodeStyle(d, dxCall: dx, old: g.old))
                        }
                    }
                    Spacer(minLength: 0)
                }
                // A busy band has more rows than fit. Without the limit the
                // list grows and pushes the rest of the page off the screen.
                .frame(minHeight: 0, maxHeight: .infinity, alignment: .top)
                .clipped()
            }
        }
    }
}

struct RxList: View {
    let store: AutoOpStore

    var body: some View {
        let rows = rxRows(store.view)
        let rx = store.view?.station?.rxDf.map(String.init) ?? "?"
        let dx = store.view?.station?.dxCall
        AutoCard(title: "RX frequency · \(rx) Hz ±\(rxWindowHz)") {
            if rows.isEmpty {
                EmptyLine(text: store.view == nil ? "no data" : "nothing near \(rx) Hz")
            } else {
                // The newest line stays at the bottom. Older lines go off the top.
                VStack(spacing: 0) {
                    Spacer(minLength: 0)
                    ForEach(Array(rows.enumerated()), id: \.offset) { _, r in
                        switch r {
                        case .tx(let t): TxRow(line: t)
                        case .decode(let d): DecodeRow(decode: d, style: decodeStyle(d, dxCall: dx, old: false, toMeTagOnly: true))
                        }
                    }
                }
                .frame(minHeight: 0, maxHeight: .infinity, alignment: .bottom)
                .clipped()
            }
        }
    }
}
