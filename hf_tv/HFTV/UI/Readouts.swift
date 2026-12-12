// The readouts of the 75AUTO page (`auto_readouts.dart`): the readout box
// of band and mode and of the dial, above the band column and the band
// activity, the RATE box with the rate graph beside them, and the transmit
// box with the slot bar in the status strip.
import SwiftUI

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

/// The BUSY box: the occupied share of the passband and the occupancy at the
/// Tx offset, in the periods of the next reply (`_BusyReadout`).
struct BusyBox: View {
    let station: AutoOpStation?

    var body: some View {
        let t = busyText(station)
        VStack(alignment: .leading, spacing: 0) {
            Text(verbatim: "BUSY").font(Theme.display(11)).foregroundStyle(Theme.txtMute)
            HStack(alignment: .firstTextBaseline, spacing: 8 * Theme.k) {
                Text(verbatim: t.value).font(Theme.mono(23, .semibold)).foregroundStyle(Theme.txt)
                Text(verbatim: t.sub).font(Theme.mono(11)).foregroundStyle(t.warn ? Theme.amber : Theme.txtMute)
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
            // One line, as tall as the pills of the status strip.
            HStack(alignment: .firstTextBaseline, spacing: 10 * Theme.k) {
                Text(verbatim: text).font(Theme.mono(16, .bold)).foregroundStyle(color)
                if store.view?.stopUnconfirmed == true {
                    Text(verbatim: "WSJT-X STILL SENDING").font(Theme.mono(11, .bold)).foregroundStyle(Theme.red)
                }
            }
            .lineLimit(1)
            // Only as wide as its text, so the slot bar fills the rest.
            .fixedSize()
            SlotBar(fraction: slotFraction, color: !live.live ? Theme.txtFaint : (tx == true ? Theme.red : Theme.accent))
        }
        .padding(.horizontal, 10 * Theme.k)
        .frame(maxWidth: .infinity, minHeight: 0, maxHeight: .infinity, alignment: .leading)
        .background(RoundedRectangle(cornerRadius: 4 * Theme.k).fill(Theme.pane))
        .overlay(RoundedRectangle(cornerRadius: 4 * Theme.k)
            .strokeBorder(onAir ? Theme.red : Theme.cardLine, lineWidth: onAir ? 1.4 * Theme.k : 1))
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

/// The RATE box (`_RateReadout`, `_RatePainter`): logged QSOs per hour on
/// the current band, as a moving average over the last 30 minutes, and a
/// graph of the rate over the last 60 minutes. The points and the QSO ticks
/// are in the color of their band, so a band change shows as a change of
/// color.
struct RateBox: View {
    let store: AutoOpStore

    var body: some View {
        let history = store.rate
        let now = history.nowMs
        let value = now.flatMap { history.rateAt($0) }
        let points = now.map { history.points($0) } ?? []
        let qsos = now.map { history.qsos(graphAt: $0) } ?? []
        let (text, sub) = rateText(value)
        let color = value.map { Theme.bandColor($0.band) } ?? Theme.txtMute
        HStack(alignment: .top, spacing: 10 * Theme.k) {
            VStack(alignment: .leading, spacing: 0) {
                Text(verbatim: "RATE").font(Theme.display(11)).foregroundStyle(Theme.txtMute)
                HStack(alignment: .firstTextBaseline, spacing: 6 * Theme.k) {
                    Text(verbatim: text).font(Theme.mono(23, .semibold))
                        .foregroundStyle(value?.rate == nil ? Theme.txtMute : color)
                    Text(verbatim: sub).font(Theme.mono(11)).foregroundStyle(Theme.txtMute)
                }
                .lineLimit(1)
                .minimumScaleFactor(0.5)
            }
            .fixedSize(horizontal: true, vertical: false)
            RateGraph(points: points, qsos: qsos, nowMs: now ?? 0)
                .padding(.top, 3 * Theme.k)
                .frame(maxWidth: .infinity, maxHeight: .infinity)
        }
        .padding(EdgeInsets(top: 3 * Theme.k, leading: 10 * Theme.k, bottom: 4 * Theme.k, trailing: 10 * Theme.k))
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .leading)
        .background(Theme.card, ignoresSafeAreaEdges: [])
        .overlay(Rectangle().strokeBorder(Theme.cardLine, lineWidth: 1))
    }
}

struct RateGraph: View {
    let points: [AutoRatePoint]
    let qsos: [AutoRateQso]
    let nowMs: Int

    var body: some View {
        Canvas { ctx, size in
            guard size.width > 0, size.height > 0 else { return }
            let k = Theme.k
            let tick = 4 * k
            let plotH = size.height - tick - 2 * k
            let span = Double(autoRateSpanMs)
            let start = nowMs - autoRateSpanMs
            func x(_ t: Int) -> CGFloat { CGFloat(Double(t - start) / span) * size.width }
            let top = rateScaleTop(points)
            func y(_ r: Double) -> CGFloat { plotH - CGFloat(min(max(r / top, 0), 1)) * plotH }

            // The base line and the scale.
            var base = Path()
            base.move(to: CGPoint(x: 0, y: plotH))
            base.addLine(to: CGPoint(x: size.width, y: plotH))
            ctx.stroke(base, with: .color(Theme.cardLine), lineWidth: 1)
            ctx.draw(Text(verbatim: "\(Int(top.rounded()))").font(Theme.mono(9)).foregroundStyle(Theme.txtFaint),
                     at: CGPoint(x: 0, y: -2 * k), anchor: .topLeading)

            // The rate: a line from point to point, in the band color of the
            // later point. A gap in the history leaves a gap in the line.
            for (i, p) in points.enumerated() {
                let c = Theme.bandColor(p.band)
                let pt = CGPoint(x: x(p.timeMs), y: y(p.rate))
                if i > 0, p.timeMs - points[i - 1].timeMs <= 60_000 {
                    let q = points[i - 1]
                    var line = Path()
                    line.move(to: CGPoint(x: x(q.timeMs), y: y(q.rate)))
                    line.addLine(to: pt)
                    ctx.stroke(line, with: .color(c), style: StrokeStyle(lineWidth: 1.6 * k, lineCap: .round))
                }
                let r = (i == points.count - 1 ? 2.4 : 1.2) * k
                ctx.fill(Path(ellipseIn: CGRect(x: pt.x - r, y: pt.y - r, width: 2 * r, height: 2 * r)), with: .color(c))
            }

            // One tick under the base line for each logged QSO.
            for q in qsos {
                var mark = Path()
                let qx = x(q.timeMs)
                mark.move(to: CGPoint(x: qx, y: plotH + 2 * k))
                mark.addLine(to: CGPoint(x: qx, y: plotH + 2 * k + tick))
                ctx.stroke(mark, with: .color(Theme.bandColor(q.band)), lineWidth: 1.4 * k)
            }
        }
    }
}
