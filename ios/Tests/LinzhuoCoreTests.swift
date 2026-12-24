import XCTest
@testable import Linzhuo

final class LinzhuoCoreTests: XCTestCase {
    private let sampleFP = String(repeating: "a", count: 64)
    // 32 zero bytes encoded in strict unpadded Base64URL (43 chars)
    private let sampleToken = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

    func testParseLANAndTailscaleInvites() throws {
        let lan = try PairingInvite.parse("lanremote://192.168.1.20:48731?fp=\(sampleFP)&token=\(sampleToken)")
        XCTAssertEqual(lan.authority, "192.168.1.20:48731")
        XCTAssertEqual(lan.port, 48731)
        XCTAssertEqual(lan.fingerprint.count, 32)
        XCTAssertEqual(try lan.resolveEndpoints(), [ResolvedEndpoint(host: "192.168.1.20", port: 48731, isIPv6: false)])

        let tailscale = try PairingInvite.parse("lanremote://100.64.12.34:48731?fp=\(sampleFP)&token=\(sampleToken)")
        XCTAssertEqual(tailscale.authority, "100.64.12.34:48731")
        XCTAssertEqual(try tailscale.resolveEndpoints(), [ResolvedEndpoint(host: "100.64.12.34", port: 48731, isIPv6: false)])

        let ula = try PairingInvite.parse("lanremote://[fd7a:115c:a1e0::1]:48731?fp=\(sampleFP)&token=\(sampleToken)")
        XCTAssertEqual(ula.authority, "[fd7a:115c:a1e0::1]:48731")
        XCTAssertEqual(try ula.resolveEndpoints(), [ResolvedEndpoint(host: "fd7a:115c:a1e0::1", port: 48731, isIPv6: true)])

        let linkLocal = try PairingInvite.parse("lanremote://[fe80::1%25en0]:48731?fp=\(sampleFP)&token=\(sampleToken)")
        XCTAssertEqual(linkLocal.authority, "[fe80::1%25en0]:48731")
        XCTAssertEqual(try linkLocal.resolveEndpoints(), [ResolvedEndpoint(host: "fe80::1%en0", port: 48731, isIPv6: true)])

        let dns = try PairingInvite.parse("lanremote://my-pc.tailnet.ts.net:48731?fp=\(sampleFP)&token=\(sampleToken)")
        XCTAssertEqual(dns.authority, "my-pc.tailnet.ts.net:48731")
    }

    func testRejectPublicAndMalformedInvites() {
        // Public IPv4 must be rejected
        XCTAssertThrowsError(try PairingInvite.parse("lanremote://8.8.8.8:48731?fp=\(sampleFP)&token=\(sampleToken)"))
        // Outside 100.64.0.0/10 must be rejected
        XCTAssertThrowsError(try PairingInvite.parse("lanremote://100.63.1.1:48731?fp=\(sampleFP)&token=\(sampleToken)"))
        XCTAssertThrowsError(try PairingInvite.parse("lanremote://100.128.0.1:48731?fp=\(sampleFP)&token=\(sampleToken)"))
        // Public IPv6 must be rejected
        XCTAssertThrowsError(try PairingInvite.parse("lanremote://[2001:4860:4860::8888]:48731?fp=\(sampleFP)&token=\(sampleToken)"))
        // IPv6 link-local without zone must be rejected
        XCTAssertThrowsError(try PairingInvite.parse("lanremote://[fe80::1]:48731?fp=\(sampleFP)&token=\(sampleToken)"))
        // Non-canonical trailing Base64URL bits must be rejected ('B' has non-zero unused low bits for 32-byte payload)
        let badToken = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAB"
        XCTAssertThrowsError(try PairingInvite.parse("lanremote://192.168.1.20:48731?fp=\(sampleFP)&token=\(badToken)"))
        // Wrong fingerprint length
        XCTAssertThrowsError(try PairingInvite.parse("lanremote://192.168.1.20:48731?fp=abcd&token=\(sampleToken)"))
    }

    func testWithEndpointOverridePreservesPinAndToken() throws {
        let base = try PairingInvite.parse("lanremote://192.168.1.20:48731?fp=\(sampleFP)&token=\(sampleToken)")
        let overridden = try base.withEndpoint("100.100.1.5:49000")
        XCTAssertEqual(overridden.authority, "100.100.1.5:49000")
        XCTAssertEqual(overridden.fingerprint, base.fingerprint)
        XCTAssertEqual(overridden.token, base.token)
        XCTAssertEqual(overridden.urlString, "lanremote://100.100.1.5:49000?fp=\(sampleFP)&token=\(sampleToken)")
    }

    func testHTTPWireRequestAndResponses() throws {
        let req = try HTTPWire.buildPOSTRequest(
            path: "/connect",
            hostHeader: "100.64.1.2:48731",
            headers: [("Authorization", "Bearer tok"), ("X-Linzhuo-Screen", "1170x2532")],
            body: Data("{\"preset\":\"auto\"}".utf8)
        )
        let text = String(data: req, encoding: .utf8) ?? ""
        XCTAssertTrue(text.hasPrefix("POST /connect HTTP/1.1\r\nHost: 100.64.1.2:48731\r\n"))
        XCTAssertTrue(text.contains("Authorization: Bearer tok\r\n"))
        XCTAssertTrue(text.contains("X-Linzhuo-Screen: 1170x2532\r\n"))

        XCTAssertThrowsError(try HTTPWire.buildPOSTRequest(
            path: "/connect\r\nEvil: 1",
            hostHeader: "127.0.0.1:1",
            headers: [],
            body: Data()
        ))

        let rawResp = Data("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 11\r\n\r\n{\"ok\":true}".utf8)
        let parsed = try HTTPWire.parseResponse(rawResp)
        XCTAssertEqual(parsed.status, 200)
        XCTAssertEqual(String(data: parsed.body, encoding: .utf8), "{\"ok\":true}")

        let chunked = Data("HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n5\r\n{\"a\":\r\n2\r\n1}\r\n0\r\n\r\n".utf8)
        let parsedChunked = try HTTPWire.parseResponse(chunked)
        XCTAssertEqual(String(data: parsedChunked.body, encoding: .utf8), "{\"a\":1}")
    }

    func testX509ValidityDERParsing() {
        // Construct a minimal DER Certificate -> TBSCertificate with UTCTime validity 2025-01-01..2035-01-01
        func tlv(_ tag: UInt8, _ payload: [UInt8]) -> [UInt8] {
            var out: [UInt8] = [tag]
            if payload.count < 128 {
                out.append(UInt8(payload.count))
            } else {
                out.append(0x81)
                out.append(UInt8(payload.count))
            }
            out.append(contentsOf: payload)
            return out
        }
        let version = tlv(0xA0, tlv(0x02, [0x02]))
        let serial = tlv(0x02, [0x01])
        let sigAlg = tlv(0x30, [])
        let issuer = tlv(0x30, [])
        let notBefore = tlv(0x17, Array("250101000000Z".utf8))
        let notAfter = tlv(0x17, Array("350101000000Z".utf8))
        let validity = tlv(0x30, notBefore + notAfter)
        let tbs = tlv(0x30, version + serial + sigAlg + issuer + validity)
        let cert = Data(tlv(0x30, tbs + sigAlg + tlv(0x03, [0x00])))

        let window = X509Validity.extractValidity(from: cert)
        XCTAssertNotNil(window)
        let mid2026 = Date(timeIntervalSince1970: 1782864000) // 2026-07-01 UTC
        let before2024 = Date(timeIntervalSince1970: 1704067200) // 2024-01-01 UTC
        XCTAssertTrue(window?.contains(mid2026) == true)
        XCTAssertTrue(window?.contains(before2024) == false)

        XCTAssertTrue(X509Validity.constantTimeEqual(Data([1, 2, 3]), Data([1, 2, 3])))
        XCTAssertFalse(X509Validity.constantTimeEqual(Data([1, 2, 3]), Data([1, 2, 4])))
    }

    func testDiscoveryCodecAndPeerTable() {
        let json = """
        {"protocol":"lanremote","version":1,"name":"我的主力机","fingerprint":"\(sampleFP.uppercased())","port":48731,"mac":"AA:BB:CC:DD:EE:FF"}
        """
        let dev = DiscoveryCodec.decode(packet: Data(json.utf8), senderIP: "192.168.1.50")
        XCTAssertNotNil(dev)
        XCTAssertEqual(dev?.id, sampleFP)
        XCTAssertEqual(dev?.address, "192.168.1.50:48731")
        XCTAssertEqual(dev?.mac, "aa:bb:cc:dd:ee:ff")

        // Public sender IP rejected
        XCTAssertNil(DiscoveryCodec.decode(packet: Data(json.utf8), senderIP: "1.1.1.1"))

        let table = DiscoveredPeerTable()
        XCTAssertTrue(table.update(device: dev!, now: 100.0))
        XCTAssertEqual(table.sortedDevices(now: 110.0).count, 1)
        // Expired after 14s
        XCTAssertEqual(table.sortedDevices(now: 115.0).count, 0)
    }

    func testDiagnosticsSanitizesTokens() {
        let log = DiagnosticsLog(capacity: 20)
        log.record(
            level: "INFO",
            tag: "test",
            message: "lanremote://100.64.1.2:48731?fp=\(sampleFP)&token=SECRET_TOKEN_12345 Authorization: Bearer TOP_SECRET_999"
        )
        let exported = log.export(headerLines: ["Header"])
        XCTAssertFalse(exported.contains("SECRET_TOKEN_12345"))
        XCTAssertFalse(exported.contains("TOP_SECRET_999"))
        XCTAssertTrue(exported.contains("token=[REDACTED]"))
        XCTAssertTrue(exported.contains("Bearer [REDACTED]"))
    }
}
