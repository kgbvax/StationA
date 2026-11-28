import XCTest
@testable import HFTVCore

@MainActor
final class AutoOpStoreTests: XCTestCase {
    var now = Date(timeIntervalSince1970: 1_000_000)
    lazy var store = AutoOpStore(clock: { [unowned self] in self.now })

    private func state(_ s: String, retained: Bool = false) {
        store.apply(topic: "\(autoOpSlot)/state", payload: Data(s.utf8), retained: retained)
    }

    private func beat(_ s: String) {
        store.apply(topic: "\(autoOpSlot)/beat", payload: Data(s.utf8), retained: false)
    }

    func testRetainedUntilFreshMessage() {
        store.connected()
        XCTAssertEqual(store.live(at: now).data, .none)
        state(#"{"seq":5,"ts":"2026-11-26T14:32:41Z","session":{"state":"running"}}"#, retained: true)
        XCTAssertEqual(store.live(at: now).data, .retained)
        // The same seq live is no new message.
        state(#"{"seq":5,"session":{"state":"running"}}"#)
        XCTAssertEqual(store.live(at: now).data, .retained)
        state(#"{"seq":6,"session":{"state":"running"}}"#)
        XCTAssertEqual(store.live(at: now).data, .fresh)
    }

    func testStaleLimits() {
        store.connected()
        state(#"{"seq":1,"session":{"state":"running"}}"#)
        XCTAssertEqual(store.live(at: now.addingTimeInterval(5.9)).data, .fresh)
        XCTAssertEqual(store.live(at: now.addingTimeInterval(6)).data, .stale)
        state(#"{"seq":2,"session":{"state":"ended"}}"#)
        XCTAssertEqual(store.live(at: now.addingTimeInterval(24)).data, .fresh)
        XCTAssertEqual(store.live(at: now.addingTimeInterval(25)).data, .stale)
    }

    func testLinkDownIsStaleAndReconnectClearsFreshness() {
        store.connected()
        state(#"{"seq":1,"session":{"state":"running"}}"#)
        store.disconnected("x")
        XCTAssertEqual(store.live(at: now).data, .stale)
        store.connected()
        XCTAssertEqual(store.live(at: now).data, .retained)
        XCTAssertNil(store.beat)
    }

    func testBeatMakesFreshAndMovesTime() {
        store.connected()
        state(#"{"seq":1,"now_ms":100000,"session":{"state":"running"},"station":{"period_ms":15000,"slot_offset_ms":14000}}"#, retained: true)
        beat(#"{"state_seq":1,"now_ms":102000,"slot_offset_ms":14500}"#)
        let l = store.live(at: now.addingTimeInterval(1))
        XCTAssertEqual(l.data, .fresh)
        XCTAssertEqual(l.nowMs, 103_000)
        XCTAssertEqual(l.slotOffsetMs, 500) // wraps at the period
    }

    func testMalformedKeepsLastView() {
        store.connected()
        state(#"{"seq":1,"station":{"band":"20m"}}"#)
        state(#"{"seq":2,"station":[]}"#)
        XCTAssertEqual(store.view?.station?.band, "20m")
        XCTAssertEqual(store.malformedPayloads, 1)
        state("not json")
        XCTAssertEqual(store.malformedPayloads, 2)
    }

    func testEmptyPayloadClears() {
        state(#"{"seq":1}"#)
        store.apply(topic: "\(autoOpSlot)/state", payload: Data(), retained: true)
        XCTAssertNil(store.view)
    }

    func testStatusSince() {
        store.apply(topic: "\(autoOpSlot)/status", payload: Data("offline".utf8), retained: true)
        XCTAssertEqual(store.status, "offline")
        XCTAssertEqual(store.statusChangedAt, now)
        XCTAssertTrue(sessionPill(store).text.hasPrefix("75AUTO OFFLINE since "))
    }

    func testStagesResetWithCall() {
        state(#"{"seq":1,"station":{"dx_call":"VK9XQ","qso_stage":"CALL"}}"#)
        state(#"{"seq":2,"station":{"dx_call":"VK9XQ","qso_stage":"R+RPT"}}"#)
        XCTAssertEqual(store.seenStages, [0, 2])
        let chips = stageChips(stage: "R+RPT", call: "VK9XQ", seen: store.seenStages).map(\.1)
        XCTAssertEqual(chips, [.done, .dark, .current, .dark, .dark])
        state(#"{"seq":3,"station":{"dx_call":"K1ABC","qso_stage":"LOG"}}"#)
        XCTAssertEqual(store.seenStages, [4])
        XCTAssertEqual(stageChips(stage: "LOG", call: "K1ABC", seen: store.seenStages).map(\.1).last, .done)
    }

    func testFaultsOnlyWhenOnline() {
        store.connected()
        state(#"{"seq":1,"health":[{"interface":"digimode","name":"WSJT-X","fresh":false}],"clock_failing":true}"#)
        XCTAssertEqual(store.inputFaultsNow, [])
        store.apply(topic: "\(autoOpSlot)/status", payload: Data("online".utf8), retained: true)
        XCTAssertEqual(store.inputFaultsNow, ["WSJT-X not reporting", "CLOCK failing"])
    }
}
