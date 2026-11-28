// The broker login of hf_tv: host, port and user in the user defaults,
// the password in the Keychain. The settings screen opens with Play/Pause
// at any time, and by itself while no login is stored.
import Security
import SwiftUI

enum LoginStore {
    private static var d: UserDefaults { .standard }
    private static let service = "hf_tv.broker"

    static func load() -> MQTTLogin? {
        guard let host = d.string(forKey: "host"), !host.isEmpty, let user = d.string(forKey: "user") else { return nil }
        let port = d.integer(forKey: "port")
        return MQTTLogin(host: host, port: UInt16(clamping: port == 0 ? 1883 : port), user: user, password: password(user) ?? "")
    }

    static func save(_ l: MQTTLogin) {
        d.set(l.host, forKey: "host")
        d.set(Int(l.port), forKey: "port")
        d.set(l.user, forKey: "user")
        let q: [String: Any] = [kSecClass as String: kSecClassGenericPassword, kSecAttrService as String: service]
        SecItemDelete(q as CFDictionary)
        var add = q
        add[kSecAttrAccount as String] = l.user
        add[kSecValueData as String] = Data(l.password.utf8)
        SecItemAdd(add as CFDictionary, nil)
    }

    private static func password(_ user: String) -> String? {
        let q: [String: Any] = [kSecClass as String: kSecClassGenericPassword, kSecAttrService as String: service,
                                kSecAttrAccount as String: user, kSecReturnData as String: true]
        var out: CFTypeRef?
        guard SecItemCopyMatching(q as CFDictionary, &out) == errSecSuccess, let data = out as? Data else { return nil }
        return String(data: data, encoding: .utf8)
    }

    /// A client id that stays the same on this Apple TV.
    static var clientID: String {
        if let id = d.string(forKey: "clientID") { return id }
        let id = "hf_tv-" + String(UInt32.random(in: 0...UInt32.max), radix: 16)
        d.set(id, forKey: "clientID")
        return id
    }
}

struct SettingsView: View {
    @State var host: String
    @State var port: String
    @State var user: String
    @State var password: String
    let onSave: (MQTTLogin) -> Void
    let onCancel: () -> Void

    init(login: MQTTLogin?, onSave: @escaping (MQTTLogin) -> Void, onCancel: @escaping () -> Void) {
        _host = State(initialValue: login?.host ?? "scmino")
        _port = State(initialValue: String(login?.port ?? 1883))
        _user = State(initialValue: login?.user ?? "tv")
        _password = State(initialValue: login?.password ?? "")
        self.onSave = onSave
        self.onCancel = onCancel
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 30) {
            Text("Station broker").font(.title2)
            Text("hf_tv only reads the auto-op slot of 75auto. Use the read-only broker user tv.")
                .foregroundStyle(.secondary)
            TextField("Host", text: $host).textInputAutocapitalization(.never).autocorrectionDisabled()
            TextField("Port", text: $port).keyboardType(.numberPad)
            TextField("User", text: $user).textInputAutocapitalization(.never).autocorrectionDisabled()
            SecureField("Password", text: $password)
            HStack(spacing: 40) {
                Button("Save") {
                    onSave(MQTTLogin(host: host.trimmingCharacters(in: .whitespaces),
                                     port: UInt16(port) ?? 1883,
                                     user: user.trimmingCharacters(in: .whitespaces),
                                     password: password))
                }
                Button("Cancel", role: .cancel, action: onCancel)
            }
        }
        .padding(80)
        .frame(maxWidth: 1100)
    }
}
