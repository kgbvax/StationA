// The command path of hf_tv: it signs and sends the commands of the TV page
// (Stop TX, presence, Arm CQ, the mode, and the band request) to `muehle/hf/auto-op/cmd`, and follows
// each sent command until its result comes back in
// `/state.remote.last_cmd`. Port of `hf_console/lib/ui/auto/auto_commands.dart`
// and the /cmd part of `hf_console/lib/store/auto_op.dart`.
//
// Rules (contract `auto-op-mqtt-api.md` §7):
// - Each press reads the key once from the key store. The key is never
//   shown and never kept in this object.
// - Stop TX needs the link, `/status` online, a commands level other than
//   `none`, and a stored key. Stale data and a replay do not turn it off.
//   It never locks.
// - Every other command also needs fresh data, the commands level
//   `operate`, and a live session (no replay).
// - A command with a bad signature gives no result. The page then shows
//   NO ANSWER after 5 s.
// - The page never sends a command on its own. Only a press sends.
import CryptoKit
import Foundation
import Observation

// --- Signing ------------------------------------------------------------------------

/// The length of the command key in bytes.
let autoOpKeyBytes = 32

/// Parses the command key from its text form: exactly 64 hex digits, upper
/// or lower case, with spaces around it allowed. Nil for any other text.
func parseAutoOpKey(_ text: String) -> Data? {
    let t = Array(text.trimmingCharacters(in: .whitespacesAndNewlines).utf8)
    guard t.count == autoOpKeyBytes * 2 else { return nil }
    var out = Data(capacity: autoOpKeyBytes)
    var i = 0
    while i < t.count {
        guard let hi = hexValue(t[i]), let lo = hexValue(t[i + 1]) else { return nil }
        out.append(hi << 4 | lo)
        i += 2
    }
    return out
}

private func hexValue(_ c: UInt8) -> UInt8? {
    switch c {
    case 0x30...0x39: c - 0x30
    case 0x41...0x46: c - 0x41 + 10
    case 0x61...0x66: c - 0x61 + 10
    default: nil
    }
}

/// A JSON string as the contract writes it: only the quote, the backslash,
/// and control characters are escaped (as Dart `jsonEncode` does).
func jsonString(_ s: String) -> String {
    var out = "\""
    for u in s.unicodeScalars {
        switch u {
        case "\"": out += "\\\""
        case "\\": out += "\\\\"
        case "\u{08}": out += "\\b"
        case "\u{0C}": out += "\\f"
        case "\n": out += "\\n"
        case "\r": out += "\\r"
        case "\t": out += "\\t"
        default:
            if u.value < 0x20 {
                out += String(format: "\\u%04x", u.value)
            } else {
                out.unicodeScalars.append(u)
            }
        }
    }
    return out + "\""
}

/// The value of a command. The TV sends no value, or one string (the mode
/// or the band).
enum AutoCmdValue: Equatable {
    case none
    case string(String)

    var json: String {
        switch self {
        case .none: "null"
        case .string(let s): jsonString(s)
        }
    }

    /// The string of the value, or nil for no value.
    var text: String? {
        if case .string(let s) = self { return s }
        return nil
    }
}

/// The time of a command as `2026-11-26T14:32:41Z` (UTC, no fraction).
func autoOpTs(_ date: Date) -> String {
    let f = ISO8601DateFormatter()
    f.formatOptions = [.withInternetDateTime]
    f.timeZone = TimeZone(identifier: "UTC")
    return f.string(from: date)
}

/// The text that the signature covers (§7.2): keys in this order, no spaces.
func autoOpSignedText(action: String, valueJSON: String, ts: String, cmdId: String) -> String {
    "{\"action\":\(jsonString(action)),\"value\":\(valueJSON),\"ts\":\(jsonString(ts)),\"cmd_id\":\(jsonString(cmdId))}"
}

/// The lowercase hex of HMAC-SHA256 with [key] over the signed text.
func signAutoOpCmd(key: Data, action: String, valueJSON: String, ts: String, cmdId: String) -> String {
    let text = autoOpSignedText(action: action, valueJSON: valueJSON, ts: ts, cmdId: cmdId)
    let mac = HMAC<SHA256>.authenticationCode(for: Data(text.utf8), using: SymmetricKey(data: key))
    return mac.map { String(format: "%02x", $0) }.joined()
}

/// A random command id: 16 lowercase hex digits from the system random
/// source, which is cryptographically secure on Apple platforms.
func newAutoOpCmdId() -> String {
    var g = SystemRandomNumberGenerator()
    return (0..<8).map { _ in String(format: "%02x", UInt8.random(in: 0...255, using: &g)) }.joined()
}

/// One signed command for `/cmd` as JSON text: `{action, value, ts,
/// cmd_id, sig}`. The value text is the same bytes as in the signed text.
func autoOpCmd(action: String, value: AutoCmdValue, key: Data, now: Date, cmdId: String) -> String {
    let ts = autoOpTs(now)
    let sig = signAutoOpCmd(key: key, action: action, valueJSON: value.json, ts: ts, cmdId: cmdId)
    return "{\"action\":\(jsonString(action)),\"value\":\(value.json),\"ts\":\(jsonString(ts)),"
        + "\"cmd_id\":\(jsonString(cmdId)),\"sig\":\"\(sig)\"}"
}

// --- Controls and gate --------------------------------------------------------------

/// The controls of the TV page that send a command.
enum AutoControl: Equatable {
    case stop, observe, confirm, auto, presence, armCq, band

    /// The name of the control in the feedback line.
    var label: String {
        switch self {
        case .stop: "STOP"
        case .observe: "OBSERVE"
        case .confirm: "CONFIRM"
        case .auto: "AUTO"
        case .presence: "PRESENCE"
        case .armCq: "ARM CQ"
        case .band: "BAND"
        }
    }

    /// The action on the wire.
    var action: String {
        switch self {
        case .stop: "stop"
        case .observe, .confirm, .auto: "mode"
        case .presence: "touch"
        case .armCq: "arm_cq"
        case .band: "band"
        }
    }

    /// The mode control for a mode name.
    static func mode(_ m: String) -> AutoControl? {
        switch m {
        case "observe": .observe
        case "confirm": .confirm
        case "auto": .auto
        default: nil
        }
    }
}

/// Without a result in this time after a stop, the page shows STOP NOT CONFIRMED.
let autoStopConfirmTime: TimeInterval = 3
let autoAnswerTime: TimeInterval = 5
let autoAcceptedShowTime: TimeInterval = 10
let autoProblemShowTime: TimeInterval = 120

/// The commands level of 75auto: `/meta` first, else the copy in `/state`.
@MainActor
func autoCommandsLevel(_ store: AutoOpStore) -> String? {
    if let m = store.meta?.commands { return m }
    if let c = store.view?.remote?.commands, autoOpCommandLevels.contains(c) { return c }
    return nil
}

/// Why Stop TX is off now, or nil when it may go out (`autoGateOf`, the stop
/// reason of hf_console).
@MainActor
func autoStopGate(_ store: AutoOpStore, keyStored: Bool) -> String? {
    if !store.linkUp { return "LINK DOWN" }
    if store.status != "online" { return "75auto offline" }
    guard let level = autoCommandsLevel(store) else { return "commands ?" }
    if level == "none" { return "commands off at bwpc" }
    if !keyStored { return "no key" }
    return nil
}

/// Why the commands are off now, or nil when they may go out. The order is
/// the one of hf_console (`autoGateOf`, the operate reason).
@MainActor
func autoOperateGate(_ store: AutoOpStore, _ live: AutoLive, keyStored: Bool) -> String? {
    if !store.linkUp { return "LINK DOWN" }
    if store.status != "online" { return "75auto offline" }
    if !live.live { return "DATA STALE" }
    let level = autoCommandsLevel(store)
    guard let level else { return "commands ?" }
    if level == "none" { return "commands off at bwpc" }
    if level == "stop" || store.view?.session?.source == "replay" { return "stop only" }
    if !keyStored { return "no key" }
    return nil
}

// --- Commander ----------------------------------------------------------------------

/// One command that the page sent, and what came back.
struct AutoSent: Equatable {
    var control: AutoControl
    /// The value that went out, for example the band of a band request.
    var value: String?
    var cmdId: String
    /// The local time of the press.
    var at: Date
    /// False when the publish failed or no key was found.
    var sent: Bool
    /// Why the command did not go out: `no key` or `link`.
    var notSentWhy: String?
    var result: AutoOpCmdResult?

    var refused: Bool { result?.result == "refused" }
    var accepted: Bool { result != nil && !refused }
}

/// The feedback of the controls as one short line.
struct AutoLine: Equatable {
    var text: String
    var tone: Tone
    var control: AutoControl?
    /// A refused result, NO ANSWER, or NOT SENT: the control gets an amber border.
    var problem = false
}

@MainActor
@Observable
final class AutoCommander {
    private(set) var keyStored: Bool
    /// The last stop that the page sent.
    private(set) var stopSent: AutoSent?
    /// The last other command that the page sent.
    private(set) var last: AutoSent?

    @ObservationIgnored private let readKey: () -> Data?
    @ObservationIgnored private let publish: (String, String) -> Bool
    @ObservationIgnored private let clock: () -> Date

    /// [publish] sends one payload to a topic, not retained, and returns
    /// whether it went out.
    init(readKey: @escaping () -> Data?, publish: @escaping (String, String) -> Bool, clock: @escaping () -> Date = Date.init) {
        self.readKey = readKey
        self.publish = publish
        self.clock = clock
        keyStored = readKey() != nil
    }

    static let topic = "\(autoOpSlot)/cmd"

    /// Reads again whether a key is stored, after the settings changed.
    func refreshKey() { keyStored = readKey() != nil }

    /// Takes the results of the sent commands from a new view.
    func take(_ view: AutoOpView) {
        if let r = view.remote?.lastCmd, let id = r.cmdId {
            if var s = last, s.result == nil, s.cmdId == id { s.result = r; last = s }
            if var s = stopSent, s.result == nil, s.cmdId == id { s.result = r; stopSent = s }
        }
        // The latch answers a stop. From then on the page shows LATCHED from
        // the view, and an old stop must not show again after a resume.
        if stopSent != nil && view.latched == true { stopSent = nil }
    }

    /// Sends [control] with [value]. The caller checks the gate first.
    func send(_ control: AutoControl, _ value: AutoCmdValue = .none) {
        let id = newAutoOpCmdId()
        let now = clock()
        let rec: AutoSent
        if let key = readKey() {
            keyStored = true
            let payload = autoOpCmd(action: control.action, value: value, key: key, now: now, cmdId: id)
            let ok = publish(Self.topic, payload)
            rec = AutoSent(control: control, value: value.text, cmdId: id, at: now, sent: ok, notSentWhy: ok ? nil : "link")
        } else {
            keyStored = false
            rec = AutoSent(control: control, value: value.text, cmdId: id, at: now, sent: false, notSentWhy: "no key")
        }
        if control == .stop { stopSent = rec } else { last = rec }
    }

    /// The line of Stop TX at [now], or nil for no line.
    func stopLine(gate: String?, view: AutoOpView?, now: Date) -> AutoLine? {
        if let gate { return AutoLine(text: gate, tone: .amber) }
        if view?.stopUnconfirmed == true { return AutoLine(text: "WSJT-X STILL SENDING", tone: .red) }
        if view?.latched == true { return AutoLine(text: "LATCHED", tone: .red) }
        guard let s = stopSent else { return nil }
        if !s.sent {
            return AutoLine(text: s.notSentWhy == "no key" ? "NOT SENT · no key" : "NOT SENT · press again", tone: .amber)
        }
        if s.refused { return AutoLine(text: "STOP REFUSED · \(s.result?.reason ?? "?")", tone: .amber) }
        if s.accepted { return AutoLine(text: "STOP SENT", tone: .txt) }
        if now.timeIntervalSince(s.at) >= autoStopConfirmTime {
            return AutoLine(text: "STOP NOT CONFIRMED · press again", tone: .amber)
        }
        return AutoLine(text: "STOP SENT", tone: .txt)
    }

    /// The feedback line at [now], or nil. The reason of the gate goes first.
    func line(gate: String?, now: Date) -> AutoLine? {
        if let gate { return AutoLine(text: gate, tone: .mute) }
        guard let s = last else { return nil }
        let age = now.timeIntervalSince(s.at)
        let name = s.control == .band ? "BAND \(s.value ?? "?")" : s.control.label
        if !s.sent {
            if age >= autoProblemShowTime { return nil }
            return AutoLine(text: "\(name) NOT SENT\(s.notSentWhy == "no key" ? " · no key" : "")", tone: .amber,
                            control: s.control, problem: true)
        }
        if s.refused {
            if age >= autoProblemShowTime { return nil }
            return AutoLine(text: "\(name) REFUSED · \(s.result?.reason ?? "?")", tone: .amber, control: s.control, problem: true)
        }
        if s.accepted {
            if age >= autoAcceptedShowTime { return nil }
            return AutoLine(text: "\(name) ACCEPTED", tone: .mute, control: s.control)
        }
        if age >= autoAnswerTime {
            if age >= autoProblemShowTime { return nil }
            return AutoLine(text: "\(name) · NO ANSWER", tone: .amber, control: s.control, problem: true)
        }
        return AutoLine(text: "\(name) SENT", tone: .mute, control: s.control)
    }

    /// The band of the open band request of this page: sent, not refused,
    /// and the radio not yet on it (the amber pill of hf_console). Nil
    /// without one.
    func requestedBand(current: String?) -> String? {
        guard let s = last, s.control == .band, s.sent, !s.refused, let b = s.value, b != current else { return nil }
        return b
    }

    /// The control whose last command was refused or got no answer.
    func problemControl(gate: String?, now: Date) -> AutoControl? {
        guard let l = line(gate: gate, now: now), l.problem else { return nil }
        return l.control
    }
}

// --- Arm CQ -------------------------------------------------------------------------

/// The text of the Arm CQ button: the label, and a sub line or nil.
struct ArmCqText: Equatable {
    var top: String
    var sub: String?
    var armed: Bool
}

func armCqText(_ view: AutoOpView?, _ live: AutoLive) -> ArmCqText {
    let auto = view?.session?.mode == "auto"
    let arm = view?.arm
    var left = 0
    if arm?.source == "operator", let until = arm?.untilMs, let now = live.nowMs { left = until - now }
    if arm?.source == "confirm" { return ArmCqText(top: "CQ", sub: "CONFIRM", armed: false) }
    if left > 0 {
        let s = (left + 999) / 1000
        let pct = arm?.cqPercent.map { " · \($0)%" } ?? ""
        return ArmCqText(top: "CQ", sub: "\(s / 60):" + (s % 60 < 10 ? "0" : "") + "\(s % 60)" + pct, armed: true)
    }
    return ArmCqText(top: "ARM CQ", sub: auto ? nil : "auto only", armed: false)
}
