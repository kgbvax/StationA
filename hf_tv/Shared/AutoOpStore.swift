// The state of the auto-op slot for the page, with the freshness rule of
// the contract (§6), ported from `hf_console/lib/store/bus_store.dart` and
// `lib/ui/auto/auto_live.dart`:
// - Fresh after a /beat, or a live (not retained) /state with a new `seq`.
// - Stale after 6 s without a fresh message while a session runs or
//   connects, after 25 s without a session, and at once when the link is
//   down.
// - A retained /state at the subscribe is RETAINED until the first fresh
//   message. `ts` is never compared with the local clock.
import Foundation
import Observation

enum AutoData: Equatable {
    case none, retained, fresh, stale
}

let autoStaleRunning: TimeInterval = 6
let autoStaleIdle: TimeInterval = 25

/// One reading of the freshness at a local time.
struct AutoLive: Equatable {
    var data: AutoData
    /// Time since the last fresh message. Nil before one arrived.
    var age: TimeInterval?
    var ts: String?
    /// The time of the view on bwpc, moved on by the local clock while
    /// fresh, frozen otherwise.
    var nowMs: Int?
    /// The time into the period, moved on like [nowMs], wrapped at the period.
    var slotOffsetMs: Int?
    var periodMs: Int?

    var live: Bool { data == .fresh }
}

@MainActor
@Observable
final class AutoOpStore {
    private(set) var view: AutoOpView?
    private(set) var meta: AutoOpMeta?
    private(set) var beat: AutoOpBeat?
    /// `/status`: `online` or `offline`, or nil.
    private(set) var status: String?
    /// Local time of the last change of [status].
    private(set) var statusChangedAt: Date?
    private(set) var linkUp = false
    /// Why the link is down, for the banner.
    private(set) var linkReason = ""
    /// Local time of the last fresh message on this connection.
    private(set) var freshAt: Date?
    private(set) var malformedPayloads = 0
    /// Called with each new good view, for the results of sent commands.
    /// The azimuth of the HF beam from `muehle/hf/rotator/state` (`az`).
    private(set) var rotatorAz: Double?
    /// The `/status` of the HF rotator bridge, for example `online`.
    private(set) var rotatorStatus: String?
    /// The radiation direction of the beam from `muehle/hf/ant-ctrl/state`
    /// (`direction`): `forward`, `reverse`, or `bidirectional`.
    private(set) var antDirection: String?
    /// The selected antenna port from `muehle/hf/ant-switch/state`
    /// (`selected`). The beam is `port4`.
    private(set) var antSelected: String?
    /// The QSO rate history of the RATE box, fed from each good view.
    private(set) var rate = AutoRateHistory()

    @ObservationIgnored var onView: ((AutoOpView) -> Void)?
    @ObservationIgnored private var lastSeq: Int?
    @ObservationIgnored private let clock: () -> Date

    init(clock: @escaping () -> Date = Date.init) {
        self.clock = clock
    }

    static let rotatorSlot = "muehle/hf/rotator"
    static let antCtrlSlot = "muehle/hf/ant-ctrl"
    static let antSwitchSlot = "muehle/hf/ant-switch"

    /// The topics of the TV: the auto-op slot, and the HF rotator and
    /// antenna control for the beam cone of the path map (as the compass of
    /// the hf_console HF page).
    static let topics = ["state", "meta", "status", "beat"].map { "\(autoOpSlot)/\($0)" }
        + ["\(rotatorSlot)/state", "\(rotatorSlot)/status", "\(antCtrlSlot)/state", "\(antSwitchSlot)/state"]

    // --- Link --------------------------------------------------------------------

    func connected() {
        linkUp = true
        linkReason = ""
        // The broker sends the retained /state again: nothing is fresh until
        // a new message arrives on this connection.
        freshAt = nil
        lastSeq = nil
        beat = nil
    }

    func disconnected(_ reason: String) {
        linkUp = false
        linkReason = reason
    }

    // --- Messages ----------------------------------------------------------------

    func apply(topic: String, payload: Data, retained: Bool) {
        switch topic {
        case "\(Self.rotatorSlot)/state":
            rotatorAz = jsonObject(payload).flatMap { jDouble($0["az"]) }
            return
        case "\(Self.rotatorSlot)/status":
            let s = String(decoding: payload, as: UTF8.self).trimmingCharacters(in: .whitespacesAndNewlines)
            rotatorStatus = s.isEmpty ? nil : s
            return
        case "\(Self.antCtrlSlot)/state":
            antDirection = jsonObject(payload).flatMap { jStr($0["direction"]) }
            return
        case "\(Self.antSwitchSlot)/state":
            antSelected = jsonObject(payload).flatMap { jStr($0["selected"]) }
            return
        default:
            break
        }
        guard topic.hasPrefix(autoOpSlot + "/") else { return }
        let plane = String(topic.dropFirst(autoOpSlot.count + 1))
        if payload.isEmpty {
            // An empty retained payload clears the plane.
            switch plane {
            case "state": view = nil
            case "meta": meta = nil
            case "status": setStatus(nil)
            default: break
            }
            return
        }
        switch plane {
        case "status":
            let s = String(decoding: payload, as: UTF8.self).trimmingCharacters(in: .whitespacesAndNewlines)
            setStatus(s.isEmpty ? nil : s)
        case "meta":
            if let o = jsonObject(payload) { meta = AutoOpMeta(o) } else { malformedPayloads += 1 }
        case "beat":
            guard let o = jsonObject(payload) else { malformedPayloads += 1; return }
            beat = AutoOpBeat(o)
            freshAt = clock()
        case "state":
            // A malformed document proves no fresh view: keep the last good one.
            guard let o = jsonObject(payload), let parsed = AutoOpView.fromState(o) else {
                malformedPayloads += 1
                return
            }
            view = parsed
            rate.add(parsed)
            if let seq = parsed.seq {
                if !retained && seq != lastSeq { freshAt = clock() }
                lastSeq = seq
            }
            onView?(parsed)
        default:
            break
        }
    }

    private func setStatus(_ s: String?) {
        if s != status { statusChangedAt = clock() }
        status = s
    }

    // --- Freshness ---------------------------------------------------------------

    func live(at now: Date) -> AutoLive {
        guard let view else { return AutoLive(data: .none) }
        let age = freshAt.map { max(0, now.timeIntervalSince($0)) }
        let data: AutoData
        if let age {
            let state = view.session?.state
            let limit = (state == "running" || state == "connecting") ? autoStaleRunning : autoStaleIdle
            data = (!linkUp || age >= limit) ? .stale : .fresh
        } else {
            data = .retained
        }
        // The newer of the /state and the last /beat, by the time of the view.
        var baseNow = view.nowMs
        var baseOffset = view.station?.slotOffsetMs
        if let b = beat, let bn = b.nowMs, baseNow == nil || bn >= baseNow! {
            baseNow = bn
            baseOffset = b.slotOffsetMs ?? baseOffset
        }
        let elapsed = data == .fresh ? Int((age ?? 0) * 1000) : 0
        let period = view.station?.periodMs
        var offset: Int?
        if let baseOffset, let period, period > 0 {
            offset = (baseOffset + elapsed) % period
        }
        return AutoLive(data: data, age: age, ts: view.ts, nowMs: baseNow.map { $0 + elapsed },
                        slotOffsetMs: offset, periodMs: period)
    }

    /// The input faults to show now: none while the link is down or 75auto
    /// is not online, because the retained document is then old.
    var inputFaultsNow: [String] {
        guard linkUp, status == "online" else { return [] }
        return autoInputFaults(view)
    }
}
