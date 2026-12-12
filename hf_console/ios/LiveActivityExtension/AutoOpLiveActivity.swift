// The 75AUTO card on the lock screen and in the Dynamic Island. It shows data
// only. A tap opens hf_console on the 75AUTO page (autoOpCardURL).
//
// Labels follow the 75AUTO page of hf_console (lib/ui/auto/auto_readouts.dart),
// colors the dark scheme of lib/ui/theme.dart.

import ActivityKit
import SwiftUI
import WidgetKit

struct AutoOpLiveActivity: Widget {
  var body: some WidgetConfiguration {
    ActivityConfiguration(for: AutoOpAttributes.self) { context in
      LockScreenCard(card: CardModel(context.state, stale: context.isStale))
        .activityBackgroundTint(Palette.page)
        .activitySystemActionForegroundColor(Palette.txt)
        .widgetURL(autoOpCardURL)
    } dynamicIsland: { context in
      let card = CardModel(context.state, stale: context.isStale)
      return DynamicIsland {
        DynamicIslandExpandedRegion(.leading) {
          Badge(card: card)
        }
        DynamicIslandExpandedRegion(.trailing) {
          Text(card.bandAndMode)
            .font(.caption.monospaced())
            .foregroundStyle(Palette.txtMute)
        }
        DynamicIslandExpandedRegion(.center) {
          DxLine(card: card)
        }
        DynamicIslandExpandedRegion(.bottom) {
          VStack(alignment: .leading, spacing: 2) {
            Readouts(card: card)
            if let notice = card.notice {
              NoticeLine(notice: notice)
            }
          }
        }
      } compactLeading: {
        Text(card.shortBadge)
          .font(.caption2.weight(.bold).monospaced())
          .foregroundStyle(card.badgeColor)
      } compactTrailing: {
        if !card.dxCall.isEmpty {
          Text(card.dxCall)
            .font(.caption2.monospaced())
            .foregroundStyle(Palette.txt)
        } else if let end = card.presenceEnd {
          Countdown(end: end)
            .font(.caption2.monospaced())
            .frame(maxWidth: 44)
        }
      } minimal: {
        Circle()
          .fill(card.badgeColor)
          .frame(width: 10, height: 10)
      }
      .widgetURL(autoOpCardURL)
    }
  }
}

// MARK: - Model

/// The texts and colors of one content state.
struct CardModel {
  enum Notice {
    case ended
    case offline(since: Date?)
    case stale(updated: Date?)
    case stopped(reason: String)
    case pending(call: String)
  }

  let state: String
  let mode: String
  let band: String
  let dxCall: String
  let stage: String
  let busyPct: Int
  let presenceEnd: Date?
  let offline: Bool
  let notice: Notice?

  init(_ s: AutoOpAttributes.ContentState, stale: Bool) {
    state = s.state
    mode = s.mode
    band = s.band
    dxCall = s.dxCall
    stage = s.stage
    busyPct = s.busyPct
    presenceEnd = s.presenceEndDate
    offline = s.offlineSince > 0
    // One notice line, the most important first.
    if s.state == "ended" {
      notice = .ended
    } else if s.offlineSince > 0 {
      notice = .offline(since: s.offlineSinceDate)
    } else if stale {
      notice = .stale(updated: s.updatedDate)
    } else if s.state == "stopped" {
      notice = .stopped(reason: s.stopReason)
    } else if !s.pendingCall.isEmpty {
      notice = .pending(call: s.pendingCall)
    } else {
      notice = nil
    }
  }

  var badge: String {
    if offline { return "OFFLINE" }
    return state.isEmpty ? "?" : state.uppercased()
  }

  var shortBadge: String {
    if offline { return "OFF" }
    switch state {
    case "running": return "RUN"
    case "connecting": return "CON"
    case "stopped": return "STOP"
    case "ended": return "END"
    default: return "?"
    }
  }

  var badgeColor: Color {
    if offline { return Palette.red }
    switch state {
    case "running": return Palette.green
    case "connecting": return Palette.accent
    case "stopped": return Palette.red
    default: return Palette.txtMute
    }
  }

  var bandAndMode: String {
    "\(orUnknown(band)) · \(orUnknown(mode).uppercased())"
  }

  var busyText: String {
    busyPct < 0 ? "?" : "\(busyPct)%"
  }
}

private func orUnknown(_ s: String) -> String {
  s.isEmpty ? "?" : s
}

// MARK: - Views

private enum Palette {
  static let page = Color(red: 0x0A / 255, green: 0x0C / 255, blue: 0x10 / 255)
  static let txt = Color(red: 0xDE / 255, green: 0xE3 / 255, blue: 0xEC / 255)
  static let txtMute = Color(red: 0x8C / 255, green: 0x97 / 255, blue: 0xAB / 255)
  static let accent = Color(red: 0x5F / 255, green: 0xB2 / 255, blue: 0xC9 / 255)
  static let green = Color(red: 0x5C / 255, green: 0xCB / 255, blue: 0x8A / 255)
  static let amber = Color(red: 0xD7 / 255, green: 0xB0 / 255, blue: 0x4A / 255)
  static let red = Color(red: 0xD9 / 255, green: 0x68 / 255, blue: 0x5C / 255)
}

private struct LockScreenCard: View {
  let card: CardModel

  var body: some View {
    VStack(alignment: .leading, spacing: 6) {
      HStack {
        Text("75AUTO")
          .font(.caption.weight(.semibold))
          .foregroundStyle(Palette.txtMute)
        Badge(card: card)
        Spacer()
        Text(card.bandAndMode)
          .font(.caption.monospaced())
          .foregroundStyle(Palette.txtMute)
      }
      DxLine(card: card)
      Readouts(card: card)
      if let notice = card.notice {
        NoticeLine(notice: notice)
      }
    }
    .padding(14)
  }
}

private struct Badge: View {
  let card: CardModel

  var body: some View {
    Text(card.badge)
      .font(.caption.weight(.bold))
      .foregroundStyle(card.badgeColor)
  }
}

private struct DxLine: View {
  let card: CardModel

  var body: some View {
    HStack(alignment: .firstTextBaseline, spacing: 8) {
      if card.dxCall.isEmpty {
        Text("No QSO")
          .font(.title3)
          .foregroundStyle(Palette.txtMute)
      } else {
        Text(card.dxCall)
          .font(.title2.weight(.semibold).monospaced())
          .foregroundStyle(Palette.txt)
        Text(orUnknown(card.stage))
          .font(.callout.monospaced())
          .foregroundStyle(Palette.accent)
      }
    }
    .lineLimit(1)
  }
}

private struct Readouts: View {
  let card: CardModel

  var body: some View {
    HStack(spacing: 16) {
      HStack(spacing: 4) {
        Text("BUSY").foregroundStyle(Palette.txtMute)
        Text(card.busyText).foregroundStyle(Palette.txt)
      }
      if let end = card.presenceEnd {
        HStack(spacing: 4) {
          Text("PRESENCE").foregroundStyle(Palette.txtMute)
          Countdown(end: end).foregroundStyle(Palette.txt)
        }
      }
    }
    .font(.caption.monospaced())
  }
}

/// Counts down on the phone between pushes (R2), so it needs no pushes.
private struct Countdown: View {
  let end: Date

  var body: some View {
    let now = Date()
    if end > now {
      Text(timerInterval: now...end, countsDown: true)
    } else {
      Text("0:00")
    }
  }
}

private struct NoticeLine: View {
  let notice: CardModel.Notice

  var body: some View {
    Group {
      switch notice {
      case .ended:
        Text("Session ended").foregroundStyle(Palette.txtMute)
      case .offline(let since):
        if let since {
          Text("OFFLINE since \(since, style: .time)").foregroundStyle(Palette.red)
        } else {
          Text("OFFLINE").foregroundStyle(Palette.red)
        }
      case .stale(let updated):
        if let updated {
          Text("Data from \(updated, style: .time) can be old").foregroundStyle(Palette.amber)
        } else {
          Text("Data can be old").foregroundStyle(Palette.amber)
        }
      case .stopped(let reason):
        Text(reason.isEmpty ? "STOPPED" : "STOPPED: \(reason)").foregroundStyle(Palette.red)
      case .pending(let call):
        Text("Approve or reject \(call)").foregroundStyle(Palette.amber)
      }
    }
    .font(.caption)
    .lineLimit(2)
  }
}

// MARK: - Previews

private let previewNow = Int64(Date().timeIntervalSince1970)

#Preview("Running with DX", as: .content, using: AutoOpAttributes(station: "bwpc")) {
  AutoOpLiveActivity()
} contentStates: {
  AutoOpAttributes.ContentState(
    state: "running", mode: "auto", band: "20m", dxCall: "VK2ABC", stage: "RPT",
    busyPct: 42, presenceEnd: previewNow + 1500, updated: previewNow)
}

#Preview("Waiting proposal", as: .content, using: AutoOpAttributes(station: "bwpc")) {
  AutoOpLiveActivity()
} contentStates: {
  AutoOpAttributes.ContentState(
    state: "running", mode: "confirm", band: "17m", busyPct: 18,
    presenceEnd: previewNow + 600, pendingCall: "JA1XYZ", updated: previewNow)
}

#Preview("Stopped", as: .content, using: AutoOpAttributes(station: "bwpc")) {
  AutoOpLiveActivity()
} contentStates: {
  AutoOpAttributes.ContentState(
    state: "stopped", mode: "auto", band: "20m", busyPct: 55,
    stopReason: "presence time over", updated: previewNow)
}

#Preview("Offline", as: .content, using: AutoOpAttributes(station: "bwpc")) {
  AutoOpLiveActivity()
} contentStates: {
  AutoOpAttributes.ContentState(
    state: "running", mode: "auto", band: "20m", dxCall: "VK2ABC", stage: "RR73",
    busyPct: -1, offlineSince: previewNow - 120, updated: previewNow)
}

#Preview("Ended", as: .content, using: AutoOpAttributes(station: "bwpc")) {
  AutoOpLiveActivity()
} contentStates: {
  AutoOpAttributes.ContentState(state: "ended", mode: "auto", band: "20m", updated: previewNow)
}

#Preview("Missing fields", as: .content, using: AutoOpAttributes(station: "bwpc")) {
  AutoOpLiveActivity()
} contentStates: {
  AutoOpAttributes.ContentState(state: "")
}
