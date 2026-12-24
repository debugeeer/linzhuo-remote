import Foundation

public enum HTTPWireError: Error, Equatable {
    case invalidHeaderValue
    case malformedResponse
    case bodyTooLarge
}

public struct HTTPWireResponse: Equatable {
    public let status: Int
    public let headers: [String: String]
    public let body: Data
}

/// Minimal strict HTTP/1.1 framing used over TLS 1.3 pinned NWConnection sockets.
public enum HTTPWire {
    public static let maxBodyBytes = 128 * 1024
    public static let maxHeaderBytes = 16 * 1024

    public static func buildPOSTRequest(
        path: String,
        hostHeader: String,
        headers: [(String, String)],
        body: Data
    ) throws -> Data {
        guard path.hasPrefix("/"), !containsCRLF(path), !containsCRLF(hostHeader) else {
            throw HTTPWireError.invalidHeaderValue
        }
        var lines: [String] = [
            "POST \(path) HTTP/1.1",
            "Host: \(hostHeader)",
            "Content-Type: application/json",
            "Content-Length: \(body.count)",
            "Connection: close"
        ]
        for (name, value) in headers {
            guard !containsCRLF(name), !containsCRLF(value), !name.contains(":") else {
                throw HTTPWireError.invalidHeaderValue
            }
            lines.append("\(name): \(value)")
        }
        let head = lines.joined(separator: "\r\n") + "\r\n\r\n"
        var data = Data(head.utf8)
        data.append(body)
        return data
    }

    public static func parseResponse(_ raw: Data) throws -> HTTPWireResponse {
        let separator = Data([13, 10, 13, 10]) // \r\n\r\n
        guard let split = raw.range(of: separator) else {
            throw HTTPWireError.malformedResponse
        }
        let headerData = raw[..<split.lowerBound]
        guard headerData.count <= maxHeaderBytes,
              let headerText = String(data: headerData, encoding: .isoLatin1) else {
            throw HTTPWireError.malformedResponse
        }

        let lines = headerText.components(separatedBy: "\r\n")
        guard let statusLine = lines.first else {
            throw HTTPWireError.malformedResponse
        }
        let statusParts = statusLine.split(separator: " ", maxSplits: 2, omittingEmptySubsequences: true)
        guard statusParts.count >= 2,
              statusParts[0].hasPrefix("HTTP/1."),
              let status = Int(statusParts[1]),
              (100...599).contains(status) else {
            throw HTTPWireError.malformedResponse
        }

        var headers: [String: String] = [:]
        for line in lines.dropFirst() {
            guard let colon = line.firstIndex(of: ":") else {
                throw HTTPWireError.malformedResponse
            }
            let name = line[..<colon].trimmingCharacters(in: .whitespaces).lowercased()
            let value = line[line.index(after: colon)...].trimmingCharacters(in: .whitespaces)
            headers[name] = value
        }

        let rawBody = Data(raw[split.upperBound...])
        let body: Data
        if status == 204 {
            body = Data()
        } else if let te = headers["transfer-encoding"], te.lowercased().contains("chunked") {
            body = try decodeChunked(rawBody)
        } else if let clStr = headers["content-length"] {
            guard let expected = Int(clStr), expected >= 0 else {
                throw HTTPWireError.malformedResponse
            }
            guard expected <= maxBodyBytes else {
                throw HTTPWireError.bodyTooLarge
            }
            guard rawBody.count >= expected else {
                throw HTTPWireError.malformedResponse
            }
            body = Data(rawBody.prefix(expected))
        } else {
            guard rawBody.count <= maxBodyBytes else {
                throw HTTPWireError.bodyTooLarge
            }
            body = rawBody
        }

        return HTTPWireResponse(status: status, headers: headers, body: body)
    }

    private static func decodeChunked(_ raw: Data) throws -> Data {
        var out = Data()
        var idx = raw.startIndex
        let crlf = Data([13, 10])
        while true {
            guard let lineEnd = raw.range(of: crlf, in: idx..<raw.endIndex) else {
                throw HTTPWireError.malformedResponse
            }
            guard let sizeLine = String(data: raw[idx..<lineEnd.lowerBound], encoding: .ascii) else {
                throw HTTPWireError.malformedResponse
            }
            let sizeHex = sizeLine.split(separator: ";", maxSplits: 1).first?.trimmingCharacters(in: .whitespaces) ?? ""
            guard !sizeHex.isEmpty, let chunkSize = Int(sizeHex, radix: 16), chunkSize >= 0 else {
                throw HTTPWireError.malformedResponse
            }
            idx = lineEnd.upperBound
            if chunkSize == 0 {
                break
            }
            guard out.count + chunkSize <= maxBodyBytes else {
                throw HTTPWireError.bodyTooLarge
            }
            guard let chunkEnd = raw.index(idx, offsetBy: chunkSize, limitedBy: raw.endIndex) else {
                throw HTTPWireError.malformedResponse
            }
            out.append(raw[idx..<chunkEnd])
            idx = chunkEnd
            guard let trailingEnd = raw.index(idx, offsetBy: 2, limitedBy: raw.endIndex),
                  raw[idx..<trailingEnd] == crlf else {
                throw HTTPWireError.malformedResponse
            }
            idx = trailingEnd
        }
        return out
    }

    private static func containsCRLF(_ s: String) -> Bool {
        // Check raw UTF-8 bytes because Swift treats "\r\n" as a single grapheme cluster.
        return s.utf8.contains(where: { $0 == 13 || $0 == 10 || $0 == 0 })
    }
}
