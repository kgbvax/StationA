// The channel hf_console/live_activity between Dart
// (lib/platform/live_activity.dart) and the 75AUTO card code.
//
// Dart to Swift:
//   setRelay(url)    the base URL of the relay; empty removes it.
//   takeLaunchUrl()  the pending hfconsole:// URL of a card tap, or nil.
// Swift to Dart:
//   urlPending()     a tap URL arrived while the app runs; Dart takes it.
//
// FlutterDeepLinkingEnabled is false in Info.plist, so only this code handles
// the URL. It registers as an in-app plugin, so Flutter forwards the scene
// events to it.

import Flutter
import UIKit

final class LiveActivityPlugin: NSObject, FlutterSceneLifeCycleDelegate {
  private static var shared: LiveActivityPlugin?

  private let channel: FlutterMethodChannel
  private var pendingURL: URL?

  private init(channel: FlutterMethodChannel) {
    self.channel = channel
  }

  static func register(with registrar: FlutterPluginRegistrar) {
    let channel = FlutterMethodChannel(
      name: "hf_console/live_activity", binaryMessenger: registrar.messenger())
    let plugin = LiveActivityPlugin(channel: channel)
    channel.setMethodCallHandler { call, result in plugin.handle(call, result) }
    registrar.addSceneDelegate(plugin)
    shared = plugin
  }

  private func handle(_ call: FlutterMethodCall, _ result: @escaping FlutterResult) {
    switch call.method {
    case "setRelay":
      let url = call.arguments as? String ?? ""
      let defaults = UserDefaults.standard
      if url.isEmpty {
        defaults.removeObject(forKey: TokenUploader.relayURLKey)
      } else if url != defaults.string(forKey: TokenUploader.relayURLKey) {
        defaults.set(url, forKey: TokenUploader.relayURLKey)
        if #available(iOS 17.2, *) {
          Task { @MainActor in TokenObserver.shared.relayChanged() }
        }
      }
      result(nil)
    case "takeLaunchUrl":
      result(pendingURL?.absoluteString)
      pendingURL = nil
    default:
      result(FlutterMethodNotImplemented)
    }
  }

  /// Keeps a card URL for Dart. Returns false for other URLs.
  private func keep(_ contexts: Set<UIOpenURLContext>) -> Bool {
    guard let url = contexts.map(\.url).first(where: { $0.scheme == autoOpCardURL.scheme })
    else { return false }
    pendingURL = url
    return true
  }

  // A tap on the card while the app is not running.
  func scene(
    _ scene: UIScene, willConnectTo session: UISceneSession,
    options connectionOptions: UIScene.ConnectionOptions?
  ) -> Bool {
    guard let contexts = connectionOptions?.urlContexts else { return false }
    return keep(contexts)
  }

  // A tap on the card while the app runs.
  func scene(_ scene: UIScene, openURLContexts URLContexts: Set<UIOpenURLContext>) -> Bool {
    guard keep(URLContexts) else { return false }
    channel.invokeMethod("urlPending", arguments: nil)
    return true
  }
}
