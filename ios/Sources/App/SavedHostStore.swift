import Foundation
import Security

public struct SavedHostRecord: Codable, Equatable {
    public let id: String // lowercase 64-hex fingerprint
    public var name: String
    public var address: String // host:port
    public var invite: String // full lanremote://...
    public var lastUsedAt: TimeInterval
}

/// Persists paired computers (e.g. Tailscale / WireGuard / unattended Windows hosts)
/// in the iOS Keychain so the user only pastes a pairing link once, and the app
/// automatically checks online status on launch for one-tap reconnect.
public final class SavedHostStore {
    private let service = "cn.zj-ai.linzhuo.saved-hosts"
    private let account = "v1"
    private let lock = NSLock()
    private var cache: [SavedHostRecord]?

    public init() {}

    public func list() -> [SavedHostRecord] {
        lock.lock()
        defer { lock.unlock() }
        return loadLocked().sorted { $0.lastUsedAt > $1.lastUsedAt }
    }

    public func upsert(invite rawInvite: String, name: String) -> SavedHostRecord? {
        guard let parsed = try? PairingInvite.parse(rawInvite) else { return nil }
        let cleanName = DiscoveryCodec.cleanName(name) ?? parsed.authority
        let now = Date().timeIntervalSince1970
        lock.lock()
        defer { lock.unlock() }
        var items = loadLocked()
        let record = SavedHostRecord(
            id: parsed.fingerprintHex,
            name: cleanName,
            address: parsed.authority,
            invite: parsed.urlString,
            lastUsedAt: now
        )
        if let idx = items.firstIndex(where: { $0.id == record.id }) {
            let existing = items[idx]
            let chosenName = (cleanName == parsed.authority && existing.name != existing.address)
                ? existing.name
                : cleanName
            items[idx] = SavedHostRecord(
                id: record.id,
                name: chosenName,
                address: record.address,
                invite: record.invite,
                lastUsedAt: now
            )
        } else {
            items.insert(record, at: 0)
            if items.count > 32 {
                items = Array(items.prefix(32))
            }
        }
        saveLocked(items)
        return items.first(where: { $0.id == record.id })
    }

    public func find(id: String) -> SavedHostRecord? {
        let lower = id.lowercased()
        lock.lock()
        defer { lock.unlock() }
        return loadLocked().first(where: { $0.id == lower })
    }

    public func remove(id: String) {
        let lower = id.lowercased()
        lock.lock()
        defer { lock.unlock() }
        var items = loadLocked()
        items.removeAll { $0.id == lower }
        saveLocked(items)
    }

    private func loadLocked() -> [SavedHostRecord] {
        if let cached = cache {
            return cached
        }
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: account,
            kSecReturnData as String: true,
            kSecMatchLimit as String: kSecMatchLimitOne
        ]
        var result: AnyObject?
        let status = SecItemCopyMatching(query as CFDictionary, &result)
        if status == errSecSuccess, let data = result as? Data,
           let decoded = try? JSONDecoder().decode([SavedHostRecord].self, from: data) {
            cache = decoded
            return decoded
        }
        cache = []
        return []
    }

    private func saveLocked(_ items: [SavedHostRecord]) {
        cache = items
        guard let data = try? JSONEncoder().encode(items) else { return }
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: account
        ]
        let attributes: [String: Any] = [
            kSecValueData as String: data,
            kSecAttrAccessible as String: kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly
        ]
        let updated = SecItemUpdate(query as CFDictionary, attributes as CFDictionary)
        if updated == errSecItemNotFound {
            var insert = query
            for (k, v) in attributes { insert[k] = v }
            _ = SecItemAdd(insert as CFDictionary, nil)
        }
    }
}
