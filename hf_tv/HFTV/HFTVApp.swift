// hf_tv: the 75AUTO page of hf_console on the Apple TV. It subscribes to
// the auto-op slot of 75auto (`muehle/hf/auto-op`) on the station broker,
// and sends signed presence, Arm CQ, and mode commands on its /cmd topic.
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
    let activity = RemoteActivity()
    let commander: AutoCommander
    private(set) var login = LoginStore.load()
    var showSettings: Bool
    @ObservationIgnored private let client: MQTTClient

    init() {
        #if DEBUG
        // Simulator test hook only: SIMCTL_CHILD_HFTV_TEST_KEY=<64 hex> stores a key.
        if let t = ProcessInfo.processInfo.environment["HFTV_TEST_KEY"], let k = parseAutoOpKey(t) { LoginStore.saveKey(k) }
        #endif
        showSettings = LoginStore.load() == nil
        let store = self.store
        let client = MQTTClient(clientID: LoginStore.clientID, topics: AutoOpStore.topics) { event in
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
        self.client = client
        let commander = AutoCommander(readKey: LoginStore.readKey,
                                      publish: { topic, payload in client.publish(topic: topic, payload: payload) })
        self.commander = commander
        store.onView = { [weak commander] view in commander?.take(view) }
        client.use(login)
    }

    func save(_ r: SettingsResult) {
        LoginStore.save(r.login)
        if let key = r.key { LoginStore.saveKey(key) }
        commander.refreshKey()
        login = r.login
        showSettings = false
        client.use(r.login)
    }
}

struct RootView: View {
    let model: AppModel

    var body: some View {
        @Bindable var model = model
        AutoPage(store: model.store, commander: model.commander)
            .environment(model.activity)
            .onPlayPauseCommand { model.showSettings = true }
            .onAppear { UIApplication.shared.isIdleTimerDisabled = true }
            .onDisappear { UIApplication.shared.isIdleTimerDisabled = false }
            .fullScreenCover(isPresented: $model.showSettings) {
                SettingsView(login: model.login, keyStored: LoginStore.storedKey() != nil, onSave: model.save) {
                    if model.login != nil { model.showSettings = false }
                }
            }
    }
}
