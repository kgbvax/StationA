import Flutter
import UIKit
import XCTest

@testable import Runner

class RunnerTests: XCTestCase {

  // MARK: - Content state of the 75AUTO card

  @available(iOS 16.1, *)
  func testContentStateDecodesTheRelayKeys() throws {
    let json = """
      {"state":"running","mode":"auto","band":"20m","dx_call":"VK2ABC","stage":"RPT",
       "busy_pct":42,"presence_end":1765546200,"pending_call":"","stop_reason":"",
       "offline_since":0,"updated":1765545000}
      """
    let s = try JSONDecoder().decode(
      AutoOpAttributes.ContentState.self, from: Data(json.utf8))
    XCTAssertEqual(s.dxCall, "VK2ABC")
    XCTAssertEqual(s.busyPct, 42)
    // Unix seconds, not seconds since 2001.
    XCTAssertEqual(s.presenceEndDate, Date(timeIntervalSince1970: 1_765_546_200))
    XCTAssertEqual(s.updatedDate, Date(timeIntervalSince1970: 1_765_545_000))
    XCTAssertNil(s.offlineSinceDate)
  }

  @available(iOS 16.1, *)
  func testContentStateWithMissingFieldsDecodes() throws {
    let s = try JSONDecoder().decode(
      AutoOpAttributes.ContentState.self, from: Data(#"{"state":"stopped"}"#.utf8))
    XCTAssertEqual(s.state, "stopped")
    XCTAssertEqual(s.band, "")
    XCTAssertEqual(s.busyPct, -1)
    XCTAssertNil(s.presenceEndDate)
  }

  // MARK: - Token upload

  private func freshDefaults() -> UserDefaults {
    let name = "RunnerTests-\(UUID().uuidString)"
    let d = UserDefaults(suiteName: name)!
    d.removePersistentDomain(forName: name)
    return d
  }

  func testBodyIsTheDocumentedJSON() {
    let body = TokenUploader.body(
      deviceId: "hf-console-0011223344556677", environment: "sandbox",
      startToken: "aa11", updateTokens: ["cc33", "bb22"])
    XCTAssertEqual(
      String(data: body, encoding: .utf8),
      #"{"device_id":"hf-console-0011223344556677","environment":"sandbox","#
        + #""push_to_start_token":"aa11","update_tokens":["bb22","cc33"]}"#)
  }

  func testTheSameTokenSetGivesTheSameBody() {
    let a = TokenUploader.body(
      deviceId: "d", environment: "sandbox", startToken: nil, updateTokens: ["b", "a"])
    let b = TokenUploader.body(
      deviceId: "d", environment: "sandbox", startToken: nil, updateTokens: ["a", "b"])
    XCTAssertEqual(a, b)
  }

  func testDeviceIdOfDartIsUsed() {
    let d = freshDefaults()
    d.set("hf-console-abcdef0123456789", forKey: TokenUploader.deviceIdKey)
    XCTAssertEqual(TokenUploader.deviceId(d), "hf-console-abcdef0123456789")
  }

  func testWithoutADeviceIdANewOneIsStoredForDart() {
    let d = freshDefaults()
    let id = TokenUploader.deviceId(d)
    XCTAssertNotNil(id.range(of: "^hf-console-[0-9a-f]{16}$", options: .regularExpression), id)
    XCTAssertEqual(d.string(forKey: TokenUploader.deviceIdKey), id)
    XCTAssertEqual(TokenUploader.deviceId(d), id)
  }

  func testTheSameSetIsSentAgainAfterTheRefreshTime() {
    let now: TimeInterval = 1_800_000_000
    let hour: TimeInterval = 3600
    XCTAssertTrue(TokenUploader.isRecent(record: "r", last: "r", lastAt: now - hour, now: now))
    XCTAssertFalse(TokenUploader.isRecent(record: "r", last: "r", lastAt: now - 7 * hour, now: now))
    XCTAssertFalse(TokenUploader.isRecent(record: "r", last: "old", lastAt: now, now: now))
    XCTAssertFalse(TokenUploader.isRecent(record: "r", last: nil, lastAt: 0, now: now))
    // A clock that went back does not block uploads.
    XCTAssertFalse(TokenUploader.isRecent(record: "r", last: "r", lastAt: now + hour, now: now))
  }

  func testEnvironmentFromTheProfile() {
    func profile(_ aps: String) -> Data {
      Data(
        ("0\u{80}signed<?xml version=\"1.0\"?><plist version=\"1.0\"><dict>"
          + "<key>Entitlements</key><dict><key>aps-environment</key><string>\(aps)</string>"
          + "</dict></dict></plist>\u{00}tail").utf8)
    }
    XCTAssertEqual(TokenUploader.apsEnvironment(profile: profile("development")), "sandbox")
    XCTAssertEqual(TokenUploader.apsEnvironment(profile: profile("production")), "production")
    XCTAssertEqual(TokenUploader.apsEnvironment(profile: Data("no plist".utf8)), "production")
  }
}
