// Watches the push tokens of the 75AUTO card and hands each new set to the
// uploader. The app delegate starts it at every launch, before Dart runs,
// also when iOS wakes the app in the background for a new token.

import ActivityKit
import Foundation

@available(iOS 17.2, *)
@MainActor
final class TokenObserver {
  static let shared = TokenObserver()

  private let uploader = TokenUploader()
  private var started = false
  private var startToken: String?
  /// The update token of each running card, by activity id.
  private var updateTokens: [String: String] = [:]
  private var watched = Set<String>()
  private var pendingUpload: Task<Void, Never>?

  func start() {
    guard !started else { return }
    started = true
    Task {
      for await token in Activity<AutoOpAttributes>.pushToStartTokenUpdates {
        self.startToken = hex(token)
        self.scheduleUpload()
      }
    }
    Task {
      for await activity in Activity<AutoOpAttributes>.activityUpdates {
        self.watch(activity)
      }
    }
    // iOS 18 does not always deliver the token updates above. Read the
    // current tokens once more after a short wait.
    Task {
      try? await Task.sleep(for: .seconds(5))
      self.readCurrent()
    }
    readCurrent()
  }

  /// Dart gave a relay address; upload the current set to it.
  func relayChanged() {
    scheduleUpload()
  }

  private func readCurrent() {
    if let token = Activity<AutoOpAttributes>.pushToStartToken {
      startToken = hex(token)
    }
    for activity in Activity<AutoOpAttributes>.activities {
      watch(activity)
      if let token = activity.pushToken {
        updateTokens[activity.id] = hex(token)
      }
    }
    scheduleUpload()
  }

  private func watch(_ activity: Activity<AutoOpAttributes>) {
    guard watched.insert(activity.id).inserted else { return }
    let id = activity.id
    if let token = activity.pushToken {
      updateTokens[id] = hex(token)
      scheduleUpload()
    }
    Task {
      for await token in activity.pushTokenUpdates {
        self.updateTokens[id] = hex(token)
        self.scheduleUpload()
      }
    }
    Task {
      for await state in activity.activityStateUpdates
      where state == .ended || state == .dismissed {
        self.updateTokens[id] = nil
        self.scheduleUpload()
      }
    }
  }

  /// Several tokens often arrive together; upload once for them.
  private func scheduleUpload() {
    pendingUpload?.cancel()
    pendingUpload = Task {
      try? await Task.sleep(for: .milliseconds(500))
      if Task.isCancelled { return }
      await uploader.upload(startToken: startToken, updateTokens: Array(updateTokens.values))
    }
  }
}
