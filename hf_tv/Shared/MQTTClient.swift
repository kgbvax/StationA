// A small MQTT 3.1.1 client over plain TCP (Network.framework). It
// connects, subscribes, answers QoS 1 with PUBACK, publishes the signed
// commands at QoS 1 (not retained), pings, and reconnects from 5 s up to
// 60 s.
import Foundation
import Network

struct MQTTLogin: Equatable, Sendable {
    var host: String
    var port: UInt16
    var user: String
    var password: String
}

enum MQTTEvent: Sendable {
    /// CONNACK accepted and SUBSCRIBE sent. Retained messages follow.
    case connected
    /// The link is down. The client retries by itself.
    case disconnected(reason: String)
    case message(topic: String, payload: Data, retained: Bool)
}

final class MQTTClient: @unchecked Sendable {
    static let keepAlive: UInt16 = 60
    static let pingEvery: TimeInterval = 30
    static let firstRetry: TimeInterval = 5
    static let lastRetry: TimeInterval = 60

    private let queue = DispatchQueue(label: "hf_tv.mqtt")
    private let clientID: String
    private let topics: [String]
    private let onEvent: @Sendable (MQTTEvent) -> Void

    // State below is touched only on [queue].
    private var login: MQTTLogin?
    private var connection: NWConnection?
    private var framer = MQTTFramer()
    private var pingTimer: DispatchSourceTimer?
    private var retryWork: DispatchWorkItem?
    private var retryDelay = MQTTClient.firstRetry
    private var lastInbound = Date.distantPast
    private var up = false
    private var generation = 0
    private var nextPacketID: UInt16 = 1
    // Read from any thread by publish(): set only on [queue].
    private let upLock = NSLock()
    private var upShared = false

    init(clientID: String, topics: [String], onEvent: @escaping @Sendable (MQTTEvent) -> Void) {
        self.clientID = clientID
        self.topics = topics
        self.onEvent = onEvent
    }

    /// Connects with [login], or reconnects when it changed. Nil stops.
    func use(_ login: MQTTLogin?) {
        queue.async {
            guard login != self.login || self.connection == nil else { return }
            self.login = login
            self.retryDelay = MQTTClient.firstRetry
            self.teardown(reason: "login changed", sendDisconnect: true)
            if login != nil { self.open() }
        }
    }

    /// Publishes [payload] to [topic] at QoS 1, not retained. Returns false
    /// while the link is down. A message that is lost with the link gets no
    /// result, so the page shows NO ANSWER.
    @discardableResult
    func publish(topic: String, payload: String) -> Bool {
        upLock.lock(); let ok = upShared; upLock.unlock()
        guard ok else { return false }
        queue.async {
            guard self.up else { return }
            self.nextPacketID = self.nextPacketID == UInt16.max ? 2 : self.nextPacketID + 1
            self.send(MQTTCodec.publish(topic: topic, payload: Data(payload.utf8), packetID: self.nextPacketID))
        }
        return true
    }

    private func setUp(_ v: Bool) {
        up = v
        upLock.lock(); upShared = v; upLock.unlock()
    }

    // --- Connection ---------------------------------------------------------------

    private func open() {
        guard let login, let port = NWEndpoint.Port(rawValue: login.port), !login.host.isEmpty else { return }
        retryWork?.cancel()
        generation += 1
        let gen = generation
        let tcp = NWProtocolTCP.Options()
        tcp.connectionTimeout = 10
        let c = NWConnection(host: NWEndpoint.Host(login.host), port: port, using: NWParameters(tls: nil, tcp: tcp))
        connection = c
        framer = MQTTFramer()
        c.stateUpdateHandler = { [weak self] state in
            guard let self else { return }
            self.queue.async {
                guard gen == self.generation else { return }
                switch state {
                case .ready:
                    self.lastInbound = Date()
                    self.send(MQTTCodec.connect(clientID: self.clientID, user: login.user,
                                                password: login.password, keepAlive: MQTTClient.keepAlive))
                    self.receive(on: c, gen: gen)
                case .failed(let e):
                    self.fail("\(e)")
                case .waiting(let e):
                    self.fail("\(e)")
                default:
                    break
                }
            }
        }
        c.start(queue: queue)
    }

    private func receive(on c: NWConnection, gen: Int) {
        c.receive(minimumIncompleteLength: 1, maximumLength: 64 * 1024) { [weak self] data, _, done, error in
            guard let self, gen == self.generation else { return }
            if let data, !data.isEmpty {
                self.lastInbound = Date()
                do {
                    for p in try self.framer.append(data) { self.handle(p) }
                } catch {
                    self.fail("bad packet")
                    return
                }
            }
            if let error { self.fail("\(error)"); return }
            if done { self.fail("closed by the broker"); return }
            self.receive(on: c, gen: gen)
        }
    }

    private func handle(_ p: MQTTPacket) {
        switch p {
        case .connack(_, let rc):
            guard rc == 0 else {
                fail(rc == 4 || rc == 5 ? "login refused (code \(rc))" : "connect refused (code \(rc))")
                return
            }
            setUp(true)
            retryDelay = MQTTClient.firstRetry
            if !topics.isEmpty { send(MQTTCodec.subscribe(packetID: 1, topics: topics.map { ($0, 1) })) }
            startPing()
            onEvent(.connected)
        case .publish(let topic, let payload, let qos, let retain, let id):
            if qos == 1, let id { send(MQTTCodec.puback(packetID: id)) }
            onEvent(.message(topic: topic, payload: payload, retained: retain))
        case .suback, .pingresp, .other:
            break
        }
    }

    private func startPing() {
        pingTimer?.cancel()
        let t = DispatchSource.makeTimerSource(queue: queue)
        t.schedule(deadline: .now() + MQTTClient.pingEvery, repeating: MQTTClient.pingEvery)
        t.setEventHandler { [weak self] in
            guard let self else { return }
            // No byte from the broker for 1.5 keep-alive periods: the link is dead.
            if Date().timeIntervalSince(self.lastInbound) > Double(MQTTClient.keepAlive) * 1.5 {
                self.fail("no answer from the broker")
                return
            }
            self.send(MQTTCodec.pingreq)
        }
        t.resume()
        pingTimer = t
    }

    private func send(_ data: Data) {
        connection?.send(content: data, completion: .contentProcessed { _ in })
    }

    private func fail(_ reason: String) {
        teardown(reason: reason, sendDisconnect: false)
        guard login != nil else { return }
        let delay = retryDelay
        retryDelay = min(retryDelay * 2, MQTTClient.lastRetry)
        let work = DispatchWorkItem { [weak self] in self?.open() }
        retryWork = work
        queue.asyncAfter(deadline: .now() + delay, execute: work)
    }

    private func teardown(reason: String, sendDisconnect: Bool) {
        generation += 1
        retryWork?.cancel()
        pingTimer?.cancel()
        pingTimer = nil
        if let c = connection {
            if sendDisconnect && up { c.send(content: MQTTCodec.disconnect, completion: .contentProcessed { _ in c.cancel() }) } else { c.cancel() }
        }
        connection = nil
        let wasUp = up
        setUp(false)
        if wasUp || !sendDisconnect { onEvent(.disconnected(reason: reason)) }
    }
}
