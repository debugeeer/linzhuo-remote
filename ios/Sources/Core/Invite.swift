import Foundation
import Darwin

public enum PairingError: LocalizedError, Equatable {
    case invalidInvite
    case invalidEndpoint
    case unresolvableHost(String)

    public var errorDescription: String? {
        switch self {
        case .invalidInvite:
            return "配对链接无效，请完整复制被控电脑显示的链接"
        case .invalidEndpoint:
            return "请填写私有 IPv4、IPv6 或主机名及端口，例如 100.64.1.20:48731 或 [fd00::20]:48731"
        case .unresolvableHost(let detail):
            return detail
        }
    }
}

public struct ResolvedEndpoint: Equatable, Hashable {
    public let host: String
    public let port: UInt16
    public let isIPv6: Bool

    public var authority: String {
        if isIPv6 {
            return "[\(host)]:\(port)"
        }
        return "\(host):\(port)"
    }
}

/// Exact Swift counterpart of internal/pairing/pairing.go and internal/pairing/network.go.
public struct PairingInvite: Equatable {
    public enum Target: Equatable {
        case ipv4(String)
        case ipv6(String, zone: String?) // address without zone, optional zone name
        case hostname(String)
    }

    public let target: Target
    public let port: UInt16
    public let fingerprint: Data // 32 bytes SHA-256
    public let fingerprintHex: String // 64 lowercase hex chars
    public let token: String // 43-char unpadded Base64URL encoding 32 bytes

    public init(target: Target, port: UInt16, fingerprint: Data, token: String) throws {
        guard port > 0, fingerprint.count == 32 else {
            throw PairingError.invalidInvite
        }
        self.target = target
        self.port = port
        self.fingerprint = fingerprint
        self.fingerprintHex = fingerprint.map { String(format: "%02x", $0) }.joined()
        self.token = token
    }

    public var authority: String {
        switch target {
        case .ipv4(let ip):
            return "\(ip):\(port)"
        case .ipv6(let ip, let zone):
            if let zone = zone, !zone.isEmpty {
                let encodedZone = Self.percentEncodeZone(zone)
                return "[\(ip)%25\(encodedZone)]:\(port)"
            }
            return "[\(ip)]:\(port)"
        case .hostname(let host):
            return "\(host):\(port)"
        }
    }

    public var urlString: String {
        return "lanremote://\(authority)?fp=\(fingerprintHex)&token=\(token)"
    }

    /// Parses a full `lanremote://host:port?fp=<64hex>&token=<43b64url>` invite.
    public static func parse(_ raw: String) throws -> PairingInvite {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard trimmed.count <= 2048 else {
            throw PairingError.invalidInvite
        }
        guard trimmed.lowercased().hasPrefix("lanremote://") else {
            throw PairingError.invalidInvite
        }
        let remainder = String(trimmed.dropFirst("lanremote://".count))
        guard !remainder.contains("#"), !remainder.contains("@") else {
            throw PairingError.invalidInvite
        }
        guard let qIndex = remainder.firstIndex(of: "?") else {
            throw PairingError.invalidInvite
        }
        let hostPort = String(remainder[..<qIndex])
        let query = String(remainder[remainder.index(after: qIndex)...])
        guard !hostPort.contains("/"), !query.contains("?") else {
            throw PairingError.invalidInvite
        }

        let (target, port) = try parseEndpoint(hostPort)

        let pairs = query.split(separator: "&", omittingEmptySubsequences: false)
        guard pairs.count == 2 else {
            throw PairingError.invalidInvite
        }
        var fpRaw: String?
        var tokenRaw: String?
        for pair in pairs {
            guard let eq = pair.firstIndex(of: "=") else {
                throw PairingError.invalidInvite
            }
            let key = String(pair[..<eq])
            let val = String(pair[pair.index(after: eq)...])
            if key == "fp" {
                if fpRaw != nil { throw PairingError.invalidInvite }
                fpRaw = val
            } else if key == "token" {
                if tokenRaw != nil { throw PairingError.invalidInvite }
                tokenRaw = val
            } else {
                throw PairingError.invalidInvite
            }
        }

        guard let fpString = fpRaw, let fpData = decodeFingerprint(fpString),
              let token = tokenRaw, isValidBearerToken(token) else {
            throw PairingError.invalidInvite
        }
        return try PairingInvite(target: target, port: port, fingerprint: fpData, token: token)
    }

    /// Replaces the target host:port while preserving the pinned certificate fingerprint and bearer token.
    public func withEndpoint(_ raw: String) throws -> PairingInvite {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        if trimmed.isEmpty {
            return self
        }
        let (newTarget, newPort) = try Self.parseEndpoint(trimmed)
        return try PairingInvite(target: newTarget, port: newPort, fingerprint: fingerprint, token: token)
    }

    /// Resolves the target into one or more checked local/private/overlay numeric endpoints.
    public func resolveEndpoints() throws -> [ResolvedEndpoint] {
        switch target {
        case .ipv4(let ip):
            guard Self.isLocalIPv4(ip) else { throw PairingError.invalidEndpoint }
            return [ResolvedEndpoint(host: ip, port: port, isIPv6: false)]
        case .ipv6(let ip, let zone):
            guard Self.isLocalIPv6(ip, hasZone: zone != nil && !(zone?.isEmpty ?? true)) else {
                throw PairingError.invalidEndpoint
            }
            let full = (zone != nil && !zone!.isEmpty) ? "\(ip)%\(zone!)" : ip
            return [ResolvedEndpoint(host: full, port: port, isIPv6: true)]
        case .hostname(let hostname):
            return try Self.resolveLocalHostname(hostname, port: port)
        }
    }

    // MARK: - Endpoint Parsing & Address Validation

    public static func parseEndpoint(_ raw: String) throws -> (Target, UInt16) {
        let text = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !text.isEmpty, text.count <= 320 else {
            throw PairingError.invalidEndpoint
        }

        // Bracketed IPv6 literal: [fd7a:...]:48731 or [fe80::1%25en0]:48731
        if text.hasPrefix("[") {
            guard let closeBracket = text.firstIndex(of: "]") else {
                throw PairingError.invalidEndpoint
            }
            let afterBracket = text.index(after: closeBracket)
            guard afterBracket < text.endIndex, text[afterBracket] == ":" else {
                throw PairingError.invalidEndpoint
            }
            let portStr = String(text[text.index(after: afterBracket)...])
            guard let port = parseStrictPort(portStr) else {
                throw PairingError.invalidEndpoint
            }
            let inner = String(text[text.index(after: text.startIndex)..<closeBracket])
            guard !inner.isEmpty else {
                throw PairingError.invalidEndpoint
            }

            let addrPart: String
            let zonePart: String?
            if let pctRange = inner.range(of: "%25", options: .caseInsensitive) {
                addrPart = String(inner[..<pctRange.lowerBound])
                let rawZone = String(inner[pctRange.upperBound...])
                guard let decoded = rawZone.removingPercentEncoding, isValidZone(decoded) else {
                    throw PairingError.invalidEndpoint
                }
                zonePart = decoded
            } else if let pct = inner.firstIndex(of: "%") {
                addrPart = String(inner[..<pct])
                let rawZone = String(inner[inner.index(after: pct)...])
                guard isValidZone(rawZone) else {
                    throw PairingError.invalidEndpoint
                }
                zonePart = rawZone
            } else {
                addrPart = inner
                zonePart = nil
            }

            if let unmapped = unmapIPv4FromIPv6(addrPart) {
                guard zonePart == nil, isLocalIPv4(unmapped) else {
                    throw PairingError.invalidEndpoint
                }
                return (.ipv4(unmapped), port)
            }
            guard let canonical = canonicalIPv6(addrPart),
                  isLocalIPv6(canonical, hasZone: zonePart != nil) else {
                throw PairingError.invalidEndpoint
            }
            return (.ipv6(canonical, zone: zonePart), port)
        }

        // Non-bracketed host:port (IPv4 or DNS hostname)
        guard let lastColon = text.lastIndex(of: ":") else {
            throw PairingError.invalidEndpoint
        }
        let hostPart = String(text[..<lastColon])
        let portPart = String(text[text.index(after: lastColon)...])
        guard !hostPart.contains(":"), let port = parseStrictPort(portPart) else {
            throw PairingError.invalidEndpoint
        }

        if isIPv4Literal(hostPart) {
            guard isLocalIPv4(hostPart) else {
                throw PairingError.invalidEndpoint
            }
            return (.ipv4(hostPart), port)
        }

        let lower = hostPart.lowercased()
        guard isValidDNSName(lower) else {
            throw PairingError.invalidEndpoint
        }
        return (.hostname(lower), port)
    }

    public static func decodeFingerprint(_ hex: String) -> Data? {
        guard hex.count == 64 else { return nil }
        var bytes = Data()
        bytes.reserveCapacity(32)
        var idx = hex.startIndex
        while idx < hex.endIndex {
            let next = hex.index(idx, offsetBy: 2)
            let pair = hex[idx..<next]
            guard pair.allSatisfy({ $0.isHexDigit }), let byte = UInt8(pair, radix: 16) else {
                return nil
            }
            bytes.append(byte)
            idx = next
        }
        return bytes.count == 32 ? bytes : nil
    }

    public static func isValidBearerToken(_ token: String) -> Bool {
        guard token.count == 43 else { return false }
        for scalar in token.unicodeScalars {
            let v = scalar.value
            let ok = (v >= 65 && v <= 90) || (v >= 97 && v <= 122) || (v >= 48 && v <= 57) || v == 45 || v == 95
            if !ok { return false }
        }
        let standard = token
            .replacingOccurrences(of: "-", with: "+")
            .replacingOccurrences(of: "_", with: "/") + "="
        guard let decoded = Data(base64Encoded: standard), decoded.count == 32 else {
            return false
        }
        // Strict canonical check (reject non-zero trailing pad bits, matching Go RawURLEncoding.Strict).
        let reencoded = decoded.base64EncodedString()
            .replacingOccurrences(of: "+", with: "-")
            .replacingOccurrences(of: "/", with: "_")
            .replacingOccurrences(of: "=", with: "")
        return reencoded == token
    }

    public static func isIPv4Literal(_ host: String) -> Bool {
        let parts = host.split(separator: ".", omittingEmptySubsequences: false)
        guard parts.count == 4 else { return false }
        for part in parts {
            guard !part.isEmpty, part.count <= 3 else { return false }
            if part.count > 1 && part.first == "0" { return false }
            guard part.allSatisfy({ $0.isASCII && $0.isNumber }),
                  let val = Int(part), val >= 0 && val <= 255 else {
                return false
            }
        }
        return true
    }

    /// Matches Go's pairing.IsLocal for IPv4:
    /// RFC1918 (10/8, 172.16/12, 192.168/16), loopback (127/8), link-local (169.254/16),
    /// and RFC6598 / Tailscale CGNAT overlay (100.64.0.0/10).
    public static func isLocalIPv4(_ ip: String) -> Bool {
        guard isIPv4Literal(ip) else { return false }
        let octets = ip.split(separator: ".").compactMap { Int($0) }
        guard octets.count == 4 else { return false }
        let a = octets[0]
        let b = octets[1]
        if a == 10 { return true }
        if a == 127 { return true }
        if a == 172 && b >= 16 && b <= 31 { return true }
        if a == 192 && b == 168 { return true }
        if a == 169 && b == 254 { return true }
        if a == 100 && b >= 64 && b <= 127 { return true }
        return false
    }

    /// True for RFC1918 / link-local LAN IPv4 (used for UDP 48732 discovery packets).
    public static func isDirectLANIPv4(_ ip: String) -> Bool {
        guard isLocalIPv4(ip) else { return false }
        return !ip.hasPrefix("127.")
    }

    public static func isLocalIPv6(_ ip: String, hasZone: Bool) -> Bool {
        var addr = in6_addr()
        guard ip.withCString({ inet_pton(AF_INET6, $0, &addr) }) == 1 else {
            return false
        }
        let bytes = withUnsafeBytes(of: &addr) { Array($0) }
        guard bytes.count == 16 else { return false }

        // Loopback ::1
        let isLoopback = bytes[0..<15].allSatisfy({ $0 == 0 }) && bytes[15] == 1
        if isLoopback { return true }

        // Unique Local Address (ULA) fc00::/7 (includes Tailscale fd7a:115c:a1e0::/48)
        if (bytes[0] & 0xfe) == 0xfc {
            return true
        }

        // Link-local unicast fe80::/10 requires explicit zone on literals
        if bytes[0] == 0xfe && (bytes[1] & 0xc0) == 0x80 {
            return hasZone
        }
        return false
    }

    private static func canonicalIPv6(_ ip: String) -> String? {
        var addr = in6_addr()
        guard ip.withCString({ inet_pton(AF_INET6, $0, &addr) }) == 1 else {
            return nil
        }
        var buf = [CChar](repeating: 0, count: Int(INET6_ADDRSTRLEN))
        guard inet_ntop(AF_INET6, &addr, &buf, socklen_t(buf.count)) != nil else {
            return nil
        }
        return String(cString: buf)
    }

    private static func unmapIPv4FromIPv6(_ ip: String) -> String? {
        var addr = in6_addr()
        guard ip.withCString({ inet_pton(AF_INET6, $0, &addr) }) == 1 else {
            return nil
        }
        let bytes = withUnsafeBytes(of: &addr) { Array($0) }
        guard bytes.count == 16 else { return nil }
        let isV4Mapped = bytes[0..<10].allSatisfy({ $0 == 0 }) && bytes[10] == 0xff && bytes[11] == 0xff
        guard isV4Mapped else { return nil }
        return "\(bytes[12]).\(bytes[13]).\(bytes[14]).\(bytes[15])"
    }

    public static func isValidDNSName(_ raw: String) -> Bool {
        var host = raw
        if host.hasSuffix(".") {
            host.removeLast()
        }
        guard !host.isEmpty, host.count <= 253 else { return false }
        let labels = host.split(separator: ".", omittingEmptySubsequences: false)
        // Reject pure numeric TLD / malformed IPv4 like "999.999.999.999"
        if labels.allSatisfy({ $0.allSatisfy({ $0.isASCII && $0.isNumber }) }) {
            return false
        }
        for label in labels {
            guard !label.isEmpty, label.count <= 63 else { return false }
            if label.first == "-" || label.last == "-" { return false }
            for ch in label.unicodeScalars {
                let v = ch.value
                let ok = (v >= 97 && v <= 122) || (v >= 65 && v <= 90) || (v >= 48 && v <= 57) || v == 45
                if !ok { return false }
            }
        }
        return true
    }

    private static func parseStrictPort(_ text: String) -> UInt16? {
        guard !text.isEmpty, text.count <= 5, text.allSatisfy({ $0.isASCII && $0.isNumber }) else {
            return nil
        }
        if text.count > 1 && text.first == "0" { return nil }
        guard let value = UInt16(text), value > 0 else { return nil }
        return value
    }

    private static func isValidZone(_ zone: String) -> Bool {
        guard !zone.isEmpty, zone.count <= 32 else { return false }
        return zone.unicodeScalars.allSatisfy { scalar in
            let v = scalar.value
            return (v >= 65 && v <= 90) || (v >= 97 && v <= 122) || (v >= 48 && v <= 57)
                || v == 45 || v == 46 || v == 95
        }
    }

    private static func percentEncodeZone(_ zone: String) -> String {
        var allowed = CharacterSet.alphanumerics
        allowed.insert(charactersIn: "-._~")
        return zone.addingPercentEncoding(withAllowedCharacters: allowed) ?? zone
    }

    private static func resolveLocalHostname(_ hostname: String, port: UInt16) throws -> [ResolvedEndpoint] {
        var hints = addrinfo()
        hints.ai_family = AF_UNSPEC
        hints.ai_socktype = SOCK_STREAM
        var resultPtr: UnsafeMutablePointer<addrinfo>?
        let rc = getaddrinfo(hostname, String(port), &hints, &resultPtr)
        guard rc == 0, let first = resultPtr else {
            throw PairingError.unresolvableHost("无法解析主机名 \(hostname)")
        }
        defer { freeaddrinfo(first) }

        var endpoints: [ResolvedEndpoint] = []
        var seen = Set<String>()
        var current: UnsafeMutablePointer<addrinfo>? = first
        while let ptr = current {
            let info = ptr.pointee
            if info.ai_family == AF_INET, let sa = info.ai_addr {
                var sin = sa.withMemoryRebound(to: sockaddr_in.self, capacity: 1) { $0.pointee }
                var buf = [CChar](repeating: 0, count: Int(INET_ADDRSTRLEN))
                if inet_ntop(AF_INET, &sin.sin_addr, &buf, socklen_t(buf.count)) != nil {
                    let ip = String(cString: buf)
                    if isLocalIPv4(ip) && !ip.hasPrefix("127.") && seen.insert(ip).inserted {
                        endpoints.append(ResolvedEndpoint(host: ip, port: port, isIPv6: false))
                    }
                }
            } else if info.ai_family == AF_INET6, let sa = info.ai_addr {
                var sin6 = sa.withMemoryRebound(to: sockaddr_in6.self, capacity: 1) { $0.pointee }
                var buf = [CChar](repeating: 0, count: Int(INET6_ADDRSTRLEN))
                if inet_ntop(AF_INET6, &sin6.sin6_addr, &buf, socklen_t(buf.count)) != nil {
                    let ip = String(cString: buf)
                    if let unmapped = unmapIPv4FromIPv6(ip) {
                        if isLocalIPv4(unmapped) && !unmapped.hasPrefix("127.") && seen.insert(unmapped).inserted {
                            endpoints.append(ResolvedEndpoint(host: unmapped, port: port, isIPv6: false))
                        }
                    } else if isLocalIPv6(ip, hasZone: false) && ip != "::1" && seen.insert(ip).inserted {
                        endpoints.append(ResolvedEndpoint(host: ip, port: port, isIPv6: true))
                    }
                }
            }
            if endpoints.count >= 8 { break }
            current = info.ai_next
        }
        guard !endpoints.isEmpty else {
            throw PairingError.unresolvableHost("主机名未解析到可用的私有网络地址")
        }
        return endpoints
    }
}
