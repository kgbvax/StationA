// The settings of hf_tv: the broker host, port and user in the user
// defaults, the broker password and the 75auto command key in the
// Keychain. The settings screen opens with Play/Pause at any time, and by
// itself while no login is stored.
import Security
import SwiftUI

enum LoginStore {
    private static var d: UserDefaults { .standard }
    private static let service = "hf_tv.broker"

    /// The stored login. Without one, the default login (scmino, 1883, hf)
    /// with the built-in password, if the build has one. An empty stored
    /// password also takes the built-in password, for a login with a user.
    static func load() -> MQTTLogin? {
        guard let host = d.string(forKey: "host"), !host.isEmpty, let user = d.string(forKey: "user") else {
            guard let p = builtInPassword else { return nil }
            return MQTTLogin(host: "scmino", port: 1883, user: "hf", password: p)
        }
        let port = d.integer(forKey: "port")
        var pw = storedPassword(user) ?? ""
        if pw.isEmpty, !user.isEmpty { pw = builtInPassword ?? "" }
        return MQTTLogin(host: host, port: UInt16(clamping: port == 0 ? 1883 : port), user: user, password: pw)
    }

    /// The broker password of Config/Key.xcconfig, from the Info.plist of the
    /// build. The xcconfig holds it as hex, so no character of it breaks the file.
    static var builtInPassword: String? {
        guard let hex = Bundle.main.object(forInfoDictionaryKey: "HFTVMqttPasswordHex") as? String,
              !hex.isEmpty, hex.count % 2 == 0 else { return nil }
        var bytes: [UInt8] = []
        var i = hex.startIndex
        while i < hex.endIndex {
            let j = hex.index(i, offsetBy: 2)
            guard let b = UInt8(hex[i..<j], radix: 16) else { return nil }
            bytes.append(b); i = j
        }
        return String(bytes: bytes, encoding: .utf8)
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

    static func storedPassword(_ user: String) -> String? {
        let q: [String: Any] = [kSecClass as String: kSecClassGenericPassword, kSecAttrService as String: service,
                                kSecAttrAccount as String: user, kSecReturnData as String: true]
        var out: CFTypeRef?
        guard SecItemCopyMatching(q as CFDictionary, &out) == errSecSuccess, let data = out as? Data else { return nil }
        return String(data: data, encoding: .utf8)
    }

    // --- The 75auto command key (32 bytes), never shown ---------------------------

    private static let keyService = "hf_tv.auto-op-key"

    /// The key from the settings screen, else the key built into the app.
    static func readKey() -> Data? {
        storedKey() ?? builtInKey
    }

    /// The key of Config/Key.xcconfig, from the Info.plist of the build.
    static var builtInKey: Data? {
        (Bundle.main.object(forInfoDictionaryKey: "HFTVAutoOpKey") as? String).flatMap(parseAutoOpKey)
    }

    static func storedKey() -> Data? {
        let q: [String: Any] = [kSecClass as String: kSecClassGenericPassword, kSecAttrService as String: keyService,
                                kSecReturnData as String: true]
        var out: CFTypeRef?
        guard SecItemCopyMatching(q as CFDictionary, &out) == errSecSuccess, let data = out as? Data,
              data.count == autoOpKeyBytes else { return nil }
        return data
    }

    static func saveKey(_ key: Data?) {
        let q: [String: Any] = [kSecClass as String: kSecClassGenericPassword, kSecAttrService as String: keyService]
        SecItemDelete(q as CFDictionary)
        guard let key else { return }
        var add = q
        add[kSecAttrAccount as String] = "auto-op"
        add[kSecValueData as String] = key
        SecItemAdd(add as CFDictionary, nil)
    }

    /// A client id that stays the same on this Apple TV.
    static var clientID: String {
        if let id = d.string(forKey: "clientID") { return id }
        let id = "hf_tv-" + String(UInt32.random(in: 0...UInt32.max), radix: 16)
        d.set(id, forKey: "clientID")
        return id
    }
}

/// What the settings screen saves: the login, and the key change.
struct SettingsResult {
    var login: MQTTLogin
    /// Nil keeps the stored key. `.some(nil)` removes it.
    var key: Data??
}

struct SettingsView: View {
    @State var host: String
    @State var port: String
    @State var user: String
    @State var password: String
    @State var keyText = ""
    @State var removeKey = false
    @State var keyError = ""
    let keyStored: Bool
    let onSave: (SettingsResult) -> Void
    let onCancel: () -> Void

    init(login: MQTTLogin?, keyStored: Bool, onSave: @escaping (SettingsResult) -> Void, onCancel: @escaping () -> Void) {
        _host = State(initialValue: login?.host ?? "scmino")
        _port = State(initialValue: String(login?.port ?? 1883))
        _user = State(initialValue: login?.user ?? "hf")
        _password = State(initialValue: LoginStore.storedPassword(login?.user ?? "") ?? "")
        self.keyStored = keyStored
        self.onSave = onSave
        self.onCancel = onCancel
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 26) {
            Text("Station broker").font(.title2)
            TextField("Host", text: $host).textInputAutocapitalization(.never).autocorrectionDisabled()
            TextField("Port", text: $port).keyboardType(.numberPad)
            TextField("User", text: $user).textInputAutocapitalization(.never).autocorrectionDisabled()
            SecureField(LoginStore.builtInPassword != nil ? "Password (empty: built-in)" : "Password", text: $password)
            Text("75auto command key").font(.title2).padding(.top, 20)
            Text(keyStored && !removeKey
                 ? "A key is stored. Enter a new key to replace it, or leave the field empty to keep it."
                 : LoginStore.builtInKey != nil
                 ? "The app uses its built-in key. Enter a key here only to replace it."
                 : "No key: the controls stay off. Enter the 64 hex digits of remote.key_file on bwpc.")
                .foregroundStyle(.secondary)
            SecureField("Command key (64 hex digits)", text: $keyText)
            if !keyError.isEmpty { Text(keyError).foregroundStyle(.red) }
            HStack(spacing: 40) {
                Button("Save", action: save)
                if keyStored && !removeKey { Button("Remove key") { removeKey = true; keyText = "" } }
                Button("Cancel", role: .cancel, action: onCancel)
            }
        }
        .padding(80)
        .frame(maxWidth: 1200)
    }

    private func save() {
        var key: Data??
        if !keyText.isEmpty {
            guard let k = parseAutoOpKey(keyText) else {
                keyError = "The key must be exactly 64 hex digits."
                return
            }
            key = .some(k)
        } else if removeKey {
            key = .some(nil)
        }
        onSave(SettingsResult(login: MQTTLogin(host: host.trimmingCharacters(in: .whitespaces),
                                               port: UInt16(port) ?? 1883,
                                               user: user.trimmingCharacters(in: .whitespaces),
                                               password: password),
                              key: key))
    }
}
