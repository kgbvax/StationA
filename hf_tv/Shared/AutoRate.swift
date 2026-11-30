// The QSO rate of the 75AUTO page, ported from hf_console
// (`lib/store/auto_rate.dart`, `rateText` in `lib/ui/auto/auto_readouts.dart`):
// logged QSOs per hour, as a moving average over the last [autoRateWindowMs]
// on the band of that time.
//
// The /state of 75auto has only the newest 12 lines of its action log, so the
// TV keeps its own history: each view adds its logged QSOs (action
// `log-qso`, keyed by time, call and band) and the band of the station at
// `now_ms`. The history starts when the TV sees the first view, and again
// after a gap in the views, so after a start, a reload or a lost link it
// covers less than the window.
//
// All times are on the clock of bwpc (`now_ms`, `time_ms`), never on the
// local clock.
import Foundation

/// The time of the moving average.
let autoRateWindowMs = 30 * 60_000
/// The time that the rate graph shows.
let autoRateSpanMs = 60 * 60_000
/// The time on a band before the rate of the band shows. A shorter time
/// gives a value from too few QSOs (one QSO in 2 minutes is 30/h).
let autoRateMinTimeMs = 5 * 60_000
/// The longest gap between two views that keeps the history.
private let maxGapMs = 2 * 60_000
/// How long the history keeps a QSO or a band change.
private let keepMs = 120 * 60_000

/// One logged QSO.
struct AutoRateQso: Equatable {
    var timeMs: Int
    var call: String
    var band: String
}

/// The band of the station from [startMs].
struct AutoRateBandSpan: Equatable {
    var startMs: Int
    var band: String
}

/// One point of the rate graph.
struct AutoRatePoint: Equatable {
    var timeMs: Int
    var band: String
    /// QSOs per hour.
    var rate: Double
}

/// The rate of one band at one time.
struct AutoRateValue: Equatable {
    var band: String
    /// QSOs per hour, or nil while the band has less than
    /// [autoRateMinTimeMs] in the history.
    var rate: Double?
    /// The QSOs that the value counts.
    var qsos: Int
    /// The time that the value covers: the window, or less after a band
    /// change or at the start of the history.
    var coveredMs: Int
}

/// The history of logged QSOs and bands.
struct AutoRateHistory: Equatable {
    private var qsoMap: [String: AutoRateQso] = [:]
    private(set) var bands: [AutoRateBandSpan] = []
    /// The `now_ms` of the last view, or nil.
    private(set) var nowMs: Int?

    init() {}

    /// The logged QSOs, oldest first.
    var qsos: [AutoRateQso] { qsoMap.values.sorted { $0.timeMs < $1.timeMs } }

    /// Adds a view. A replay adds nothing. The history starts again (clear,
    /// then seed from the log of this view) when the view goes back in time
    /// by more than a minute (a clock step on bwpc), or after a gap of more
    /// than 2 minutes: 75auto sends /state at least every 30 s, so a longer
    /// gap means the TV missed views, and with them maybe QSOs.
    mutating func add(_ view: AutoOpView) {
        if view.session?.source == "replay" { return }
        guard let now = view.nowMs, now > 0 else { return }
        if let prev = nowMs, now < prev - 60_000 || now - prev > maxGapMs { clear() }
        if let last = nowMs, now < last { return }
        var lines = view.log ?? []
        if let c = view.current { lines.append(c) }
        let band = view.station?.band ?? ""
        if bands.isEmpty, !band.isEmpty {
            bands.append(AutoRateBandSpan(startMs: seedStart(lines, band: band, now: now), band: band))
        } else if !band.isEmpty, bands.last?.band != band {
            bands.append(AutoRateBandSpan(startMs: now, band: band))
        }
        for l in lines where isLogged(l) {
            let t = l.timeMs!
            let call = l.call ?? ""
            let b = l.band ?? ""
            qsoMap["\(t)|\(call)|\(b)"] = AutoRateQso(timeMs: t, call: call, band: b)
        }
        nowMs = now
        prune(now)
    }

    mutating func clear() {
        qsoMap.removeAll()
        bands.removeAll()
        nowMs = nil
    }

    /// The first band span starts at the oldest line of the log that is on
    /// [band], when no newer line is on another band: 75auto was on the band
    /// at least since then. It starts no earlier than the window.
    private func seedStart(_ lines: [AutoOpLogLine], band: String, now: Int) -> Int {
        let sorted = lines.filter { $0.timeMs != nil && !($0.band ?? "").isEmpty }
            .sorted { $0.timeMs! > $1.timeMs! }
        var start = now
        for l in sorted {
            if l.band != band { break }
            if l.timeMs! < start { start = l.timeMs! }
        }
        return max(start, now - autoRateWindowMs)
    }

    private mutating func prune(_ now: Int) {
        let cut = now - keepMs
        qsoMap = qsoMap.filter { $0.value.timeMs >= cut }
        // Keep the newest span that starts before the cut: it gives the band
        // at the cut.
        while bands.count > 1, bands[1].startMs <= cut {
            bands.removeFirst()
        }
    }

    /// The band span that holds [t], or nil before the history.
    private func spanAt(_ t: Int) -> AutoRateBandSpan? {
        var span: AutoRateBandSpan?
        for s in bands {
            if s.startMs > t { break }
            span = s
        }
        return span
    }

    /// The band at [t], or nil before the history.
    func bandAt(_ t: Int) -> String? { spanAt(t)?.band }

    /// The rate of the band at [t]: the QSOs on that band in the window
    /// before [t], per hour of the time on the band in that window.
    func rateAt(_ t: Int) -> AutoRateValue? {
        guard let span = spanAt(t) else { return nil }
        let from = max(span.startMs, t - autoRateWindowMs)
        let covered = t - from
        let n = qsoMap.values.filter { $0.band == span.band && $0.timeMs > from && $0.timeMs <= t }.count
        if covered < autoRateMinTimeMs {
            return AutoRateValue(band: span.band, rate: nil, qsos: n, coveredMs: covered)
        }
        return AutoRateValue(band: span.band, rate: Double(n) * 3_600_000 / Double(covered), qsos: n, coveredMs: covered)
    }

    /// The graph: one point each minute over [autoRateSpanMs] up to [now],
    /// for the times that have a rate.
    func points(_ now: Int) -> [AutoRatePoint] {
        var out: [AutoRatePoint] = []
        var t = now - autoRateSpanMs
        while t <= now {
            if let v = rateAt(t), let r = v.rate { out.append(AutoRatePoint(timeMs: t, band: v.band, rate: r)) }
            t += 60_000
        }
        return out
    }

    /// The QSOs of the graph: those in the [autoRateSpanMs] up to [now].
    func qsos(graphAt now: Int) -> [AutoRateQso] {
        qsos.filter { $0.timeMs > now - autoRateSpanMs && $0.timeMs <= now }
    }
}

private func isLogged(_ l: AutoOpLogLine) -> Bool {
    (l.action == "log-qso" || l.action == "logged")
        && l.result != "refused" && l.result != "failed"
        && (l.timeMs ?? 0) > 0
}

/// The text of the RATE box for [v]: the value and the small text after it.
/// No value: "?" without a band, "–" while the band has less than
/// [autoRateMinTimeMs].
func rateText(_ v: AutoRateValue?) -> (String, String) {
    guard let v else { return ("?", "no data yet") }
    let minutes = v.coveredMs >= autoRateWindowMs ? autoRateWindowMs / 60_000 : v.coveredMs / 60_000
    let sub = "/h · \(v.band) · \(minutes) min"
    guard let r = v.rate else { return ("–", sub) }
    return ("\(Int(r.rounded()))", sub)
}

/// The top of the graph scale: at least 30/h, else the peak, up to the
/// next 10.
func rateScaleTop(_ points: [AutoRatePoint]) -> Double {
    let peak = points.map(\.rate).max() ?? 0
    return peak <= 30 ? 30 : (peak / 10).rounded(.up) * 10
}
