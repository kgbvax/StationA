// The text rules of the 75AUTO page, ported from hf_console
// (`lib/ui/auto/auto_words.dart`, `auto_live.dart`, `auto_top_bar.dart`,
// `next_action_card.dart`, `action_log_strip.dart`, `band_selector.dart`,
// `rx_list.dart`, `decode_list.dart`, `input_faults.dart`). Colors are
// [Tone]s here. The app maps them to the theme tokens.
import Foundation

enum Tone: Equatable {
    case txt, mute, faint, accent, green, amber, red, orange
}

// --- Words ------------------------------------------------------------------------

/// The short capital verb for an action name of 75auto.
func autoVerb(_ action: String?) -> String {
    guard let action, !action.isEmpty else { return "?" }
    switch action {
    case "call-station": return "CALL"
    case "send-cq": return "CQ"
    case "halt": return "HALT"
    case "end-tx": return "END TX"
    case "change-band", "qsy": return "QSY"
    case "log-qso", "logged": return "LOGGED"
    default: return action.replacingOccurrences(of: "-", with: " ").uppercased()
    }
}

/// OK for `took-effect`, else the result in capitals. Nil when the result
/// needs no word (`logged`, `shown`).
func autoOutcome(_ result: String?) -> String? {
    guard let result, !result.isEmpty, result != "logged", result != "shown" else { return nil }
    if result == "took-effect" { return "OK" }
    return result.replacingOccurrences(of: "-", with: " ").uppercased()
}

// --- Formats ----------------------------------------------------------------------

private func two(_ v: Int) -> String { v < 10 ? "0\(v)" : "\(v)" }

private let utcCalendar: Calendar = {
    var c = Calendar(identifier: .gregorian)
    c.timeZone = TimeZone(identifier: "UTC")!
    return c
}()

/// `HH:MM:SS` in UTC of Unix ms.
func utcHms(_ ms: Int) -> String {
    let d = utcCalendar.dateComponents([.hour, .minute, .second], from: Date(timeIntervalSince1970: Double(ms) / 1000))
    return "\(two(d.hour ?? 0)):\(two(d.minute ?? 0)):\(two(d.second ?? 0))"
}

/// `HH:MM` in UTC of Unix ms.
func utcHm(_ ms: Int) -> String { String(utcHms(ms).prefix(5)) }

func utcHms(_ date: Date) -> String { utcHms(Int(date.timeIntervalSince1970 * 1000)) }

/// The time of an RFC 3339 text as `HH:MM:SS` UTC, or the text itself.
func tsHms(_ ts: String) -> String {
    let f = ISO8601DateFormatter()
    if let d = f.date(from: ts) { return utcHms(d) }
    f.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
    if let d = f.date(from: ts) { return utcHms(d) }
    return ts
}

/// An age as short text: `0.4 s`, `12 s`, `3 min`.
func ageText(_ age: TimeInterval) -> String {
    let ms = Int(age * 1000)
    if ms < 10_000 { return String(format: "%.1f s", Double(ms) / 1000) }
    if ms < 120_000 { return "\(ms / 1000) s" }
    return "\(ms / 60_000) min"
}

/// The dial frequency as `14.074 000`.
func dialText(_ hz: Int) -> String {
    let mhz = hz / 1_000_000
    var rest = String(hz % 1_000_000)
    rest = String(repeating: "0", count: max(0, 6 - rest.count)) + rest
    return "\(mhz).\(rest.prefix(3)) \(rest.suffix(3))"
}

/// An SNR as `+05` or `-12`.
func snrText(_ snr: Int?) -> String {
    guard let snr else { return "" }
    return (snr < 0 ? "-" : "+") + two(abs(snr))
}

// --- Status strip -----------------------------------------------------------------

struct Pill: Equatable {
    var text: String
    var tone: Tone
    var dot = false
    var filled = false
}

@MainActor
func sessionPill(_ store: AutoOpStore) -> Pill {
    if store.status == "offline" {
        let since = store.statusChangedAt.map { " since \(utcHms($0))" } ?? ""
        return Pill(text: "75AUTO OFFLINE\(since)", tone: .red, dot: true)
    }
    if store.status == nil && store.view == nil { return Pill(text: "75AUTO ?", tone: .mute) }
    let state = store.view?.session?.state
    let (text, tone): (String, Tone) = switch state {
    case "running": ("RUNNING", .green)
    case "connecting": ("CONNECTING", .amber)
    case "ended": ("ENDED", .mute)
    case "not-started": ("NOT STARTED", .mute)
    case nil: ("SESSION ?", .mute)
    default: (state!.uppercased(), .mute)
    }
    return Pill(text: text, tone: tone, dot: true)
}

/// The mode pill. A missing mode is "?", never AUTO.
func modePill(_ view: AutoOpView?, _ live: AutoLive) -> Pill {
    switch view?.session?.mode {
    case "observe": return Pill(text: "OBSERVE", tone: .accent)
    case "confirm": return Pill(text: "CONFIRM", tone: .accent)
    case "auto":
        guard let end = view?.presenceEndMs, end > 0, let now = live.nowMs else {
            return Pill(text: "AUTO · PRESENCE ?", tone: .accent)
        }
        let left = end - now
        if left <= 0 { return Pill(text: "AUTO · PRESENCE 00:00 · HALT ARMED", tone: .amber) }
        let s = (left + 999) / 1000
        return Pill(text: "AUTO · PRESENCE \(two(s / 60)):\(two(s % 60))", tone: live.live ? .accent : .faint)
    default:
        return Pill(text: "MODE ?", tone: .mute)
    }
}

func agePill(host: String?, _ live: AutoLive) -> Pill {
    switch live.data {
    case .none: return Pill(text: "NO DATA", tone: .mute)
    case .retained: return Pill(text: live.ts.map { "RETAINED \(tsHms($0))" } ?? "RETAINED", tone: .amber)
    case .fresh:
        let age = live.age ?? 0
        return Pill(text: "\(host ?? "75auto") · \(ageText(age))", tone: age >= 3 ? .amber : .mute)
    case .stale:
        return Pill(text: live.age.map { "DATA STALE · \(ageText($0))" } ?? "DATA STALE", tone: .red)
    }
}

// --- Next action ------------------------------------------------------------------

struct NextActionText: Equatable {
    var title: String
    var what: String
    var tone: Tone
    var why: String
}

private func whatText(_ action: String?, _ call: String?, _ band: String?, entity: String?) -> String {
    let target = [call, entity, band].compactMap { $0 }.filter { !$0.isEmpty }.joined(separator: " · ")
    return [autoVerb(action), target].filter { !$0.isEmpty }.joined(separator: " ")
}

/// Whether `current` is still under way.
private func isLive(_ view: AutoOpView, _ c: AutoOpLogLine) -> Bool {
    if c.result == "sent" { return true }
    let dx = view.station?.dxCall ?? ""
    switch c.action {
    case "call-station": return !(c.call ?? "").isEmpty && c.call == dx
    case "send-cq": return dx.isEmpty
    default: return false
    }
}

private func entityOf(_ view: AutoOpView, _ call: String?) -> String? {
    guard let call, !call.isEmpty, view.station?.dxCall == call else { return nil }
    return view.station?.dxEntity
}

private func nonEmpty(_ s: String?) -> String? {
    guard let s, !s.isEmpty else { return nil }
    return s
}

func nextActionText(_ view: AutoOpView?) -> NextActionText {
    guard let view else { return NextActionText(title: "Next action", what: "no data", tone: .faint, why: "") }
    if view.latched == true {
        return NextActionText(title: "Stopped", what: "LATCHED · resume at the station", tone: .red, why: view.stopReason ?? "")
    }
    let hint = view.hint ?? ""
    if let p = view.pending {
        let why = [nonEmpty(p.reason), nonEmpty(p.rule).map { "rule \($0)" }].compactMap { $0 }.joined(separator: " · ")
        return NextActionText(title: "Next action", what: whatText(p.action, p.call, p.band, entity: entityOf(view, p.call)),
                              tone: .accent, why: why)
    }
    if let c = view.current, isLive(view, c) {
        let why = [autoOutcome(c.result), nonEmpty(c.gateReason), nonEmpty(c.reason), nonEmpty(hint)]
            .compactMap { $0 }.joined(separator: " · ")
        return NextActionText(title: "Current action", what: whatText(c.action, c.call, c.band, entity: entityOf(view, c.call)),
                              tone: .txt, why: why)
    }
    let blocks = view.idle?.blocks ?? []
    let more = (blocks.count - 1) + (view.idle?.moreBlocks ?? 0)
    var parts: [String] = []
    if let first = blocks.first {
        parts.append("\(first.call ?? "?"): \(first.why ?? "?")\(more > 0 ? " (+\(more) more)" : "")")
    }
    if !hint.isEmpty { parts.append(hint) }
    return NextActionText(title: "Next action", what: "no proposal", tone: .mute, why: parts.joined(separator: " · "))
}

/// `CONFIRM n s` from `deadline_ms` and the moving time of the view.
func confirmCountdown(_ p: AutoOpPending, _ live: AutoLive) -> (String, Tone) {
    let text: String
    if p.expired == true {
        text = "EXPIRED"
    } else if let d = p.deadlineMs, let now = live.nowMs {
        let left = d - now
        text = left <= 0 ? "CONFIRM 0 s" : "CONFIRM \((left + 999) / 1000) s"
    } else {
        text = "CONFIRM ?"
    }
    var soon = p.expired == true
    if let d = p.deadlineMs, let now = live.nowMs, d - now < 5000 { soon = true }
    return (text, !live.live ? .faint : soon ? .amber : .mute)
}

// --- Action log -------------------------------------------------------------------

struct LogEntry: Equatable {
    var text: String
    var tone: Tone
}

func actionLogEntries(_ view: AutoOpView?) -> [LogEntry] {
    var out: [LogEntry] = []
    if let bc = view?.station?.bandChange, let target = nonEmpty(bc.target) {
        let outcome = nonEmpty(bc.result).map { " " + $0.replacingOccurrences(of: "-", with: " ").uppercased() } ?? ""
        out.append(LogEntry(text: "QSY \(view?.station?.band ?? "?")→\(target)\(outcome)", tone: .amber))
    }
    // 75auto sends the log newest first (`internal/remote/state.go`).
    for (n, l) in (view?.log ?? []).enumerated() {
        let parts = [l.timeMs.map(utcHm), autoVerb(l.action), nonEmpty(l.call), nonEmpty(l.band),
                     autoOutcome(l.result), nonEmpty(l.gateReason).map { "(\($0))" }].compactMap { $0 }
        let tone: Tone = l.result == "refused" ? .amber : (n < 2 ? .txt : .faint)
        out.append(LogEntry(text: parts.joined(separator: " "), tone: tone))
    }
    return out
}

// --- Input faults -----------------------------------------------------------------

func autoInputFaults(_ view: AutoOpView?) -> [String] {
    func of(_ h: AutoOpHealth) -> String {
        let name = (h.name ?? h.interface ?? "?").uppercased()
        let reason = h.reason ?? ""
        return reason.isEmpty ? "\(name) not reporting" : "\(name) \(reason)"
    }
    let bad = (view?.health ?? []).filter { $0.fresh == false }
    var out = bad.filter { $0.interface == "digimode" }.map(of)
    if let rig = view?.rig, rig.present == true, rig.ok == false {
        out.append(nonEmpty(rig.reason).map { "RIG \($0)" } ?? "RIG fault")
    }
    out += bad.filter { $0.interface != "digimode" }.map(of)
    if view?.clockFailing == true { out.append("CLOCK failing") }
    return out
}

/// The text of the error line, or nil when there is nothing to show.
func errorLineText(error: String?, faults: [String]) -> String? {
    var parts: [String] = []
    if let e = nonEmpty(error) { parts.append("75AUTO ERROR · \(e)") }
    if !faults.isEmpty { parts.append("INPUT FAULT · " + faults.joined(separator: " · ")) }
    return parts.isEmpty ? nil : parts.joined(separator: " · ")
}

// --- Band column ------------------------------------------------------------------

/// The HF bands that the column always lists, with their FT8 dial.
let fixedBands: [(String, Int)] = [
    ("160m", 1_840_000), ("80m", 3_573_000), ("40m", 7_074_000), ("30m", 10_136_000), ("20m", 14_074_000),
    ("17m", 18_100_000), ("15m", 21_074_000), ("12m", 24_915_000), ("10m", 28_074_000),
]

private let bandOrder = ["2200m", "630m", "160m", "80m", "60m", "40m", "30m", "20m", "17m", "15m", "12m", "10m", "6m", "4m", "2m"]

private func bandRank(_ band: String) -> Double {
    if let i = bandOrder.firstIndex(of: band) { return Double(i) }
    var digits = band
    var unit = 1.0
    if band.hasSuffix("cm") { digits = String(band.dropLast(2)); unit = 100 } else if band.hasSuffix("m") { digits = String(band.dropLast()) } else { return 1e9 }
    guard let n = Double(digits), digits.allSatisfy({ $0.isNumber || $0 == "." }) else { return 1e9 }
    return Double(bandOrder.count) + 1000 - n / unit
}

/// More than 10 % higher than the current band. False without either value.
func isBetterBand(_ value: Int?, _ current: Int?) -> Bool {
    guard let value, let current else { return false }
    return value * 10 > current * 11
}

/// `empty`: a band of the table without a value (a dash). It shows dimmed,
/// as a band outside the table, but it stays selectable.
enum BandRowState: Equatable { case current, pending, better, empty, off, normal }

struct BandRow: Equatable {
    var band: String
    /// The band is in the band table of 75auto.
    var inTable: Bool
    var value: Int?
    /// The beam sector of the band, for example "WSW", or nil.
    var beam: String? = nil
    var state: BandRowState

    /// The label without the trailing "m".
    var label: String { band.hasSuffix("m") && !band.hasSuffix("cm") ? String(band.dropLast()) : band }
}

/// The rows of the band column: the band table of the view (else of /meta)
/// and the fixed HF bands, in a fixed band order. [requested] is the band of
/// the open band request of this page; it shows as pending, as a band
/// change in progress does.
func bandRows(_ view: AutoOpView?, metaBands: [String]?, requested: String? = nil) -> [BandRow] {
    let table: [AutoOpBandCount]
    if let b = view?.bands, !b.isEmpty {
        table = b.filter { $0.band != nil }
    } else {
        table = (metaBands ?? []).map { AutoOpBandCount(band: $0) }
    }
    if table.isEmpty { return [] }
    let known = Set(table.compactMap(\.band))
    var entries: [(AutoOpBandCount, Bool)] = table.map { ($0, true) }
    for (b, dial) in fixedBands where !known.contains(b) { entries.append((AutoOpBandCount(band: b, dialHz: dial), false)) }
    entries.sort { bandRank($0.0.band!) < bandRank($1.0.band!) }
    let current = view?.station?.band
    let pending = view?.station?.bandChange?.target
    let currentValue = table.first { $0.band == current }?.value
    return entries.map { (b, inTable) in
        let band = b.band!
        let state: BandRowState
        if band == current { state = .current }
        else if let pending, !pending.isEmpty, band == pending { state = .pending }
        else if band == requested { state = .pending }
        else if inTable && isBetterBand(b.value, currentValue) { state = .better }
        else if !inTable { state = .off }
        else if b.value == nil { state = .empty }
        else { state = .normal }
        return BandRow(band: band, inTable: inTable, value: inTable ? b.value : nil,
                       beam: inTable ? b.beam : nil, state: state)
    }
}

// --- Decode lists -----------------------------------------------------------------

struct DecodeGroup: Equatable {
    var periodStartMs: Int?
    var decodes: [AutoOpDecode]
    /// A period older than the newest one.
    var old: Bool

    var header: String {
        guard let p = periodStartMs, p != 0 else { return "period ?" }
        return utcHms(p)
    }
}

/// The decodes grouped by period, newest period first.
func decodeGroups(_ view: AutoOpView?) -> [DecodeGroup] {
    var order: [Int?] = []
    var byPeriod: [Int: [AutoOpDecode]] = [:]
    let missing = -1
    for d in view?.decodes ?? [] {
        let key = d.periodStartMs ?? missing
        if byPeriod[key] == nil { order.append(d.periodStartMs) }
        byPeriod[key, default: []].append(d)
    }
    let periods = order.sorted { ($0 ?? Int.min) > ($1 ?? Int.min) }
    return periods.enumerated().map { (i, p) in
        DecodeGroup(periodStartMs: p, decodes: byPeriod[p ?? missing] ?? [], old: i > 0)
    }
}

struct DecodeStyle: Equatable {
    var tone: Tone
    var bold: Bool
    /// The row fill: none, the target fill, or the red "to me" fill.
    var fill: Fill
    var tags: [(String, Tone)]

    enum Fill: Equatable { case none, target, toMe }

    static func == (a: DecodeStyle, b: DecodeStyle) -> Bool {
        a.tone == b.tone && a.bold == b.bold && a.fill == b.fill && a.tags.map(\.0) == b.tags.map(\.0)
    }
}

/// The look of one decode row. [toMeTagOnly] drops the tags of a row to me
/// (RX list).
func decodeStyle(_ d: AutoOpDecode, dxCall: String?, old: Bool, toMeTagOnly: Bool = false) -> DecodeStyle {
    var s = DecodeStyle(tone: old ? .faint : (d.cq ? .green : .txt), bold: false, fill: .none, tags: [])
    if let c = d.call, let dx = dxCall, !dx.isEmpty, c == dx {
        s.tone = .accent; s.bold = true; s.fill = .target
        s.tags.append(("TGT", .accent))
    }
    if d.needed { s.tags.append(("NEW", .amber)) }
    if d.toMe {
        s.tone = .red; s.bold = true; s.fill = .toMe
        if toMeTagOnly { s.tags = [] }
    }
    return s
}

// --- DX card ----------------------------------------------------------------------

func dxTitle(_ st: AutoOpStation?) -> String {
    if let r = st?.repeatCount, r > 0 { return "DX call · rpt \(r)" }
    if let t = st?.tryCount, t > 0 { return "DX call · try \(t)" }
    return "DX call"
}

enum StageChipState: Equatable { case current, done, dark, next }

/// One QSO stage chip: its name, its state, and the sender arrow of the
/// current chip (→ our message, ← the DX's), or nil.
struct StageChip: Equatable {
    var name: String
    var state: StageChipState
    var arrow: String?
}

/// The chips for the stage of 75auto, by position only: the chips before
/// the current one are done, the chips after it dark. NEXT (a target with
/// no message yet) shows CALL as next. Without a DX call or a known stage,
/// no chip is lit.
func stageChips(stage: String?, from: String?, call: String?) -> [StageChip] {
    guard let call, !call.isEmpty, let stage else { return qsoStages.map { StageChip(name: $0, state: .dark) } }
    if stage == "NEXT" {
        return qsoStages.enumerated().map { StageChip(name: $1, state: $0 == 0 ? .next : .dark) }
    }
    guard let now = qsoStages.firstIndex(of: stage) else { return qsoStages.map { StageChip(name: $0, state: .dark) } }
    let arrow: String? = switch from {
    case "me": "→"
    case "dx": "←"
    default: nil
    }
    return qsoStages.enumerated().map { (i, name) in
        if i < now { return StageChip(name: name, state: .done) }
        if i == now { return StageChip(name: name, state: .current, arrow: name == "LOG" ? nil : arrow) }
        return StageChip(name: name, state: .dark)
    }
}

// --- Beam cone ----------------------------------------------------------------------

/// One radiation cone of the HF beam: its center bearing and half width in
/// degrees. `reverse` is the back lobe (amber), as on the hf_console compass.
struct BeamCone: Equatable {
    var center: Double
    var half: Double
    var reverse: Bool
}

/// The bands of the HF beam (the Ultrabeam covers 6 m to 20 m).
let beamBands: Set<String> = ["6m", "10m", "12m", "15m", "17m", "20m"]

/// The radiation cones of the HF beam, as `_beams` of the hf_console compass:
/// forward and reverse ±30°, bidirectional ±45° both ways. None without an
/// online rotator with an azimuth, or with the radio off the bands of the
/// beam. A missing direction counts as forward, as on the compass.
func beamCones(az: Double?, direction: String?, band: String?, rotatorOnline: Bool,
               antenna: String? = nil) -> [BeamCone] {
    guard rotatorOnline, let az, let band, beamBands.contains(band) else { return [] }
    // The cones only mean something for the beam (port4). With another
    // antenna selected they are hidden. An unknown selection keeps them.
    if let antenna, antenna != "port4" { return [] }
    let back = (az + 180).truncatingRemainder(dividingBy: 360)
    switch direction ?? "forward" {
    case "reverse": return [BeamCone(center: back, half: 30, reverse: true)]
    case "bidirectional": return [BeamCone(center: az, half: 45, reverse: false), BeamCone(center: back, half: 45, reverse: true)]
    default: return [BeamCone(center: az, half: 30, reverse: false)]
    }
}

/// The point at [km] along the great circle from (lat, lon) at [bearing].
func geoDestination(lat: Double, lon: Double, bearing: Double, km: Double) -> (lat: Double, lon: Double) {
    let r = Double.pi / 180
    let d = km / 6371.0
    let p1 = lat * r, l1 = lon * r, b = bearing * r
    let p2 = asin(sin(p1) * cos(d) + cos(p1) * sin(d) * cos(b))
    let l2 = l1 + atan2(sin(b) * sin(d) * cos(p1), cos(d) - sin(p1) * sin(p2))
    var lonDeg = l2 / r
    lonDeg = (lonDeg + 540).truncatingRemainder(dividingBy: 360) - 180
    return (p2 / r, lonDeg)
}

/// The great-circle distance between two points, in km.
func geoDistanceKm(_ lat1: Double, _ lon1: Double, _ lat2: Double, _ lon2: Double) -> Double {
    let r = Double.pi / 180
    let a = pow(sin((lat2 - lat1) * r / 2), 2) + cos(lat1 * r) * cos(lat2 * r) * pow(sin((lon2 - lon1) * r / 2), 2)
    return 2 * 6371.0 * asin(min(1, sqrt(a)))
}

/// The outline of [cone] from (lat, lon) out to [km]: the apex, out along
/// the left edge, the arc in steps of at most 3°, and back along the right
/// edge. The edges are great circles, so they get 10 points each and bend
/// on a flat map as a beam does.
func conePolygon(lat: Double, lon: Double, cone: BeamCone, km: Double) -> [(lat: Double, lon: Double)] {
    let a0 = cone.center - cone.half, a1 = cone.center + cone.half
    let steps = max(2, Int((cone.half * 2 / 3).rounded(.up)))
    var out = [(lat: lat, lon: lon)]
    for i in 1..<10 { out.append(geoDestination(lat: lat, lon: lon, bearing: a0, km: km * Double(i) / 10)) }
    for i in 0...steps {
        out.append(geoDestination(lat: lat, lon: lon, bearing: a0 + (a1 - a0) * Double(i) / Double(steps), km: km))
    }
    for i in stride(from: 9, to: 0, by: -1) { out.append(geoDestination(lat: lat, lon: lon, bearing: a1, km: km * Double(i) / 10)) }
    return out
}

// --- Remote focus ---------------------------------------------------------------

/// When the focus of the Siri Remote shows on the TV page. tvOS always
/// keeps one control focused, but the page hides the focus look 10 s after
/// the last input from the remote, so a TV left alone shows only the band
/// and control states. The first input after that only brings the focus
/// back: a press within 0.4 s of it sends nothing.
struct FocusIdle: Equatable {
    static let hideAfter: TimeInterval = 10
    static let wakeGuard: TimeInterval = 0.4

    private(set) var lastInput: Date
    private(set) var revealedAt: Date?

    init(now: Date) { lastInput = now }

    func shown(at now: Date) -> Bool { now.timeIntervalSince(lastInput) < Self.hideAfter }

    mutating func input(at now: Date) {
        if !shown(at: now) { revealedAt = now }
        lastInput = now
    }

    /// A press acts only while the focus shows, and not on the input that
    /// brought it back. The press can reach the page before or after that
    /// input, so both orders send nothing.
    func pressAllowed(at now: Date) -> Bool {
        guard shown(at: now) else { return false }
        if let r = revealedAt, now >= r, now.timeIntervalSince(r) < Self.wakeGuard { return false }
        return true
    }
}

// --- BUSY -----------------------------------------------------------------------------

/// The occupancy at the Tx offset from which the BUSY box shows the TX value
/// in amber. It only marks the value: 75auto does not act on it.
let busyTxWarnPct = 50

/// The text of the BUSY box (`busyText` of hf_console): the occupied share of
/// the passband in the periods of the next reply, and the small text with the
/// occupancy at the Tx offset and, when a clearer offset exists, that offset.
/// "?" without congestion data, "–" before the first received period.
func busyText(_ st: AutoOpStation?) -> (value: String, sub: String, warn: Bool) {
    guard let c = st?.nextCongestion, let occupied = c.occupiedPct else { return ("?", "no data", false) }
    if (c.receivedPeriods ?? 0) == 0 || (c.weightPct ?? 0) == 0 { return ("–", "no RX yet", false) }
    let tx = c.txCostPct
    var sub = "TX " + (tx.map { "\($0)%" } ?? "?")
    let best = c.bestHz ?? 0
    if let tx, best > 0, best != st?.txDf, (c.bestCostPct ?? 100) < tx { sub += " → \(best)" }
    return ("\(occupied)%", sub, (tx ?? 0) >= busyTxWarnPct && tx != nil)
}
