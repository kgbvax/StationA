// hf_tv: the 75AUTO page of hf_console on the Apple TV, read only. It
// subscribes to the auto-op slot of 75auto (`muehle/hf/auto-op`) on the
// station broker and never publishes.
import SwiftUI
import UIKit

@main
struct HFTVApp: App {
    @State private var model = AppModel()

    var body: some Scene {
        WindowGroup {
            RootView(model: model)
        }
    }
}

@MainActor
@Observable
final class AppModel {
    let store = AutoOpStore()
    private(set) var login = LoginStore.load()
    var showSettings: Bool
    @ObservationIgnored private var client: MQTTClient?

    init() {
        showSettings = LoginStore.load() == nil
        let store = self.store
        client = MQTTClient(clientID: LoginStore.clientID, topics: AutoOpStore.topics) { event in
            // The main queue keeps the order of the messages.
            DispatchQueue.main.async {
                MainActor.assumeIsolated {
                    switch event {
                    case .connected: store.connected()
                    case .disconnected(let reason): store.disconnected(reason)
                    case .message(let topic, let payload, let retained): store.apply(topic: topic, payload: payload, retained: retained)
                    }
                }
            }
        }
        client?.use(login)
    }

    func save(_ l: MQTTLogin) {
        LoginStore.save(l)
        login = l
        showSettings = false
        client?.use(l)
    }
}

struct RootView: View {
    let model: AppModel

    var body: some View {
        @Bindable var model = model
        AutoPage(store: model.store)
            .ignoresSafeArea(edges: [])
            .onPlayPauseCommand { model.showSettings = true }
            .onAppear { UIApplication.shared.isIdleTimerDisabled = true }
            .onDisappear { UIApplication.shared.isIdleTimerDisabled = false }
            .fullScreenCover(isPresented: $model.showSettings) {
                SettingsView(login: model.login, onSave: model.save) {
                    if model.login != nil { model.showSettings = false }
                }
            }
    }
}
