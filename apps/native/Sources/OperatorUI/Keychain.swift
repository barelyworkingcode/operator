#if canImport(Security) && canImport(SwiftUI)
import Foundation
import Security

/// Generic passwords of the app, this device only, never synced to iCloud.
/// Used only for the optional dev-page key-link cookie (`op_page`).
enum Keychain {
    static let service = PrivacyInfo.keychainService

    struct Failure: Error, LocalizedError {
        let status: OSStatus
        var errorDescription: String? { "the Keychain refused (OSStatus \(status))" }
    }

    static func write(_ data: Data, account: String, accessible: CFString) throws {
        try? delete(account: account)
        let q: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: account,
            kSecAttrAccessible as String: accessible,
            kSecValueData as String: data,
        ]
        let s = SecItemAdd(q as CFDictionary, nil)
        guard s == errSecSuccess else { throw Failure(status: s) }
    }

    static func read(account: String) throws -> Data? {
        let q: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: account,
            kSecReturnData as String: true,
            kSecMatchLimit as String: kSecMatchLimitOne,
        ]
        var out: CFTypeRef?
        let s = SecItemCopyMatching(q as CFDictionary, &out)
        if s == errSecItemNotFound { return nil }
        guard s == errSecSuccess else { throw Failure(status: s) }
        return out as? Data
    }

    static func delete(account: String) throws {
        let q: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: account,
        ]
        let s = SecItemDelete(q as CFDictionary)
        guard s == errSecSuccess || s == errSecItemNotFound else { throw Failure(status: s) }
    }

    /// The key-link cookie of a dev page. Readable after first unlock, so a background refresh can use it.
    static func writeCookie(_ value: String, account: String) {
        try? write(Data(value.utf8), account: account, accessible: kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly)
    }

    static func readCookie(account: String) -> String? {
        ((try? read(account: account)) ?? nil).map { String(decoding: $0, as: UTF8.self) }
    }
}
#endif
