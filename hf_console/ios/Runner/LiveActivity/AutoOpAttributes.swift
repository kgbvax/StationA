// The Live Activity type of the 75AUTO card. Both the Runner target and the
// LiveActivityExtension target compile this file.
//
// The relay autopush on scmino starts and updates the card by push. Its JSON
// keys are the contract: autopush/internal/summary (Content) and the
// attributes {"station": ...}. The type name must stay "AutoOpAttributes",
// because the start push names it in "attributes-type".
//
// Times are Unix seconds as plain numbers. A Swift Date in the content state
// would decode from seconds since 2001, so the views convert them.

import ActivityKit
import Foundation

@available(iOS 16.1, *)
struct AutoOpAttributes: ActivityAttributes {
  struct ContentState: Codable, Hashable {
    /// connecting, running, stopped, or ended.
    var state: String
    /// observe, confirm, or auto.
    var mode: String
    var band: String
    /// The call of the station that 75auto works now, or empty.
    var dxCall: String
    /// The QSO stage, for example RPT or RR73, or empty.
    var stage: String
    /// The occupancy of the next periods in percent, or -1 when unknown.
    var busyPct: Int
    /// The end of the presence time in Unix seconds, or 0.
    var presenceEnd: Int64
    /// The call of the proposal that waits for Approve or Reject, or empty.
    var pendingCall: String
    /// The reason of a latched stop, or empty.
    var stopReason: String
    /// The time 75auto went dark in Unix seconds, or 0 while it is online.
    var offlineSince: Int64
    /// The time of the push in Unix seconds.
    var updated: Int64

    enum CodingKeys: String, CodingKey {
      case state, mode, band, stage, updated
      case dxCall = "dx_call"
      case busyPct = "busy_pct"
      case presenceEnd = "presence_end"
      case pendingCall = "pending_call"
      case stopReason = "stop_reason"
      case offlineSince = "offline_since"
    }

    init(
      state: String, mode: String = "", band: String = "", dxCall: String = "",
      stage: String = "", busyPct: Int = -1, presenceEnd: Int64 = 0,
      pendingCall: String = "", stopReason: String = "", offlineSince: Int64 = 0,
      updated: Int64 = 0
    ) {
      self.state = state
      self.mode = mode
      self.band = band
      self.dxCall = dxCall
      self.stage = stage
      self.busyPct = busyPct
      self.presenceEnd = presenceEnd
      self.pendingCall = pendingCall
      self.stopReason = stopReason
      self.offlineSince = offlineSince
      self.updated = updated
    }

    // A missing key decodes to its empty value, so an older or newer relay
    // never makes the card fail to decode.
    init(from decoder: Decoder) throws {
      let c = try decoder.container(keyedBy: CodingKeys.self)
      state = try c.decodeIfPresent(String.self, forKey: .state) ?? ""
      mode = try c.decodeIfPresent(String.self, forKey: .mode) ?? ""
      band = try c.decodeIfPresent(String.self, forKey: .band) ?? ""
      dxCall = try c.decodeIfPresent(String.self, forKey: .dxCall) ?? ""
      stage = try c.decodeIfPresent(String.self, forKey: .stage) ?? ""
      busyPct = try c.decodeIfPresent(Int.self, forKey: .busyPct) ?? -1
      presenceEnd = try c.decodeIfPresent(Int64.self, forKey: .presenceEnd) ?? 0
      pendingCall = try c.decodeIfPresent(String.self, forKey: .pendingCall) ?? ""
      stopReason = try c.decodeIfPresent(String.self, forKey: .stopReason) ?? ""
      offlineSince = try c.decodeIfPresent(Int64.self, forKey: .offlineSince) ?? 0
      updated = try c.decodeIfPresent(Int64.self, forKey: .updated) ?? 0
    }

    var presenceEndDate: Date? {
      presenceEnd > 0 ? Date(timeIntervalSince1970: TimeInterval(presenceEnd)) : nil
    }

    var offlineSinceDate: Date? {
      offlineSince > 0 ? Date(timeIntervalSince1970: TimeInterval(offlineSince)) : nil
    }

    var updatedDate: Date? {
      updated > 0 ? Date(timeIntervalSince1970: TimeInterval(updated)) : nil
    }
  }

  /// The station that runs 75auto, for example bwpc.
  var station: String
}

/// The URL that a tap on the card opens. SceneDelegate keeps it for Dart.
let autoOpCardURL = URL(string: "hfconsole://75auto")!
