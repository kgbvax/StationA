import XCTest
@testable import HFTVCore

/// Sends commands through the real MQTT client to a local broker. Runs only
/// with HFTV_BROKER_PORT set, for example after `mosquitto -p 18830`. The
/// received payloads go to HFTV_CMD_OUT for an outside check.
@MainActor
final class BrokerIntegrationTests: XCTestCase {
    func testCommandsReachTheBroker() async throws {
        guard let portText = ProcessInfo.processInfo.environment["HFTV_BROKER_PORT"], let port = UInt16(portText) else {
            throw XCTSkip("HFTV_BROKER_PORT not set")
        }
        let connected = expectation(description: "connected")
        let client = MQTTClient(clientID: "hftv-test", topics: []) { e in
            if case .connected = e { connected.fulfill() }
        }
        client.use(MQTTLogin(host: "127.0.0.1", port: port, user: "", password: ""))
        await fulfillment(of: [connected], timeout: 5)
        let key = Data(0..<32)
        let c = AutoCommander(readKey: { key }, publish: { client.publish(topic: $0, payload: $1) })
        c.send(.presence)
        c.send(.armCq)
        c.send(.auto, .string("auto"))
        c.send(.stop)
        XCTAssertEqual(c.stopSent?.sent, true)
        XCTAssertEqual(c.last?.sent, true)
        try await Task.sleep(nanoseconds: 500_000_000)
        client.use(nil)
    }
}
