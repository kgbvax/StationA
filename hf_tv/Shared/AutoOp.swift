// The automatic digimode operator, the logic slot `muehle/hf/auto-op` of
// 75auto on bwpc. Contract: `docs/interfaces/auto-op-mqtt-api.md` in the
// 75auto repository. This is a port of `hf_console/lib/store/auto_op.dart`
// with the remote result; the signing is in AutoCommand.swift.
//
// Reading rules (the same as in hf_console):
// - Each key is read with a type guard. A missing value or a value of the
//   wrong type gives nil. The parser never puts a default in the place of
//   an unknown value.
// - The booleans of a decode are left out when they are false. There a
//   missing boolean reads as false.
// - A document whose structure is wrong (an object that is not an object,
//   a list that is not a list, or a list entry that is not an object) is
//   malformed. `AutoOpView.fromState` then returns nil.
// - `ts` is never compared with the local clock.
import Foundation

let autoOpSlot = "muehle/hf/auto-op"

/// The QSO stages in order, as 75auto names them.
let qsoStages = ["CALL", "RPT", "R+RPT", "RR73", "LOG"]

typealias JSONObject = [String: Any]

// --- Type guards ------------------------------------------------------------------

private func isBool(_ n: NSNumber) -> Bool { CFGetTypeID(n) == CFBooleanGetTypeID() }

func jStr(_ v: Any?) -> String? { v as? String }

func jBool(_ v: Any?) -> Bool? {
    guard let n = v as? NSNumber, isBool(n) else { return nil }
    return n.boolValue
}

/// An integer, or nil. A JSON number with a fraction is not an integer.
/// A JSON number that is not a boolean, as a Double.
func jDouble(_ v: Any?) -> Double? {
    guard let n = v as? NSNumber, !isBool(n), n.doubleValue.isFinite else { return nil }
    return n.doubleValue
}

func jInt(_ v: Any?) -> Int? {
    guard let n = v as? NSNumber, !isBool(n) else { return nil }
    let t = String(cString: n.objCType)
    if t == "d" || t == "f" {
        let d = n.doubleValue
        guard d.isFinite, d == d.rounded(), abs(d) < 9.0e15 else { return nil }
        return Int(d)
    }
    return n.intValue
}

struct Malformed: Error {}

/// The object at [v]. Nil when [v] is missing or null. Malformed otherwise.
func jObj(_ v: Any?) throws -> JSONObject? {
    guard let v, !(v is NSNull) else { return nil }
    guard let o = v as? JSONObject else { throw Malformed() }
    return o
}

/// The list of objects at [v], each parsed by [each].
func jList<T>(_ v: Any?, _ each: (JSONObject) throws -> T) throws -> [T]? {
    guard let v, !(v is NSNull) else { return nil }
    guard let a = v as? [Any] else { throw Malformed() }
    return try a.map { e in
        guard let o = e as? JSONObject else { throw Malformed() }
        return try each(o)
    }
}

/// Parses a payload as a JSON object, or nil.
func jsonObject(_ data: Data) -> JSONObject? {
    (try? JSONSerialization.jsonObject(with: data, options: [.fragmentsAllowed])) as? JSONObject
}

// --- /state -------------------------------------------------------------------------

struct AutoOpSession: Equatable {
    var state, ruleSet, level, mode, source: String?

    init(state: String? = nil, ruleSet: String? = nil, level: String? = nil, mode: String? = nil, source: String? = nil) {
        self.state = state; self.ruleSet = ruleSet; self.level = level; self.mode = mode; self.source = source
    }

    init(_ m: JSONObject) {
        self.init(state: jStr(m["state"]), ruleSet: jStr(m["rule_set"]), level: jStr(m["level"]),
                  mode: jStr(m["mode"]), source: jStr(m["source"]))
    }
}

struct AutoOpBandChange: Equatable {
    var target, result: String?
    init(target: String? = nil, result: String? = nil) { self.target = target; self.result = result }
    init(_ m: JSONObject) { self.init(target: jStr(m["target"]), result: jStr(m["result"])) }
}

struct AutoOpStation: Equatable {
    var band: String?
    var dialHz: Int?
    var mode, dxCall, dxEntity, dxName, dxImage: String?
    var dxKm, txDf, rxDf: Int?
    var txEnabled, transmitting: Bool?
    var periodMs, slotOffsetMs: Int?
    var bandChange: AutoOpBandChange?
    var decodeCount, lastDecodeEndMs: Int?
    var qsoStage, qsoStageFrom: String?
    var tryCount, repeatCount: Int?
    var targetChoice: String?
    var path: AutoOpPath?
    /// How busy the passband is: one entry for the even and one for the odd
    /// periods. Nil with an older 75auto.
    var congestion: [AutoOpCongestion]?

    /// The congestion of the periods of the next reply, or nil.
    var nextCongestion: AutoOpCongestion? { congestion?.first { $0.next == true } }

    init() {}

    init(_ m: JSONObject) throws {
        band = jStr(m["band"])
        dialHz = jInt(m["dial_hz"])
        mode = jStr(m["mode"])
        dxCall = jStr(m["dx_call"])
        dxEntity = jStr(m["dx_entity"])
        dxName = jStr(m["dx_name"])
        dxImage = jStr(m["dx_image"])
        dxKm = jInt(m["dx_km"])
        txDf = jInt(m["tx_df"])
        rxDf = jInt(m["rx_df"])
        txEnabled = jBool(m["tx_enabled"])
        transmitting = jBool(m["transmitting"])
        periodMs = jInt(m["period_ms"])
        slotOffsetMs = jInt(m["slot_offset_ms"])
        bandChange = try jObj(m["band_change"]).map(AutoOpBandChange.init)
        decodeCount = jInt(m["decode_count"])
        lastDecodeEndMs = jInt(m["last_decode_end_ms"])
        qsoStage = jStr(m["qso_stage"])
        qsoStageFrom = jStr(m["qso_stage_from"])
        tryCount = jInt(m["try_count"])
        repeatCount = jInt(m["repeat_count"])
        targetChoice = jStr(m["target_choice"])
        path = try jObj(m["path"]).flatMap(AutoOpPath.init)
        congestion = try jList(m["congestion"], AutoOpCongestion.init)
    }
}

/// One entry of `station.congestion`: how busy the passband is in the even
/// or the odd periods, from the decodes of the last 6 minutes. Percentages
/// are 0 to 100.
struct AutoOpCongestion: Equatable {
    var periods: String?
    /// True for the periods in which a reply goes out next.
    var next: Bool?
    var receivedPeriods, weightPct, occupiedPct, txCostPct: Int?
    var txClearanceHz, bestHz, bestCostPct, bestClearanceHz: Int?
    var bestInBandPlan: Bool?

    init(_ m: JSONObject) {
        periods = jStr(m["periods"])
        next = jBool(m["next"])
        receivedPeriods = jInt(m["received_periods"])
        weightPct = jInt(m["weight_pct"])
        occupiedPct = jInt(m["occupied_pct"])
        txCostPct = jInt(m["tx_cost_pct"])
        txClearanceHz = jInt(m["tx_clearance_hz"])
        bestHz = jInt(m["best_hz"])
        bestCostPct = jInt(m["best_cost_pct"])
        bestClearanceHz = jInt(m["best_clearance_hz"])
        bestInBandPlan = jBool(m["best_in_band_plan"])
    }
}

/// `station.path`: the own position and the DX position, in degrees north
/// and east. Nil when a number is missing or out of range.
struct AutoOpPath: Equatable, Hashable {
    var deLat, deLon, dxLat, dxLon: Double

    init(deLat: Double, deLon: Double, dxLat: Double, dxLon: Double) {
        self.deLat = deLat; self.deLon = deLon; self.dxLat = dxLat; self.dxLon = dxLon
    }

    init?(_ m: JSONObject) {
        guard let a = jDouble(m["de_lat"]), let b = jDouble(m["de_lon"]),
              let c = jDouble(m["dx_lat"]), let d = jDouble(m["dx_lon"]),
              abs(a) <= 90, abs(c) <= 90, abs(b) <= 180, abs(d) <= 180 else { return nil }
        self.init(deLat: a, deLon: b, dxLat: c, dxLon: d)
    }

    /// The short path bearing from the own position to the DX, 0 to 359 degrees.
    var bearing: Int {
        let r = Double.pi / 180
        let p1 = deLat * r, p2 = dxLat * r, dl = (dxLon - deLon) * r
        let y = sin(dl) * cos(p2)
        let x = cos(p1) * sin(p2) - sin(p1) * cos(p2) * cos(dl)
        let b = Int((atan2(y, x) / r).rounded())
        return (b % 360 + 360) % 360
    }
}

/// The title of the path map: bearing and distance, or just the name.
func pathTitle(_ st: AutoOpStation?) -> String {
    guard let p = st?.path else { return "Path" }
    if let km = st?.dxKm, km > 0 { return "Path · \(p.bearing)° · \(km)km" }
    return "Path · \(p.bearing)°"
}

struct AutoOpPending: Equatable {
    var id: Int?
    var rule, action, call, band, reason: String?
    var priority, deadlineMs: Int?
    var expired: Bool?

    init() {}

    init(_ m: JSONObject) {
        id = jInt(m["id"]); rule = jStr(m["rule"]); action = jStr(m["action"]); call = jStr(m["call"])
        band = jStr(m["band"]); reason = jStr(m["reason"]); priority = jInt(m["priority"])
        deadlineMs = jInt(m["deadline_ms"]); expired = jBool(m["expired"])
    }
}

/// One line of the action log, and `current`.
struct AutoOpLogLine: Equatable {
    var id, timeMs: Int?
    var rule, action, call, band, result, cause, gateReason, reason: String?

    init(id: Int? = nil, timeMs: Int? = nil, rule: String? = nil, action: String? = nil, call: String? = nil,
         band: String? = nil, result: String? = nil, cause: String? = nil, gateReason: String? = nil, reason: String? = nil) {
        self.id = id; self.timeMs = timeMs; self.rule = rule; self.action = action; self.call = call
        self.band = band; self.result = result; self.cause = cause; self.gateReason = gateReason; self.reason = reason
    }

    init(_ m: JSONObject) {
        self.init(id: jInt(m["id"]), timeMs: jInt(m["time_ms"]), rule: jStr(m["rule"]), action: jStr(m["action"]),
                  call: jStr(m["call"]), band: jStr(m["band"]), result: jStr(m["result"]), cause: jStr(m["cause"]),
                  gateReason: jStr(m["gate_reason"]), reason: jStr(m["reason"]))
    }
}

struct AutoOpIdleBlock: Equatable {
    var call, why: String?
    init(call: String? = nil, why: String? = nil) { self.call = call; self.why = why }
    init(_ m: JSONObject) { self.init(call: jStr(m["call"]), why: jStr(m["why"])) }
}

struct AutoOpIdle: Equatable {
    var proposed: Int?
    var blocks: [AutoOpIdleBlock]?
    var moreBlocks: Int?

    init(proposed: Int? = nil, blocks: [AutoOpIdleBlock]? = nil, moreBlocks: Int? = nil) {
        self.proposed = proposed; self.blocks = blocks; self.moreBlocks = moreBlocks
    }

    init(_ m: JSONObject) throws {
        self.init(proposed: jInt(m["proposed"]), blocks: try jList(m["blocks"], AutoOpIdleBlock.init),
                  moreBlocks: jInt(m["more_blocks"]))
    }
}

struct AutoOpArm: Equatable {
    var source: String?
    var untilMs: Int?
    /// The share of the cycles in which a CQ wins over the calls to needed
    /// stations, in percent. Each press on Arm CQ while armed adds 25.
    var cqPercent: Int?
    init(_ m: JSONObject) { source = jStr(m["source"]); untilMs = jInt(m["until_ms"]); cqPercent = jInt(m["cq_percent"]) }
}

/// One decode of `decodes[]`. A missing boolean reads as false.
struct AutoOpDecode: Equatable {
    var periodStartMs, df, snr: Int?
    /// Decode text from the air. Show it as plain text only.
    var text, call: String?
    var needed = false, cq = false, toMe = false, latest = false

    init(periodStartMs: Int? = nil, df: Int? = nil, snr: Int? = nil, text: String? = nil, call: String? = nil,
         needed: Bool = false, cq: Bool = false, toMe: Bool = false, latest: Bool = false) {
        self.periodStartMs = periodStartMs; self.df = df; self.snr = snr; self.text = text; self.call = call
        self.needed = needed; self.cq = cq; self.toMe = toMe; self.latest = latest
    }

    init(_ m: JSONObject) {
        self.init(periodStartMs: jInt(m["period_start_ms"]), df: jInt(m["df"]), snr: jInt(m["snr"]),
                  text: jStr(m["text"]), call: jStr(m["call"]), needed: jBool(m["needed"]) == true,
                  cq: jBool(m["cq"]) == true, toMe: jBool(m["to_me"]) == true, latest: jBool(m["latest"]) == true)
    }
}

struct AutoOpTxLine: Equatable {
    var periodStartMs: Int?
    var band: String?
    var df: Int?
    var text: String?

    init(periodStartMs: Int? = nil, band: String? = nil, df: Int? = nil, text: String? = nil) {
        self.periodStartMs = periodStartMs; self.band = band; self.df = df; self.text = text
    }

    init(_ m: JSONObject) {
        self.init(periodStartMs: jInt(m["period_start_ms"]), band: jStr(m["band"]), df: jInt(m["df"]), text: jStr(m["text"]))
    }
}

/// One band of `bands[]`.
struct AutoOpBandCount: Equatable {
    var band: String?
    var dialHz: Int?
    var seen: Bool?
    var count, periodStartMs: Int?
    /// The points of the band from the last band survey, or nil.
    var value: Int?
    /// The compass sector of the needed stations of the band from the same
    /// survey, for example "WSW", or nil.
    var beam: String?

    init(band: String? = nil, dialHz: Int? = nil, seen: Bool? = nil, count: Int? = nil, periodStartMs: Int? = nil,
         value: Int? = nil, beam: String? = nil) {
        self.band = band; self.dialHz = dialHz; self.seen = seen; self.count = count
        self.periodStartMs = periodStartMs; self.value = value; self.beam = beam
    }

    init(_ m: JSONObject) {
        let beam = jStr(m["beam"])
        self.init(band: jStr(m["band"]), dialHz: jInt(m["dial_hz"]), seen: jBool(m["seen"]), count: jInt(m["count"]),
                  periodStartMs: jInt(m["period_start_ms"]), value: jInt(m["value"]),
                  beam: beam?.isEmpty == false ? beam : nil)
    }
}

struct AutoOpHealth: Equatable {
    var interface, name: String?
    var fresh: Bool?
    var reason: String?

    init(interface: String? = nil, name: String? = nil, fresh: Bool? = nil, reason: String? = nil) {
        self.interface = interface; self.name = name; self.fresh = fresh; self.reason = reason
    }

    init(_ m: JSONObject) {
        self.init(interface: jStr(m["interface"]), name: jStr(m["name"]), fresh: jBool(m["fresh"]), reason: jStr(m["reason"]))
    }
}

struct AutoOpRig: Equatable {
    var present, ok: Bool?
    var name, reason: String?

    init(present: Bool? = nil, ok: Bool? = nil, name: String? = nil, reason: String? = nil) {
        self.present = present; self.ok = ok; self.name = name; self.reason = reason
    }

    init(_ m: JSONObject) {
        self.init(present: jBool(m["present"]), ok: jBool(m["ok"]), name: jStr(m["name"]), reason: jStr(m["reason"]))
    }
}

/// `remote.last_cmd`: the result of the latest command.
struct AutoOpCmdResult: Equatable {
    var cmdId, action: String?
    /// `accepted` or `refused`.
    var result, reason: String?
    var atMs: Int?

    init(cmdId: String? = nil, action: String? = nil, result: String? = nil, reason: String? = nil, atMs: Int? = nil) {
        self.cmdId = cmdId; self.action = action; self.result = result; self.reason = reason; self.atMs = atMs
    }

    init(_ m: JSONObject) {
        self.init(cmdId: jStr(m["cmd_id"]), action: jStr(m["action"]), result: jStr(m["result"]),
                  reason: jStr(m["reason"]), atMs: jInt(m["at_ms"]))
    }
}

/// `remote`: the state of the remote command path.
struct AutoOpRemote: Equatable {
    /// `none`, `stop`, or `operate`.
    var commands: String?
    var lastCmd: AutoOpCmdResult?

    init(commands: String? = nil, lastCmd: AutoOpCmdResult? = nil) { self.commands = commands; self.lastCmd = lastCmd }

    init(_ m: JSONObject) throws {
        self.init(commands: jStr(m["commands"]), lastCmd: try jObj(m["last_cmd"]).map(AutoOpCmdResult.init))
    }
}

/// The whole `/state` document of the slot. `start` is only checked for its
/// structure: it serves the start panel, which hf_tv leaves out.
struct AutoOpView: Equatable {
    /// RFC 3339 UTC time of the publish on bwpc. Show it, never compare it
    /// with the local clock.
    var ts: String?
    var seq, nowMs: Int?
    var session: AutoOpSession?
    var station: AutoOpStation?
    var presenceEndMs: Int?
    var pending: AutoOpPending?
    var current: AutoOpLogLine?
    var idle: AutoOpIdle?
    var hint: String?
    var arm: AutoOpArm?
    var latched, stopUnconfirmed: Bool?
    var stopReason, cycleError: String?
    var decodes: [AutoOpDecode]?
    var txLines: [AutoOpTxLine]?
    var bands: [AutoOpBandCount]?
    var log: [AutoOpLogLine]?
    var health: [AutoOpHealth]?
    var rig: AutoOpRig?
    var clockFailing: Bool?
    var remote: AutoOpRemote?
    var error: String?

    init() {}

    /// Parses a `/state` document. Nil for a malformed document.
    static func fromState(_ s: JSONObject) -> AutoOpView? {
        do {
            var v = AutoOpView()
            v.ts = jStr(s["ts"])
            v.seq = jInt(s["seq"])
            v.nowMs = jInt(s["now_ms"])
            v.session = try jObj(s["session"]).map(AutoOpSession.init)
            if let start = try jObj(s["start"]) {
                let sets = start["rule_sets"]
                if let sets, !(sets is NSNull) {
                    guard let a = sets as? [Any], a.allSatisfy({ $0 is String }) else { throw Malformed() }
                }
                _ = try jObj(start["last"])
            }
            v.station = try jObj(s["station"]).map(AutoOpStation.init)
            v.presenceEndMs = jInt(s["presence_end_ms"])
            v.pending = try jObj(s["pending"]).map(AutoOpPending.init)
            v.current = try jObj(s["current"]).map(AutoOpLogLine.init)
            v.idle = try jObj(s["idle"]).map(AutoOpIdle.init)
            v.hint = jStr(s["hint"])
            v.arm = try jObj(s["arm"]).map(AutoOpArm.init)
            v.latched = jBool(s["latched"])
            v.stopUnconfirmed = jBool(s["stop_unconfirmed"])
            v.stopReason = jStr(s["stop_reason"])
            v.cycleError = jStr(s["cycle_error"])
            v.decodes = try jList(s["decodes"], AutoOpDecode.init)
            v.txLines = try jList(s["tx_lines"], AutoOpTxLine.init)
            v.bands = try jList(s["bands"], AutoOpBandCount.init)
            v.log = try jList(s["log"], AutoOpLogLine.init)
            v.health = try jList(s["health"], AutoOpHealth.init)
            v.rig = try jObj(s["rig"]).map(AutoOpRig.init)
            v.clockFailing = jBool(s["clock_failing"])
            v.remote = try jObj(s["remote"]).map(AutoOpRemote.init)
            v.error = jStr(s["error"])
            return v
        } catch {
            return nil
        }
    }
}

// --- /beat and /meta ---------------------------------------------------------------

struct AutoOpBeat: Equatable {
    var ts: String?
    /// The `seq` of the latest `/state`.
    var stateSeq, nowMs, slotOffsetMs: Int?

    init(ts: String? = nil, stateSeq: Int? = nil, nowMs: Int? = nil, slotOffsetMs: Int? = nil) {
        self.ts = ts; self.stateSeq = stateSeq; self.nowMs = nowMs; self.slotOffsetMs = slotOffsetMs
    }

    init(_ b: JSONObject) {
        self.init(ts: jStr(b["ts"]), stateSeq: jInt(b["state_seq"]), nowMs: jInt(b["now_ms"]), slotOffsetMs: jInt(b["slot_offset_ms"]))
    }
}

/// The values of `capabilities.commands` in `/meta`.
let autoOpCommandLevels: Set<String> = ["none", "stop", "operate"]

struct AutoOpMeta: Equatable {
    var host, location: String?
    /// `none`, `stop`, or `operate`. Nil when missing or another value.
    var commands: String?
    /// The bands of the band table, in dial order. Nil when missing.
    var bands: [String]?

    init(_ m: JSONObject) {
        let c = m["capabilities"] as? JSONObject ?? [:]
        host = jStr(m["host"])
        location = jStr(m["location"])
        if let c = jStr(c["commands"]), autoOpCommandLevels.contains(c) { commands = c }
        if let a = c["bands"] as? [Any], a.allSatisfy({ $0 is String }) {
            bands = a.compactMap { $0 as? String }
        }
    }
}
