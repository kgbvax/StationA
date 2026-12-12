import XCTest
@testable import HFTVCore

private func view(_ s: String) -> AutoOpView { AutoOpView.fromState(jsonObject(Data(s.utf8))!)! }

final class AutoTextTests: XCTestCase {
    func testFormats() {
        XCTAssertEqual(dialText(14_074_000), "14.074 000")
        XCTAssertEqual(dialText(7_074_500), "7.074 500")
        XCTAssertEqual(ageText(0.4), "0.4 s")
        XCTAssertEqual(ageText(12.7), "12 s")
        XCTAssertEqual(ageText(200), "3 min")
        XCTAssertEqual(snrText(-5), "-05")
        XCTAssertEqual(snrText(12), "+12")
        XCTAssertEqual(utcHms(1_795_703_561_000), "14:32:41")
        XCTAssertEqual(tsHms("2026-11-26T14:32:41Z"), "14:32:41")
    }

    func testWords() {
        XCTAssertEqual(autoVerb("call-station"), "CALL")
        XCTAssertEqual(autoVerb("change-band"), "QSY")
        XCTAssertEqual(autoVerb("odd-thing"), "ODD THING")
        XCTAssertEqual(autoOutcome("took-effect"), "OK")
        XCTAssertNil(autoOutcome("logged"))
        XCTAssertEqual(autoOutcome("refused"), "REFUSED")
    }

    func testModePill() {
        let v = view(#"{"session":{"mode":"auto"},"presence_end_ms":100000}"#)
        XCTAssertEqual(modePill(v, AutoLive(data: .fresh, nowMs: 30_500)).text, "AUTO · PRESENCE 01:10")
        XCTAssertEqual(modePill(v, AutoLive(data: .stale, nowMs: 30_500)).tone, .faint)
        XCTAssertEqual(modePill(v, AutoLive(data: .fresh, nowMs: 100_000)).text, "AUTO · PRESENCE 00:00 · HALT ARMED")
        XCTAssertEqual(modePill(view(#"{"session":{}}"#), AutoLive(data: .fresh)).text, "MODE ?")
    }

    func testNextAction() {
        let latched = view(#"{"latched":true,"stop_reason":"operator"}"#)
        XCTAssertEqual(nextActionText(latched).what, "LATCHED · resume at the station")
        let pending = view(#"{"station":{"dx_call":"VK9XQ","dx_entity":"Christmas Island"},"pending":{"action":"call-station","call":"VK9XQ","band":"20m","reason":"dxcc","rule":"call-needed"}}"#)
        XCTAssertEqual(nextActionText(pending).what, "CALL VK9XQ · Christmas Island · 20m")
        XCTAssertEqual(nextActionText(pending).why, "dxcc · rule call-needed")
        let idle = view(#"{"idle":{"blocks":[{"call":"K1ABC","why":"worked"},{"call":"X"}],"more_blocks":2},"hint":"quiet"}"#)
        XCTAssertEqual(nextActionText(idle).what, "no proposal")
        XCTAssertEqual(nextActionText(idle).why, "K1ABC: worked (+3 more) · quiet")
        let finished = view(#"{"station":{"dx_call":""},"current":{"action":"call-station","call":"K1ABC","result":"took-effect"}}"#)
        XCTAssertEqual(nextActionText(finished).what, "no proposal")
    }

    func testActionLog() {
        let v = view(#"{"station":{"band":"20m","band_change":{"target":"17m","result":"sent"}},"log":[{"time_ms":1795703561000,"action":"call-station","call":"VK9XQ","band":"20m","result":"refused","gate_reason":"antenna"},{"time_ms":1795703535000,"action":"send-cq","result":"took-effect"}]}"#)
        let e = actionLogEntries(v)
        XCTAssertEqual(e.map(\.text), ["QSY 20m→17m SENT", "14:32 CALL VK9XQ 20m REFUSED (antenna)", "14:32 CQ OK"])
        XCTAssertEqual(e.map(\.tone), [.amber, .amber, .txt])
    }

    func testBandRows() {
        let v = view(#"{"station":{"band":"20m","band_change":{"target":"40m"}},"bands":[{"band":"40m","value":10},{"band":"20m","value":10},{"band":"17m","value":12}]}"#)
        let rows = bandRows(v, metaBands: nil)
        XCTAssertEqual(rows.map(\.band), ["160m", "80m", "40m", "30m", "20m", "17m", "15m", "12m", "10m"])
        let state = Dictionary(uniqueKeysWithValues: rows.map { ($0.band, $0.state) })
        XCTAssertEqual(state["20m"], .current)
        XCTAssertEqual(state["40m"], .pending)
        XCTAssertEqual(state["17m"], .better)
        XCTAssertEqual(state["80m"], .off)
        let beams = view(#"{"station":{"band":"20m"},"bands":[{"band":"20m","value":10,"beam":"WSW"},{"band":"40m","value":5,"beam":""}]}"#)
        let beamRows = bandRows(beams, metaBands: nil)
        XCTAssertEqual(beamRows.first { $0.band == "20m" }?.beam, "WSW")
        XCTAssertNil(beamRows.first { $0.band == "40m" }?.beam)
        XCTAssertNil(beamRows.first { $0.band == "80m" }?.beam)
        let empty = view(#"{"station":{"band":"10m"},"bands":[{"band":"160m","value":null},{"band":"10m","value":719}]}"#)
        XCTAssertEqual(bandRows(empty, metaBands: nil).first { $0.band == "160m" }?.state, .empty)
        XCTAssertEqual(rows.first { $0.band == "17m" }?.label, "17")
        let asked = bandRows(v, metaBands: nil, requested: "17m")
        XCTAssertEqual(asked.first { $0.band == "17m" }?.state, .pending)
        XCTAssertEqual(asked.first { $0.band == "20m" }?.state, .current)
        XCTAssertEqual(bandRows(nil, metaBands: nil), [])
        XCTAssertEqual(bandRows(nil, metaBands: ["6m"]).first?.band, "160m")
        XCTAssertFalse(isBetterBand(11, 10))
        XCTAssertTrue(isBetterBand(12, 10))
    }

    func testDecodeGroups() {
        let v = view(#"{"decodes":[{"period_start_ms":2000,"df":1540,"text":"near"},{"period_start_ms":1000,"df":900,"text":"me","to_me":true}]}"#)
        let g = decodeGroups(v)
        XCTAssertEqual(g.map(\.periodStartMs), [2000, 1000])
        XCTAssertEqual(g.map(\.old), [false, true])
    }

    func testDecodeStyle() {
        let target = decodeStyle(AutoOpDecode(call: "VK9XQ", needed: true), dxCall: "VK9XQ", old: false)
        XCTAssertEqual(target.tone, .accent)
        XCTAssertEqual(target.tags.map(\.0), ["TGT", "NEW"])
        let me = decodeStyle(AutoOpDecode(call: "VK9XQ", toMe: true), dxCall: "VK9XQ", old: false, toMeTagOnly: true)
        XCTAssertEqual(me.tone, .red)
        XCTAssertEqual(me.fill, .toMe)
        XCTAssertTrue(me.tags.isEmpty)
        XCTAssertEqual(decodeStyle(AutoOpDecode(cq: true), dxCall: nil, old: true).tone, .faint)
    }

    func testErrorLine() {
        XCTAssertNil(errorLineText(error: "", faults: []))
        XCTAssertEqual(errorLineText(error: "boom", faults: ["RIG fault"]), "75AUTO ERROR · boom · INPUT FAULT · RIG fault")
    }
}

final class StageChipTests: XCTestCase {
    private func states(_ stage: String?, _ from: String?, call: String? = "VK9XQ") -> [StageChipState] {
        stageChips(stage: stage, from: from, call: call).map(\.state)
    }

    private func arrows(_ stage: String?, _ from: String?) -> [String?] {
        stageChips(stage: stage, from: from, call: "VK9XQ").map(\.arrow)
    }

    func testOursCurrentWithEarlierDone() {
        XCTAssertEqual(states("R+RPT", "me"), [.done, .done, .current, .dark, .dark])
        XCTAssertEqual(arrows("R+RPT", "me"), [nil, nil, "→", nil, nil])
    }

    func testDXReportShowsLeftArrow() {
        XCTAssertEqual(states("RPT", "dx"), [.done, .current, .dark, .dark, .dark])
        XCTAssertEqual(arrows("RPT", "dx"), [nil, "←", nil, nil, nil])
    }

    /// After our R+RPT, the DX repeats its report: R+RPT is dark again.
    func testStepBackDarkensLaterChips() {
        XCTAssertEqual(states("RPT", "dx")[2], .dark)
    }

    func testNextOutlinesCall() {
        XCTAssertEqual(states("NEXT", nil), [.next, .dark, .dark, .dark, .dark])
        XCTAssertEqual(arrows("NEXT", nil), [nil, nil, nil, nil, nil])
    }

    func testLogIsCurrentWithoutArrow() {
        XCTAssertEqual(states("LOG", nil), [.done, .done, .done, .done, .current])
        XCTAssertNil(arrows("LOG", "me").last!)
    }

    func testMissingSenderGivesNoArrow() {
        XCTAssertEqual(arrows("CALL", nil), [nil, nil, nil, nil, nil])
        XCTAssertEqual(states("CALL", nil).first, .current)
    }

    func testNoCallOrNoStageLightsNothing() {
        XCTAssertEqual(states("RPT", "dx", call: nil), Array(repeating: .dark, count: 5))
        XCTAssertEqual(states("RPT", "dx", call: ""), Array(repeating: .dark, count: 5))
        XCTAssertEqual(states("NEXT", nil, call: ""), Array(repeating: .dark, count: 5))
        XCTAssertEqual(states(nil, nil), Array(repeating: .dark, count: 5))
        XCTAssertEqual(states("XYZ", "me"), Array(repeating: .dark, count: 5))
    }

    func testBeamCones() {
        XCTAssertEqual(beamCones(az: 90, direction: "forward", band: "20m", rotatorOnline: true),
                       [BeamCone(center: 90, half: 30, reverse: false)])
        XCTAssertEqual(beamCones(az: 270, direction: "reverse", band: "6m", rotatorOnline: true),
                       [BeamCone(center: 90, half: 30, reverse: true)])
        XCTAssertEqual(beamCones(az: 10, direction: "bidirectional", band: "15m", rotatorOnline: true),
                       [BeamCone(center: 10, half: 45, reverse: false), BeamCone(center: 190, half: 45, reverse: true)])
        // No direction counts as forward.
        XCTAssertEqual(beamCones(az: 0, direction: nil, band: "10m", rotatorOnline: true).first?.half, 30)
        // Off the beam bands, offline, or without an azimuth: no cone.
        XCTAssertEqual(beamCones(az: 90, direction: "forward", band: "40m", rotatorOnline: true), [])
        XCTAssertEqual(beamCones(az: 90, direction: "forward", band: nil, rotatorOnline: true), [])
        XCTAssertEqual(beamCones(az: 90, direction: "forward", band: "20m", rotatorOnline: false), [])
        XCTAssertEqual(beamCones(az: nil, direction: "forward", band: "20m", rotatorOnline: true), [])
    }

    func testConeGeometry() {
        // Due east from the equator along the equator.
        let e = geoDestination(lat: 0, lon: 0, bearing: 90, km: 6371.0 * Double.pi / 2)
        XCTAssertEqual(e.lat, 0, accuracy: 1e-6)
        XCTAssertEqual(e.lon, 90, accuracy: 1e-6)
        XCTAssertEqual(geoDistanceKm(0, 0, 0, 90), 6371.0 * Double.pi / 2, accuracy: 1e-3)
        let poly = conePolygon(lat: 50, lon: 8, cone: BeamCone(center: 0, half: 30, reverse: false), km: 1000)
        XCTAssertEqual(poly.first?.lat, 50)
        // The apex, 9 points out along the left edge, 21 arc points (20 steps
        // of 3°), and 9 points back along the right edge.
        XCTAssertEqual(poly.count, 40)
        for p in poly[10...30] { XCTAssertEqual(geoDistanceKm(50, 8, p.lat, p.lon), 1000, accuracy: 1e-6) }
        XCTAssertEqual(geoDistanceKm(50, 8, poly[1].lat, poly[1].lon), 100, accuracy: 1e-6)
    }

    func testBusyText() {
        func st(_ json: String) -> AutoOpStation {
            let v = AutoOpView.fromState(jsonObject(Data(#"{"station":{"tx_df":1500,"congestion":\#(json)}}"#.utf8))!)!
            return v.station!
        }
        XCTAssertEqual(busyText(nil).value, "?")
        XCTAssertEqual(busyText(st("[]")).sub, "no data")
        let none = st(#"[{"periods":"even","next":true,"received_periods":0,"weight_pct":0,"occupied_pct":0}]"#)
        XCTAssertEqual(busyText(none).value, "–")
        let ok = st(#"[{"periods":"even","next":true,"received_periods":4,"weight_pct":80,"occupied_pct":31,"tx_cost_pct":60,"best_hz":900,"best_cost_pct":5},{"periods":"odd","next":false,"occupied_pct":10}]"#)
        let t = busyText(ok)
        XCTAssertEqual(t.value, "31%")
        XCTAssertEqual(t.sub, "TX 60% → 900")
        XCTAssertTrue(t.warn)
        let low = st(#"[{"next":true,"received_periods":4,"weight_pct":80,"occupied_pct":31,"tx_cost_pct":10,"best_hz":1500}]"#)
        XCTAssertEqual(busyText(low).sub, "TX 10%")
        XCTAssertFalse(busyText(low).warn)
    }

    func testBeamConesHiddenForOtherAntenna() {
        XCTAssertEqual(beamCones(az: 90, direction: "forward", band: "20m", rotatorOnline: true, antenna: "port1"), [])
        XCTAssertEqual(beamCones(az: 90, direction: "forward", band: "20m", rotatorOnline: true, antenna: "port4").count, 1)
        XCTAssertEqual(beamCones(az: 90, direction: "forward", band: "20m", rotatorOnline: true, antenna: nil).count, 1)
    }
}
