// MQTT 3.1.1 packets for a subscribe-only client: CONNECT, SUBSCRIBE,
// PUBACK, PINGREQ and DISCONNECT out; CONNACK, SUBACK, PUBLISH and
// PINGRESP in. hf_tv never publishes.
import Foundation

enum MQTTPacket: Equatable {
    case connack(sessionPresent: Bool, returnCode: UInt8)
    case suback(packetID: UInt16, granted: [UInt8])
    case publish(topic: String, payload: Data, qos: UInt8, retain: Bool, packetID: UInt16?)
    case pingresp
    /// Any other packet type, by its type nibble.
    case other(type: UInt8)
}

enum MQTTCodecError: Error, Equatable {
    case badRemainingLength
    case badPacket
}

enum MQTTCodec {
    // --- Encoding ----------------------------------------------------------------

    /// The variable-length "remaining length" of the fixed header.
    static func remainingLength(_ n: Int) -> [UInt8] {
        precondition(n >= 0 && n <= 268_435_455)
        var out: [UInt8] = []
        var x = n
        repeat {
            var b = UInt8(x % 128)
            x /= 128
            if x > 0 { b |= 0x80 }
            out.append(b)
        } while x > 0
        return out
    }

    private static func string(_ s: String) -> [UInt8] {
        let u = Array(s.utf8)
        return [UInt8(u.count >> 8), UInt8(u.count & 0xFF)] + u
    }

    private static func packet(_ first: UInt8, _ body: [UInt8]) -> Data {
        Data([first] + remainingLength(body.count) + body)
    }

    /// CONNECT with a clean session. User and password are sent when the
    /// user is not empty.
    static func connect(clientID: String, user: String, password: String, keepAlive: UInt16) -> Data {
        var flags: UInt8 = 0x02 // clean session
        var payload = string(clientID)
        if !user.isEmpty {
            flags |= 0x80
            payload += string(user)
            flags |= 0x40
            payload += string(password)
        }
        let variable: [UInt8] = string("MQTT") + [0x04, flags, UInt8(keepAlive >> 8), UInt8(keepAlive & 0xFF)]
        return packet(0x10, variable + payload)
    }

    static func subscribe(packetID: UInt16, topics: [(String, UInt8)]) -> Data {
        var body: [UInt8] = [UInt8(packetID >> 8), UInt8(packetID & 0xFF)]
        for (t, q) in topics { body += string(t) + [q] }
        return packet(0x82, body)
    }

    /// PUBLISH at QoS 1, not retained.
    static func publish(topic: String, payload: Data, packetID: UInt16) -> Data {
        let body = string(topic) + [UInt8(packetID >> 8), UInt8(packetID & 0xFF)] + Array(payload)
        return packet(0x32, body)
    }

    static func puback(packetID: UInt16) -> Data {
        Data([0x40, 0x02, UInt8(packetID >> 8), UInt8(packetID & 0xFF)])
    }

    static let pingreq = Data([0xC0, 0x00])
    static let disconnect = Data([0xE0, 0x00])

    // --- Decoding ----------------------------------------------------------------

    /// Decodes one packet from its first byte and its body.
    static func decode(first: UInt8, body: [UInt8]) throws -> MQTTPacket {
        let type = first >> 4
        switch type {
        case 2:
            guard body.count >= 2 else { throw MQTTCodecError.badPacket }
            return .connack(sessionPresent: body[0] & 1 == 1, returnCode: body[1])
        case 3:
            let qos = (first >> 1) & 0x03
            let retain = first & 0x01 == 1
            guard body.count >= 2 else { throw MQTTCodecError.badPacket }
            let tlen = Int(body[0]) << 8 | Int(body[1])
            var i = 2 + tlen
            guard body.count >= i, let topic = String(bytes: body[2..<i], encoding: .utf8) else {
                throw MQTTCodecError.badPacket
            }
            var id: UInt16?
            if qos > 0 {
                guard body.count >= i + 2 else { throw MQTTCodecError.badPacket }
                id = UInt16(body[i]) << 8 | UInt16(body[i + 1])
                i += 2
            }
            return .publish(topic: topic, payload: Data(body[i...]), qos: qos, retain: retain, packetID: id)
        case 9:
            guard body.count >= 2 else { throw MQTTCodecError.badPacket }
            return .suback(packetID: UInt16(body[0]) << 8 | UInt16(body[1]), granted: Array(body[2...]))
        case 13:
            return .pingresp
        default:
            return .other(type: type)
        }
    }
}

/// Splits a TCP byte stream into MQTT packets.
struct MQTTFramer {
    private var buffer: [UInt8] = []

    /// Appends [data] and returns every complete packet in it.
    mutating func append(_ data: Data) throws -> [MQTTPacket] {
        buffer += data
        var out: [MQTTPacket] = []
        while true {
            guard buffer.count >= 2 else { break }
            var length = 0
            var multiplier = 1
            var i = 1
            var complete = false
            while i < buffer.count {
                let b = buffer[i]
                length += Int(b & 0x7F) * multiplier
                i += 1
                if b & 0x80 == 0 { complete = true; break }
                multiplier *= 128
                if i > 4 { throw MQTTCodecError.badRemainingLength }
            }
            guard complete, buffer.count >= i + length else { break }
            let first = buffer[0]
            let body = Array(buffer[i..<(i + length)])
            buffer.removeFirst(i + length)
            out.append(try MQTTCodec.decode(first: first, body: body))
        }
        return out
    }
}
