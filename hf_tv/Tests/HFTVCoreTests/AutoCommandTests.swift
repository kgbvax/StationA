import XCTest
@testable import HFTVCore

private let key = Data(0..<32)
private let ts = Date(timeIntervalSince1970: 1_795_703_561) // 2026-11-26T14:32:41Z

@MainActor
final class AutoCommandTests: XCTestCase {
    func testKeyParse() {
        let hex = String(repeating: "0a", count: 32)
        XCTAssertEqual(parseAutoOpKey("  \(hex.uppercased())\n"), Data(repeating: 10, count: 32))
        XCTAssertNil(parseAutoOpKey(String(hex.dropLast())))
        XCTAssertNil(parseAutoOpKey(String(hex.dropLast()) + "g"))
    }

    func testTs() {
        XCTAssertEqual(autoOpTs(ts), "2026-11-26T14:32:41Z")
    }

    func testJSONString() {
        XCTAssertEqual(jsonString("a\"b\\c\n\u{01}é<&"), "\"a\\\"b\\\\c\\n\\u0001é<&\"")
    }

    /// Reference values from Python hmac over the contract text (§7.2).
    func testSignatures() {
        XCTAssertEqual(signAutoOpCmd(key: key, action: "mode", valueJSON: "\"auto\"", ts: "2026-11-26T14:32:41Z", cmdId: "c1f0e7a2"),
                       "d9064e9f873f6fb45b8e0ee5f5be878585c02f93396033f79ac17c62f98d1c7e")
        XCTAssertEqual(signAutoOpCmd(key: key, action: "touch", valueJSON: "null", ts: "2026-11-26T14:32:41Z", cmdId: "0011223344556677"),
                       "374da7d02198d02523d3fb9c3c61af3eace67555dce2bbbb8fe3b1a8d9cfa963")
    }

    func testPayload() {
        let p = autoOpCmd(action: "mode", value: .string("auto"), key: key, now: ts, cmdId: "c1f0e7a2")
        XCTAssertEqual(p, #"{"action":"mode","value":"auto","ts":"2026-11-26T14:32:41Z","cmd_id":"c1f0e7a2","sig":"d9064e9f873f6fb45b8e0ee5f5be878585c02f93396033f79ac17c62f98d1c7e"}"#)
        XCTAssertEqual(newAutoOpCmdId().count, 16)
    }

    func testPublishPacket() {
        let p = [UInt8](MQTTCodec.publish(topic: "t", payload: Data("x".utf8), packetID: 2))
        XCTAssertEqual(p, [0x32, 6, 0, 1, 0x74, 0, 2, 0x78])
    }

    private func onlineStore(_ state: String) -> AutoOpStore {
        let s = AutoOpStore()
        s.connected()
        s.apply(topic: "\(autoOpSlot)/status", payload: Data("online".utf8), retained: true)
        s.apply(topic: "\(autoOpSlot)/state", payload: Data(state.utf8), retained: false)
        return s
    }

    func testGate() {
        let s = onlineStore(#"{"seq":1,"session":{"state":"running","source":"live"},"remote":{"commands":"operate"}}"#)
        let live = s.live(at: Date())
        XCTAssertNil(autoOperateGate(s, live, keyStored: true))
        XCTAssertEqual(autoOperateGate(s, live, keyStored: false), "no key")
        XCTAssertEqual(autoOperateGate(s, AutoLive(data: .stale), keyStored: true), "DATA STALE")
        s.apply(topic: "\(autoOpSlot)/meta", payload: Data(#"{"capabilities":{"commands":"stop"}}"#.utf8), retained: true)
        XCTAssertEqual(autoOperateGate(s, live, keyStored: true), "stop only")
        s.disconnected("x")
        XCTAssertEqual(autoOperateGate(s, live, keyStored: true), "LINK DOWN")
    }

    func testCommanderFollowsResult() {
        var now = ts
        var sent: [(String, String)] = []
        let c = AutoCommander(readKey: { key }, publish: { sent.append(($0, $1)); return true }, clock: { now })
        c.send(.auto, .string("auto"))
        XCTAssertEqual(sent.first?.0, "muehle/hf/auto-op/cmd")
        XCTAssertEqual(c.line(gate: nil, now: now)?.text, "AUTO SENT")
        let id = c.last!.cmdId
        let view = AutoOpView.fromState(jsonObject(Data(#"{"remote":{"last_cmd":{"cmd_id":"\#(id)","result":"refused","reason":"busy"}}}"#.utf8))!)!
        c.take(view)
        XCTAssertEqual(c.line(gate: nil, now: now)?.text, "AUTO REFUSED · busy")
        XCTAssertEqual(c.problemControl(gate: nil, now: now), .auto)
        c.send(.presence)
        now = now.addingTimeInterval(5)
        XCTAssertEqual(c.line(gate: nil, now: now)?.text, "PRESENCE · NO ANSWER")
        XCTAssertEqual(c.line(gate: "DATA STALE", now: now)?.text, "DATA STALE")
    }

    func testNoKey() {
        let c = AutoCommander(readKey: { nil }, publish: { _, _ in XCTFail(); return true })
        XCTAssertFalse(c.keyStored)
        c.send(.armCq)
        XCTAssertEqual(c.line(gate: nil, now: Date())?.text, "ARM CQ NOT SENT · no key")
    }

    func testArmCqText() {
        let v = AutoOpView.fromState(jsonObject(Data(#"{"session":{"mode":"auto"},"arm":{"source":"operator","until_ms":100000}}"#.utf8))!)!
        XCTAssertEqual(armCqText(v, AutoLive(data: .fresh, nowMs: 30_000)), ArmCqText(top: "CQ", sub: "1:10", armed: true))
        XCTAssertEqual(armCqText(v, AutoLive(data: .fresh, nowMs: 100_000)).top, "ARM CQ")
        let observe = AutoOpView.fromState(jsonObject(Data(#"{"session":{"mode":"observe"}}"#.utf8))!)!
        XCTAssertEqual(armCqText(observe, AutoLive(data: .fresh)).sub, "auto only")
    }
}
