import XCTest
@testable import HFTVCore

final class MQTTCodecTests: XCTestCase {
    func testRemainingLength() {
        XCTAssertEqual(MQTTCodec.remainingLength(0), [0x00])
        XCTAssertEqual(MQTTCodec.remainingLength(127), [0x7F])
        XCTAssertEqual(MQTTCodec.remainingLength(128), [0x80, 0x01])
        XCTAssertEqual(MQTTCodec.remainingLength(16_383), [0xFF, 0x7F])
        XCTAssertEqual(MQTTCodec.remainingLength(16_384), [0x80, 0x80, 0x01])
    }

    func testConnectWithLogin() {
        let p = [UInt8](MQTTCodec.connect(clientID: "id", user: "hf", password: "pw", keepAlive: 60))
        XCTAssertEqual(p[0], 0x10)
        XCTAssertEqual(Int(p[1]), p.count - 2)
        // "MQTT", level 4, flags user+password+clean, keep-alive 60.
        XCTAssertEqual(Array(p[2..<12]), [0, 4, 0x4D, 0x51, 0x54, 0x54, 4, 0xC2, 0, 60])
        XCTAssertEqual(Array(p[12...]), [0, 2, 0x69, 0x64, 0, 2, 0x68, 0x66, 0, 2, 0x70, 0x77])
    }

    func testConnectWithoutLogin() {
        let p = [UInt8](MQTTCodec.connect(clientID: "id", user: "", password: "x", keepAlive: 60))
        XCTAssertEqual(p[9], 0x02)
    }

    func testSubscribe() {
        let p = [UInt8](MQTTCodec.subscribe(packetID: 1, topics: [("a/b", 1)]))
        XCTAssertEqual(p, [0x82, 8, 0, 1, 0, 3, 0x61, 0x2F, 0x62, 1])
    }

    func testFramerSplitsAndJoins() throws {
        var f = MQTTFramer()
        // PUBLISH QoS 1 retained, topic "t", id 7, payload "hi", then PINGRESP.
        let publish: [UInt8] = [0x33, 7, 0, 1, 0x74, 0, 7, 0x68, 0x69]
        let all = Data(publish + [0xD0, 0x00])
        XCTAssertEqual(try f.append(all.prefix(4)), [])
        let out = try f.append(all.dropFirst(4))
        XCTAssertEqual(out, [
            .publish(topic: "t", payload: Data("hi".utf8), qos: 1, retain: true, packetID: 7),
            .pingresp,
        ])
    }

    func testFramerQoS0NotRetained() throws {
        var f = MQTTFramer()
        let out = try f.append(Data([0x30, 4, 0, 1, 0x74, 0x78]))
        XCTAssertEqual(out, [.publish(topic: "t", payload: Data("x".utf8), qos: 0, retain: false, packetID: nil)])
    }

    func testFramerLongPacket() throws {
        var f = MQTTFramer()
        let payload = [UInt8](repeating: 0x41, count: 300)
        let body: [UInt8] = [0, 1, 0x74] + payload
        let out = try f.append(Data([0x30] + MQTTCodec.remainingLength(body.count) + body))
        XCTAssertEqual(out, [.publish(topic: "t", payload: Data(payload), qos: 0, retain: false, packetID: nil)])
    }

    func testConnack() throws {
        var f = MQTTFramer()
        XCTAssertEqual(try f.append(Data([0x20, 2, 0, 5])), [.connack(sessionPresent: false, returnCode: 5)])
    }

    func testBadRemainingLength() {
        var f = MQTTFramer()
        XCTAssertThrowsError(try f.append(Data([0x30, 0xFF, 0xFF, 0xFF, 0xFF, 0x01])))
    }
}
