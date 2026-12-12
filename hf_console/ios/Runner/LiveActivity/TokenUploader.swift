// Uploads the push tokens of the 75AUTO card to the relay autopush on scmino
// (POST /tokens, see autopush/docs/autopush-mqtt-api.md in the station
// repository). It runs also in a short background wake, when iOS gives the
// app a new token while hf_console is closed, so it does not depend on Dart.

import Foundation
import UIKit

final class TokenUploader {
  /// The base URL of the relay, for example http://scmino:8097. Dart sets it
  /// over the channel at each start; a background wake reads it from here.
  static let relayURLKey = "live_activity.relay_url"
  /// The relay URL and the body of the last upload that the relay accepted.
  static let lastUploadKey = "live_activity.last_upload"
  /// The time of that upload, in seconds since 1970.
  static let lastUploadAtKey = "live_activity.last_upload_at"
  /// The same token set goes to the relay again after this time, so a relay
  /// that lost its state file gets the tokens back.
  static let refreshAfter: TimeInterval = 6 * 3600
  /// The key of consoleDeviceId() in lib/store/device_id.dart. The
  /// shared_preferences plugin stores its keys with the prefix "flutter.".
  static let deviceIdKey = "flutter.console_device_id"

  private let defaults: UserDefaults
  private let session: URLSession
  /// Read from the profile only when an upload goes out.
  private lazy var environment = TokenUploader.apsEnvironment()

  init(defaults: UserDefaults = .standard, session: URLSession = .shared) {
    self.defaults = defaults
    self.session = session
  }

  /// The device id that Dart uses. If Dart did not make one yet, this makes
  /// one in the same format and stores it for Dart.
  static func deviceId(_ defaults: UserDefaults) -> String {
    if let id = defaults.string(forKey: deviceIdKey), !id.isEmpty {
      return id
    }
    var bytes = [UInt8](repeating: 0, count: 8)
    for i in bytes.indices { bytes[i] = UInt8.random(in: 0...255) }
    let id = "hf-console-" + Data(bytes).hexString
    defaults.set(id, forKey: deviceIdKey)
    return id
  }

  /// The JSON body of an upload. The keys are sorted and the update tokens
  /// too, so the same token set gives the same bytes.
  static func body(
    deviceId: String, environment: String, startToken: String?, updateTokens: [String]
  ) -> Data {
    struct Upload: Encodable {
      let device_id: String
      let environment: String
      let push_to_start_token: String
      let update_tokens: [String]
    }
    let encoder = JSONEncoder()
    encoder.outputFormatting = [.sortedKeys]
    let upload = Upload(
      device_id: deviceId, environment: environment,
      push_to_start_token: startToken ?? "", update_tokens: updateTokens.sorted())
    return (try? encoder.encode(upload)) ?? Data()
  }

  /// The APNs environment of this build: "sandbox" for a development
  /// profile, "production" for an ad hoc profile or a store build without an
  /// embedded profile. The relay refuses an upload from the other one.
  static func apsEnvironment(bundle: Bundle = .main) -> String {
    guard let url = bundle.url(forResource: "embedded", withExtension: "mobileprovision"),
      let data = try? Data(contentsOf: url)
    else { return "production" }
    return apsEnvironment(profile: data)
  }

  /// The APNs environment from the bytes of an embedded.mobileprovision: a
  /// signed message with a property list inside.
  static func apsEnvironment(profile data: Data) -> String {
    guard let text = String(data: data, encoding: .isoLatin1),
      let start = text.range(of: "<?xml"),
      let end = text.range(of: "</plist>", range: start.lowerBound..<text.endIndex),
      let xml = text[start.lowerBound..<end.upperBound].data(using: .isoLatin1),
      let plist = try? PropertyListSerialization.propertyList(from: xml, format: nil)
        as? [String: Any],
      let entitlements = plist["Entitlements"] as? [String: Any],
      let aps = entitlements["aps-environment"] as? String
    else { return "production" }
    return aps == "development" ? "sandbox" : "production"
  }

  /// True when the relay accepted this record less than refreshAfter ago.
  static func isRecent(
    record: String, last: String?, lastAt: TimeInterval, now: TimeInterval
  ) -> Bool {
    record == last && now - lastAt >= 0 && now - lastAt < refreshAfter
  }

  /// Uploads the token set, unless the relay accepted the same set recently.
  /// force sends it anyway; the app does that once per launch. A failed
  /// upload is not recorded, so the next token or the next launch tries
  /// again.
  @MainActor
  func upload(startToken: String?, updateTokens: [String], force: Bool = false) async {
    guard let relay = defaults.string(forKey: Self.relayURLKey), !relay.isEmpty,
      let url = URL(string: relay)?.appendingPathComponent("tokens")
    else { return }
    if startToken == nil && updateTokens.isEmpty { return }
    let body = Self.body(
      deviceId: Self.deviceId(defaults), environment: environment,
      startToken: startToken, updateTokens: updateTokens)
    let record = relay + "\n" + (String(data: body, encoding: .utf8) ?? "")
    if !force
      && Self.isRecent(
        record: record, last: defaults.string(forKey: Self.lastUploadKey),
        lastAt: defaults.double(forKey: Self.lastUploadAtKey),
        now: Date().timeIntervalSince1970)
    {
      return
    }

    var request = URLRequest(url: url, timeoutInterval: 15)
    request.httpMethod = "POST"
    request.setValue("application/json", forHTTPHeaderField: "Content-Type")
    request.httpBody = body

    // A background wake for a new token is short; ask iOS for the time to
    // finish the request.
    let task = UIApplication.shared.beginBackgroundTask(withName: "75auto-tokens")
    defer {
      if task != .invalid { UIApplication.shared.endBackgroundTask(task) }
    }
    do {
      let (_, response) = try await session.data(for: request)
      let status = (response as? HTTPURLResponse)?.statusCode ?? 0
      if status == 204 {
        defaults.set(record, forKey: Self.lastUploadKey)
        defaults.set(Date().timeIntervalSince1970, forKey: Self.lastUploadAtKey)
      } else {
        NSLog("75auto card: token upload answered %d", status)
      }
    } catch {
      NSLog("75auto card: token upload failed: %@", error.localizedDescription)
    }
  }
}

extension Data {
  /// The lowercase hex text of a token, as the relay expects it.
  var hexString: String {
    map { String(format: "%02x", $0) }.joined()
  }
}
