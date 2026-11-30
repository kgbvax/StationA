// Mirrors `hf_console/test/store/auto_rate_test.dart`.
import XCTest
@testable import HFTVCore

private let t0 = 1_795_700_000_000
private let min = 60_000

private func qso(_ t: Int, _ call: String, _ band: String, action: String = "log-qso", result: String = "logged") -> JSONObject {
    ["id": t / 1000, "time_ms": t, "rule": "", "action": action, "call": call, "band": band,
     "result": result, "cause": "", "gate_reason": "", "reason": ""]
}

private func view(_ now: Int, _ band: String, _ log: [JSONObject], source: String = "live") -> AutoOpView {
    AutoOpView.fromState([
        "now_ms": now,
        "session": ["state": "running", "source": source],
        "station": ["band": band],
        "log": log,
    ])!
}

private func with(_ o: JSONObject, _ changes: JSONObject) -> JSONObject {
    o.merging(changes) { _, new in new }
}

final class AutoRateTests: XCTestCase {
    func testRateCountsQsosOnBandInWindowPerHour() {
        var h = AutoRateHistory()
        h.add(view(t0, "20m", []))
        // 6 QSOs in 30 minutes on 20m: 12 per hour.
        for i in 1...30 {
            let now = t0 + i * min
            h.add(view(now, "20m", i % 5 == 0 ? [qso(now - 1000, "K\(i)", "20m")] : []))
        }
        let v = h.rateAt(t0 + 30 * min)!
        XCTAssertEqual(v.band, "20m")
        XCTAssertEqual(v.qsos, 6)
        XCTAssertEqual(v.coveredMs, autoRateWindowMs)
        XCTAssertEqual(v.rate!, 12, accuracy: 0.01)
    }

    func testQsoSeenInManyViewsCountsOnce() {
        var h = AutoRateHistory()
        let q = qso(t0 - 5 * min, "JA1ABC", "20m")
        for i in 0..<10 {
            h.add(view(t0 + i * 15000, "20m", [q]))
        }
        XCTAssertEqual(h.qsos.count, 1)
    }

    func testAfterBandChangeRateIsOfNewBandFromChange() {
        var h = AutoRateHistory()
        // One view each minute: 20m to minute 20, then 15m.
        var log = [qso(t0 + 10 * min, "A1", "20m"), qso(t0 + 19 * min, "A2", "20m")]
        for m in 0...31 {
            let now = t0 + m * min
            if m == 31 { log.append(qso(t0 + 30 * min, "B1", "15m")) }
            h.add(view(now, m <= 20 ? "20m" : "15m", log.filter { ($0["time_ms"] as! Int) <= now }))
            if m == 24 {
                // Less than the least time on 15m: no value yet.
                let early = h.rateAt(now)!
                XCTAssertEqual(early.band, "15m")
                XCTAssertNil(early.rate)
            }
        }
        let v = h.rateAt(t0 + 31 * min)!
        XCTAssertEqual(v.band, "15m")
        XCTAssertEqual(v.qsos, 1)
        XCTAssertEqual(v.coveredMs, 10 * min)
        XCTAssertEqual(v.rate!, 6, accuracy: 0.01)
    }

    func testFirstViewSeedsBandTimeFromLogLinesOnBand() {
        var h = AutoRateHistory()
        h.add(view(t0, "20m", [
            qso(t0 - 20 * min, "X", "40m"),
            with(qso(t0 - 15 * min, "", "20m"), ["action": "qsy", "result": "took-effect"]),
            qso(t0 - 5 * min, "Y", "20m"),
        ]))
        let v = h.rateAt(t0)!
        XCTAssertEqual(v.coveredMs, 15 * min)
        XCTAssertEqual(v.qsos, 1)
    }

    func testRefusedLinesAndOtherActionsAreNoQsos() {
        var h = AutoRateHistory()
        h.add(view(t0, "20m", [
            qso(t0 - min, "A", "20m", result: "refused"),
            qso(t0 - min, "B", "20m", action: "call-station", result: "took-effect"),
            qso(t0 - min, "C", "20m", action: "logged", result: "took-effect"),
        ]))
        XCTAssertEqual(h.qsos.map(\.call), ["C"])
    }

    func testReplayAddsNothingAndStepBackClears() {
        var h = AutoRateHistory()
        h.add(view(t0, "20m", [qso(t0 - min, "A", "20m")], source: "replay"))
        XCTAssertNil(h.nowMs)
        h.add(view(t0, "20m", [qso(t0 - min, "A", "20m")]))
        XCTAssertEqual(h.qsos.count, 1)
        h.add(view(t0 - 10 * min, "40m", []))
        XCTAssertTrue(h.qsos.isEmpty)
        XCTAssertEqual(h.bandAt(t0 - 10 * min), "40m")
    }

    func testGapOfMoreThanTwoMinutesStartsHistoryAgain() {
        var h = AutoRateHistory()
        h.add(view(t0, "20m", [qso(t0 - min, "A", "20m")]))
        h.add(view(t0 + min, "20m", []))
        // 10 minutes without a view, then a view on 40m with one QSO on 40m.
        h.add(view(t0 + 11 * min, "40m", [
            with(qso(t0 + 3 * min, "", "40m"), ["action": "qsy", "result": "took-effect"]),
            qso(t0 + 8 * min, "B", "40m"),
        ]))
        XCTAssertEqual(h.qsos.map(\.call), ["B"])
        let v = h.rateAt(t0 + 11 * min)!
        XCTAssertEqual(v.band, "40m")
        XCTAssertEqual(v.coveredMs, 8 * min)
        XCTAssertEqual(v.qsos, 1)
    }

    func testGraphHasOnePointEachMinuteWithRateInBandOfItsTime() {
        var h = AutoRateHistory()
        h.add(view(t0, "20m", []))
        for i in 1...20 {
            h.add(view(t0 + i * min, i <= 10 ? "20m" : "17m", []))
        }
        let pts = h.points(t0 + 20 * min)
        // 20m from minute 5 to 10, 17m from minute 16 (5 minutes after 11).
        XCTAssertEqual(pts.first?.timeMs, t0 + 5 * min)
        XCTAssertEqual(pts.first?.band, "20m")
        XCTAssertEqual(pts.last?.band, "17m")
        XCTAssertEqual(pts.first { $0.band == "17m" }?.timeMs, t0 + 16 * min)
    }

    func testRateText() {
        XCTAssertTrue(rateText(nil) == ("?", "no data yet"))
        XCTAssertTrue(rateText(AutoRateValue(band: "15m", rate: nil, qsos: 0, coveredMs: 3 * min)) == ("–", "/h · 15m · 3 min"))
        XCTAssertTrue(rateText(AutoRateValue(band: "20m", rate: 12.4, qsos: 6, coveredMs: 30 * min)) == ("12", "/h · 20m · 30 min"))
    }

    func testScaleTop() {
        XCTAssertEqual(rateScaleTop([]), 30)
        XCTAssertEqual(rateScaleTop([AutoRatePoint(timeMs: 0, band: "20m", rate: 30)]), 30)
        XCTAssertEqual(rateScaleTop([AutoRatePoint(timeMs: 0, band: "20m", rate: 41)]), 50)
    }

    @MainActor
    func testStoreFeedsHistoryFromState() {
        let store = AutoOpStore()
        let s = #"{"seq":1,"now_ms":\#(t0),"session":{"state":"running"},"station":{"band":"20m"},"log":[{"time_ms":\#(t0 - min),"action":"log-qso","call":"A","band":"20m","result":"logged"}]}"#
        store.apply(topic: "\(autoOpSlot)/state", payload: Data(s.utf8), retained: false)
        XCTAssertEqual(store.rate.nowMs, t0)
        XCTAssertEqual(store.rate.qsos.map(\.call), ["A"])
    }
}
