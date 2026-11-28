// The DX card of the 75AUTO page (`dx_card.dart`, `next_action_card.dart`),
// display only: the call, entity, QSO stage chips, the callbook picture, name
// and distance, else the next action. A latched stop and a pending
// proposal show at the bottom, without Approve and Reject.
import SwiftUI

struct DxCard: View {
    let store: AutoOpStore
    let live: AutoLive

    var body: some View {
        let view = store.view
        let st = view?.station
        let dx = st?.dxCall
        let hasDx = !(dx ?? "").isEmpty
        let latched = view?.latched == true
        AutoCard(title: dxTitle(st)) {
            if let p = view?.pending, !latched {
                let (t, tone) = confirmCountdown(p, live)
                Text(verbatim: t).font(Theme.mono(11, .bold)).foregroundStyle(Theme.color(tone)).lineLimit(1)
            }
        } content: {
            VStack(alignment: .leading, spacing: 4 * Theme.k) {
                callLine(dx)
                if hasDx, let e = st?.dxEntity, !e.isEmpty {
                    Text(verbatim: e).font(Theme.body(14, .semibold)).foregroundStyle(Theme.txtMute).lineLimit(1)
                }
                StageChips(stage: st?.qsoStage, from: st?.qsoStageFrom, call: dx, live: live.live)
                if let choice = st?.targetChoice, !choice.isEmpty, hasDx {
                    Text(verbatim: choice == "follow" ? "● FOLLOW" : choice.uppercased())
                        .font(Theme.display(12, .semibold))
                        .foregroundStyle(blend(Theme.accent, 0.8))
                }
                if hasDx {
                    DxPicture(url: st?.dxImage)
                    if let n = st?.dxName, !n.isEmpty {
                        Text(verbatim: n).font(Theme.body(14, .semibold)).foregroundStyle(Theme.txt).lineLimit(1)
                    }
                    if let km = st?.dxKm, km > 0 {
                        Text(verbatim: "\(km)km").font(Theme.mono(13, .semibold)).foregroundStyle(Theme.txtMute)
                    }
                } else if !latched && view?.pending == nil {
                    doing(nextActionText(view), lines: 4)
                }
                // The spacer gives way first, so the picture gets the free height.
                Spacer(minLength: 0).layoutPriority(-1)
                if latched {
                    bottom(rule: blend(Theme.red, 0.6)) {
                        Text(verbatim: "LATCHED · resume at the station")
                            .font(Theme.display(15, .bold)).foregroundStyle(Theme.red)
                        if let r = view?.stopReason, !r.isEmpty {
                            Text(verbatim: r).font(Theme.body(11)).foregroundStyle(Theme.txtMute).lineLimit(2)
                        }
                    }
                } else if view?.pending != nil {
                    bottom(rule: Theme.cardLine) { doing(nextActionText(view), lines: 2) }
                }
            }
            .padding(8 * Theme.k)
        }
    }

    @ViewBuilder
    private func callLine(_ dx: String?) -> some View {
        switch dx {
        case nil: Text(verbatim: "?").font(Theme.mono(26, .bold)).foregroundStyle(Theme.txtMute)
        case ""?: Text(verbatim: "no DX").font(Theme.mono(26, .bold)).foregroundStyle(Theme.txtFaint)
        case let c?: Text(verbatim: c).font(Theme.mono(26, .bold)).foregroundStyle(Theme.accent).lineLimit(1)
        }
    }

    @ViewBuilder
    private func doing(_ t: NextActionText, lines: Int) -> some View {
        VStack(alignment: .leading, spacing: 2 * Theme.k) {
            Text(verbatim: t.what).font(Theme.display(17, .bold)).foregroundStyle(Theme.color(t.tone)).lineLimit(2)
            if !t.why.isEmpty {
                Text(verbatim: t.why).font(Theme.body(11)).foregroundStyle(Theme.txtMute).lineLimit(lines)
            }
        }
    }

    private func bottom<C: View>(rule: Color, @ViewBuilder _ content: () -> C) -> some View {
        VStack(alignment: .leading, spacing: 3 * Theme.k) {
            Rectangle().fill(rule).frame(height: 1)
            content()
        }
    }
}

/// The QSO stage chips, by position (`stageChips`). The current chip
/// carries the sender arrow. Every chip keeps room for the arrow, so the
/// row keeps its width when the stage or the sender changes.
struct StageChips: View {
    let stage: String?
    let from: String?
    let call: String?
    let live: Bool

    var body: some View {
        HStack(spacing: 3 * Theme.k) {
            ForEach(stageChips(stage: stage, from: from, call: call), id: \.name) { chip in
                let (fill, border, text): (Color, Color, Color) = switch chip.state {
                case .current: (Theme.accent, Theme.accent, Theme.activeButtonText)
                case .done: (.clear, Theme.green, Theme.green)
                case .dark: (.clear, Theme.cardLineHi, Theme.txtFaint)
                case .next: (.clear, Theme.accent, Theme.accent)
                }
                HStack(spacing: 1 * Theme.k) {
                    Text(verbatim: chip.arrow ?? "→").opacity(chip.arrow == nil ? 0 : 1)
                    Text(verbatim: chip.name)
                }
                .lineLimit(1)
                .fixedSize()
                .font(Theme.mono(10, .semibold))
                .foregroundStyle(text)
                .padding(.horizontal, 3 * Theme.k)
                .padding(.vertical, 1 * Theme.k)
                .background(RoundedRectangle(cornerRadius: 3 * Theme.k).fill(fill))
                .overlay(RoundedRectangle(cornerRadius: 3 * Theme.k)
                    .strokeBorder(border, lineWidth: chip.state == .next ? 2 * Theme.k : 1))
            }
        }
        .opacity(live ? 1 : 0.45)
    }
}

/// The callbook picture, http or https only. Empty while it loads or fails.
struct DxPicture: View {
    let url: String?

    var body: some View {
        if let s = url, let u = URL(string: s), u.scheme == "https" || u.scheme == "http" {
            GeometryReader { g in
                AsyncImage(url: u) { phase in
                    if let img = phase.image {
                        img.resizable().scaledToFill()
                            .frame(width: g.size.width, height: g.size.height, alignment: .top)
                            .clipped()
                    } else {
                        Color.clear
                    }
                }
            }
            // The card width, at most 0.75 × the width high (dx_card.dart).
            .aspectRatio(4 / 3, contentMode: .fit)
            .frame(maxWidth: .infinity, minHeight: 32 * Theme.k, alignment: .top)
        }
    }
}
