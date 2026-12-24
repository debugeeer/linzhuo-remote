import Foundation

public struct DiscoveredDevice: Equatable {
    public let id: String // lowercase 64-char SHA-256 fingerprint
    public let name: String
    public let ip: String
    public let port: UInt16
    public let mac: String

    public var address: String { "\(ip):\(port)" }

    public func jsonObject() -> [String: Any] {
        var obj: [String: Any] = [
            "id": id,
            "name": name,
            "address": address
        ]
        if !mac.isEmpty {
            obj["mac"] = mac
        }
        return obj
    }
}

/// Decodes UDP 48732 discovery packets matching internal/discovery/discovery.go.
public enum DiscoveryCodec {
    public static let port: UInt16 = 48732
    public static let maxPacketSize = 768
    public static let expiryInterval: TimeInterval = 14.0
    public static let maxDevices = 64

    public static func decode(packet: Data, senderIP: String) -> DiscoveredDevice? {
        guard !packet.isEmpty, packet.count <= maxPacketSize,
              PairingInvite.isDirectLANIPv4(senderIP) else {
            return nil
        }
        guard let object = try? JSONSerialization.jsonObject(with: packet) as? [String: Any] else {
            return nil
        }
        guard (object["protocol"] as? String) == "lanremote",
              let version = object["version"] as? Int, version == 1,
              let rawName = object["name"] as? String,
              let clean = cleanName(rawName),
              let rawFP = object["fingerprint"] as? String,
              PairingInvite.decodeFingerprint(rawFP) != nil,
              let rawPort = object["port"] as? Int,
              rawPort >= 1 && rawPort <= 65535 else {
            return nil
        }
        let mac = cleanMAC(object["mac"] as? String)
        return DiscoveredDevice(
            id: rawFP.lowercased(),
            name: clean,
            ip: senderIP,
            port: UInt16(rawPort),
            mac: mac
        )
    }

    public static func cleanName(_ raw: String) -> String? {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty, trimmed.unicodeScalars.count <= 64 else {
            return nil
        }
        for scalar in trimmed.unicodeScalars {
            let cat = scalar.properties.generalCategory
            if cat == .control || cat == .format || cat == .surrogate {
                return nil
            }
        }
        return trimmed
    }

    public static func sanitizeLocalDeviceName(_ raw: String?) -> String {
        guard let raw = raw else { return "iPhone / iPad" }
        var scalars: [UnicodeScalar] = []
        scalars.reserveCapacity(64)
        for scalar in raw.trimmingCharacters(in: .whitespacesAndNewlines).unicodeScalars {
            let cat = scalar.properties.generalCategory
            if cat == .control || cat == .format || cat == .surrogate {
                continue
            }
            scalars.append(scalar)
            if scalars.count >= 64 { break }
        }
        let candidate = String(String.UnicodeScalarView(scalars))
        return cleanName(candidate) ?? "iPhone / iPad"
    }

    private static func cleanMAC(_ raw: String?) -> String {
        guard let raw = raw?.trimmingCharacters(in: .whitespacesAndNewlines), !raw.isEmpty else {
            return ""
        }
        let parts = raw.split(separator: ":", omittingEmptySubsequences: false)
        guard parts.count == 6,
              parts.allSatisfy({ $0.count == 2 && $0.allSatisfy({ $0.isHexDigit }) }) else {
            return ""
        }
        return raw.lowercased()
    }
}

/// Time-expiring peer cache matching internal/discovery and Android NearbyDiscovery.Peers.
public final class DiscoveredPeerTable {
    private struct Entry {
        let device: DiscoveredDevice
        let seenAt: TimeInterval
    }

    private var entries: [String: Entry] = [:]

    public init() {}

    @discardableResult
    public func expire(now: TimeInterval) -> Bool {
        let before = entries.count
        entries = entries.filter { now - $0.value.seenAt < DiscoveryCodec.expiryInterval }
        return entries.count != before
    }

    @discardableResult
    public func update(device: DiscoveredDevice, now: TimeInterval) -> Bool {
        let expired = expire(now: now)
        let old = entries[device.id]
        if old == nil && entries.count >= DiscoveryCodec.maxDevices {
            return expired
        }
        entries[device.id] = Entry(device: device, seenAt: now)
        return expired || old?.device != device
    }

    public func find(id: String, now: TimeInterval) -> DiscoveredDevice? {
        expire(now: now)
        return entries[id.lowercased()]?.device
    }

    public func sortedDevices(now: TimeInterval) -> [DiscoveredDevice] {
        expire(now: now)
        return entries.values.map(\.device).sorted { lhs, rhs in
            if lhs.name == rhs.name {
                return lhs.id < rhs.id
            }
            return lhs.name < rhs.name
        }
    }
}
