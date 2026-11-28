import XCTest
@testable import HFTVCore

private func obj(_ s: String) -> JSONObject { jsonObject(Data(s.utf8))! }

/// The example document of the contract, §5.3.
let sampleState = """
{"ts":"2026-11-26T14:32:41Z","seq":1234,"now_ms":1795703561000,
 "session":{"state":"running","rule_set":"everyday.gess","level":"normal","mode":"auto","source":"live"},
 "start":{"rule_sets":["everyday.gess","hunt.gess"],"last":{"rule_set":"everyday.gess","mode":"auto"}},
 "station":{"band":"20m","dial_hz":14074000,"mode":"FT8","dx_call":"VK9XQ","dx_entity":"Christmas Island",
  "tx_df":1487,"rx_df":1502,"tx_enabled":true,"transmitting":false,"period_ms":15000,"slot_offset_ms":6100,
  "band_change":null,"decode_count":23,"last_decode_end_ms":1795703550000,"qso_stage":"R+RPT","try_count":0,
  "repeat_count":1,"target_choice":"follow"},
 "presence_end_ms":1795707161000,"pending":null,
 "current":{"id":41,"time_ms":1795703535000,"rule":"call-needed","action":"call-station","call":"VK9XQ",
  "band":"20m","result":"took-effect","cause":"","gate_reason":"","reason":"dxcc VK9"},
 "idle":null,"hint":"","arm":{"source":"","until_ms":0},"latched":false,"stop_unconfirmed":false,
 "stop_reason":"","cycle_error":"",
 "decodes":[{"period_start_ms":1795703535000,"df":1502,"snr":-14,"text":"DL2XYZ VK9XQ -11","call":"VK9XQ",
  "needed":true,"to_me":true,"latest":true}],
 "tx_lines":[{"period_start_ms":1795703520000,"band":"20m","df":1487,"text":"VK9XQ DL2XYZ R-09"}],
 "bands":[{"band":"40m","dial_hz":7074000,"seen":true,"count":12,"period_start_ms":1795702000000}],
 "log":[],"health":[{"interface":"digimode","name":"WSJT-X","fresh":true,"reason":""}],
 "rig":{"present":true,"ok":true,"name":"rigctld","reason":""},"clock_failing":false,
 "remote":{"commands":"operate","last_cmd":null},"error":"","station_hold":true,"hold_until":"2026-11-26T14:42:41Z"}
"""

final class AutoOpTests: XCTestCase {
    func testSampleParses() throws {
        let v = try XCTUnwrap(AutoOpView.fromState(obj(sampleState)))
        XCTAssertEqual(v.seq, 1234)
        XCTAssertEqual(v.nowMs, 1_795_703_561_000)
        XCTAssertEqual(v.session?.mode, "auto")
        XCTAssertEqual(v.station?.dialHz, 14_074_000)
        XCTAssertEqual(v.station?.transmitting, false)
        XCTAssertNil(v.station?.bandChange)
        XCTAssertEqual(v.station?.qsoStage, "R+RPT")
        XCTAssertNil(v.pending)
        XCTAssertEqual(v.current?.reason, "dxcc VK9")
        let d = try XCTUnwrap(v.decodes?.first)
        XCTAssertTrue(d.needed && d.toMe && d.latest)
        XCTAssertFalse(d.cq)
        XCTAssertEqual(d.snr, -14)
        XCTAssertEqual(v.bands?.first?.value, nil)
        XCTAssertEqual(v.rig?.name, "rigctld")
    }

    func testWrongTypesGiveNil() throws {
        let v = try XCTUnwrap(AutoOpView.fromState(obj("""
        {"seq":"7","now_ms":1.5,"latched":1,"station":{"transmitting":"yes","dial_hz":true,"band":20,"tx_df":1487.0}}
        """)))
        XCTAssertNil(v.seq)
        XCTAssertNil(v.nowMs)
        XCTAssertNil(v.latched)
        XCTAssertNil(v.station?.transmitting)
        XCTAssertNil(v.station?.dialHz)
        XCTAssertNil(v.station?.band)
        XCTAssertEqual(v.station?.txDf, 1487)
    }

    func testMalformedStructure() {
        XCTAssertNil(AutoOpView.fromState(obj(#"{"station":[]}"#)))
        XCTAssertNil(AutoOpView.fromState(obj(#"{"decodes":{}}"#)))
        XCTAssertNil(AutoOpView.fromState(obj(#"{"decodes":[1]}"#)))
        XCTAssertNil(AutoOpView.fromState(obj(#"{"start":{"rule_sets":[1]}}"#)))
        XCTAssertNil(AutoOpView.fromState(obj(#"{"idle":{"blocks":"x"}}"#)))
        XCTAssertNotNil(AutoOpView.fromState(obj(#"{"station":null,"decodes":null}"#)))
    }

    func testMetaBands() {
        let m = AutoOpMeta(obj(#"{"host":"bwpc","capabilities":{"bands":["40m","20m"]}}"#))
        XCTAssertEqual(m.host, "bwpc")
        XCTAssertEqual(m.bands, ["40m", "20m"])
        XCTAssertNil(AutoOpMeta(obj(#"{"capabilities":{"bands":["40m",1]}}"#)).bands)
    }
}

final class AutoOpPathTests: XCTestCase {
    private func station(_ json: String) -> AutoOpStation? {
        AutoOpView.fromState(jsonObject(Data(json.utf8))!)?.station
    }

    func testPathParse() {
        let st = station(#"{"station":{"dx_km":11234,"path":{"de_lat":52.188,"de_lon":7.875,"dx_lat":-10.4,"dx_lon":105.7}}}"#)
        XCTAssertEqual(st?.path, AutoOpPath(deLat: 52.188, deLon: 7.875, dxLat: -10.4, dxLon: 105.7))
        XCTAssertNil(station(#"{"station":{"path":null}}"#)?.path)
        XCTAssertNil(station(#"{"station":{"path":{"de_lat":52,"de_lon":7,"dx_lat":true,"dx_lon":1}}}"#)?.path)
        XCTAssertNil(station(#"{"station":{"path":{"de_lat":95,"de_lon":7,"dx_lat":1,"dx_lon":1}}}"#)?.path)
    }

    func testBearingAndTitle() {
        // Lengerich to Christmas Island: about 98 degrees, east-southeast.
        let p = AutoOpPath(deLat: 52.188, deLon: 7.875, dxLat: -10.4, dxLon: 105.7)
        XCTAssertTrue((90...106).contains(p.bearing), "\(p.bearing)")
        XCTAssertEqual(AutoOpPath(deLat: 0, deLon: 0, dxLat: 10, dxLon: 0).bearing, 0)
        XCTAssertEqual(AutoOpPath(deLat: 0, deLon: 0, dxLat: 0, dxLon: -10).bearing, 270)
        var st = AutoOpStation()
        XCTAssertEqual(pathTitle(st), "Path")
        st.path = p; st.dxKm = 11234
        XCTAssertEqual(pathTitle(st), "Path · \(p.bearing)° · 11234km")
    }
}
