import Foundation

/// Minimal DER X.509 validity parser and constant-time equality helper.
/// Matches Go's VerifyConnection: exact SHA-256 leaf fingerprint match + certificate validity window.
public enum X509Validity {
    public struct Window: Equatable {
        public let notBefore: Date
        public let notAfter: Date

        public func contains(_ date: Date) -> Bool {
            return date >= notBefore && date <= notAfter
        }
    }

    public static func constantTimeEqual(_ lhs: Data, _ rhs: Data) -> Bool {
        guard lhs.count == rhs.count else { return false }
        var diff: UInt8 = 0
        for (a, b) in zip(lhs, rhs) {
            diff |= (a ^ b)
        }
        return diff == 0
    }

    /// Extracts (notBefore, notAfter) from a DER-encoded X.509 Certificate.
    public static func extractValidity(from derCertificate: Data) -> Window? {
        var reader = DERReader(derCertificate)
        // Certificate ::= SEQUENCE { tbsCertificate, signatureAlgorithm, signatureValue }
        guard var certSeq = reader.readSequence() else { return nil }
        // TBSCertificate ::= SEQUENCE {
        //   [0] EXPLICIT version OPTIONAL,
        //   serialNumber INTEGER,
        //   signature AlgorithmIdentifier,
        //   issuer Name,
        //   validity Validity, ...
        // }
        guard var tbs = certSeq.readSequence() else { return nil }

        // Optional [0] EXPLICIT version (tag 0xA0)
        if tbs.peekTag() == 0xA0 {
            guard tbs.skipElement() else { return nil }
        }
        // serialNumber (INTEGER 0x02)
        guard tbs.skipElement(expectedTag: 0x02) else { return nil }
        // signature (SEQUENCE 0x30)
        guard tbs.skipElement(expectedTag: 0x30) else { return nil }
        // issuer (SEQUENCE 0x30)
        guard tbs.skipElement(expectedTag: 0x30) else { return nil }
        // validity (SEQUENCE 0x30)
        guard var validity = tbs.readSequence() else { return nil }

        guard let notBefore = validity.readASN1Time(),
              let notAfter = validity.readASN1Time(),
              validity.isAtEnd else {
            return nil
        }
        return Window(notBefore: notBefore, notAfter: notAfter)
    }

    private struct DERReader {
        private let bytes: [UInt8]
        private var offset: Int = 0

        init(_ data: Data) {
            self.bytes = Array(data)
        }

        private init(slice: ArraySlice<UInt8>) {
            self.bytes = Array(slice)
        }

        var isAtEnd: Bool { offset == bytes.count }

        func peekTag() -> UInt8? {
            guard offset < bytes.count else { return nil }
            return bytes[offset]
        }

        mutating func readTLV() -> (tag: UInt8, content: ArraySlice<UInt8>)? {
            guard offset < bytes.count else { return nil }
            let tag = bytes[offset]
            offset += 1
            guard offset < bytes.count else { return nil }
            let firstLen = bytes[offset]
            offset += 1

            let length: Int
            if firstLen & 0x80 == 0 {
                length = Int(firstLen)
            } else {
                let count = Int(firstLen & 0x7F)
                guard count > 0, count <= 4, offset + count <= bytes.count else { return nil }
                var acc = 0
                for i in 0..<count {
                    acc = (acc << 8) | Int(bytes[offset + i])
                }
                offset += count
                length = acc
            }
            guard length >= 0, offset + length <= bytes.count else { return nil }
            let content = bytes[offset..<(offset + length)]
            offset += length
            return (tag, content)
        }

        mutating func readSequence() -> DERReader? {
            guard let tlv = readTLV(), tlv.tag == 0x30 else { return nil }
            return DERReader(slice: tlv.content)
        }

        mutating func skipElement(expectedTag: UInt8? = nil) -> Bool {
            guard let tlv = readTLV() else { return false }
            if let expected = expectedTag, tlv.tag != expected { return false }
            return true
        }

        mutating func readASN1Time() -> Date? {
            guard let tlv = readTLV() else { return nil }
            guard let text = String(bytes: tlv.content, encoding: .ascii) else { return nil }
            switch tlv.tag {
            case 0x17: // UTCTime: YYMMDDHHMMSSZ
                return parseUTCTime(text)
            case 0x18: // GeneralizedTime: YYYYMMDDHHMMSSZ
                return parseGeneralizedTime(text)
            default:
                return nil
            }
        }

        private func parseUTCTime(_ text: String) -> Date? {
            // Standard X.509 DER UTCTime is 13 chars: YYMMDDHHMMSSZ
            guard text.count == 13, text.hasSuffix("Z") else { return nil }
            let digits = text.dropLast()
            guard digits.allSatisfy({ $0.isASCII && $0.isNumber }) else { return nil }
            guard let yy = Int(digits.prefix(2)),
                  let month = Int(digits.dropFirst(2).prefix(2)),
                  let day = Int(digits.dropFirst(4).prefix(2)),
                  let hour = Int(digits.dropFirst(6).prefix(2)),
                  let minute = Int(digits.dropFirst(8).prefix(2)),
                  let second = Int(digits.dropFirst(10).prefix(2)) else {
                return nil
            }
            // RFC 5280: 00-49 -> 2000-2049, 50-99 -> 1950-1999
            let year = yy >= 50 ? (1900 + yy) : (2000 + yy)
            return makeUTCDate(year: year, month: month, day: day, hour: hour, minute: minute, second: second)
        }

        private func parseGeneralizedTime(_ text: String) -> Date? {
            // Standard X.509 DER GeneralizedTime is 15 chars: YYYYMMDDHHMMSSZ
            guard text.count == 15, text.hasSuffix("Z") else { return nil }
            let digits = text.dropLast()
            guard digits.allSatisfy({ $0.isASCII && $0.isNumber }) else { return nil }
            guard let year = Int(digits.prefix(4)),
                  let month = Int(digits.dropFirst(4).prefix(2)),
                  let day = Int(digits.dropFirst(6).prefix(2)),
                  let hour = Int(digits.dropFirst(8).prefix(2)),
                  let minute = Int(digits.dropFirst(10).prefix(2)),
                  let second = Int(digits.dropFirst(12).prefix(2)) else {
                return nil
            }
            return makeUTCDate(year: year, month: month, day: day, hour: hour, minute: minute, second: second)
        }

        private func makeUTCDate(year: Int, month: Int, day: Int, hour: Int, minute: Int, second: Int) -> Date? {
            guard (1...12).contains(month), (1...31).contains(day),
                  (0...23).contains(hour), (0...59).contains(minute), (0...60).contains(second) else {
                return nil
            }
            var comps = DateComponents()
            comps.calendar = Calendar(identifier: .gregorian)
            comps.timeZone = TimeZone(secondsFromGMT: 0)
            comps.year = year
            comps.month = month
            comps.day = day
            comps.hour = hour
            comps.minute = minute
            comps.second = second
            return comps.date
        }
    }
}
