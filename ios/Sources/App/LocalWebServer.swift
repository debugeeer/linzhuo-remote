import Foundation
import Network

/// Loopback-only (127.0.0.1) static HTTP server for the bundled viewer assets.
/// Serving the viewer over http://127.0.0.1:<port> guarantees a WebKit Secure Context
/// (window.isSecureContext === true) for RTCPeerConnection, ES modules, and localStorage
/// across iOS 15 through iOS 26 without custom URL scheme quirks.
public final class LocalWebServer {
    private let rootURL: URL
    private let queue = DispatchQueue(label: "cn.zj-ai.linzhuo.web", qos: .userInitiated)
    private var listener: NWListener?
    public private(set) var port: UInt16 = 0

    public init(rootURL: URL) {
        self.rootURL = rootURL.standardizedFileURL
    }

    public func start() throws -> URL {
        let params = NWParameters.tcp
        params.requiredLocalEndpoint = NWEndpoint.hostPort(
            host: NWEndpoint.Host("127.0.0.1"),
            port: .any
        )
        let listener = try NWListener(using: params)
        self.listener = listener

        let ready = DispatchSemaphore(value: 0)
        var startError: Error?
        var signaled = false

        listener.stateUpdateHandler = { [weak self] state in
            switch state {
            case .ready:
                if let p = listener.port?.rawValue {
                    self?.port = p
                }
                if !signaled {
                    signaled = true
                    ready.signal()
                }
            case .failed(let err):
                startError = err
                if !signaled {
                    signaled = true
                    ready.signal()
                }
            default:
                break
            }
        }

        listener.newConnectionHandler = { [weak self] conn in
            self?.handle(connection: conn)
        }

        listener.start(queue: queue)
        if ready.wait(timeout: .now() + 5.0) == .timedOut {
            listener.cancel()
            throw NSError(domain: "LinzhuoWeb", code: 1, userInfo: [NSLocalizedDescriptionKey: "本机界面服务启动超时"])
        }
        if let err = startError {
            listener.cancel()
            throw err
        }
        guard port > 0, let url = URL(string: "http://127.0.0.1:\(port)/index.html") else {
            listener.cancel()
            throw NSError(domain: "LinzhuoWeb", code: 2, userInfo: [NSLocalizedDescriptionKey: "无法分配本机界面端口"])
        }
        return url
    }

    public func stop() {
        listener?.cancel()
        listener = nil
        port = 0
    }

    private func handle(connection: NWConnection) {
        connection.start(queue: queue)
        var received = Data()
        func readHeader() {
            connection.receive(minimumIncompleteLength: 1, maximumLength: 8192) { [weak self] data, _, isComplete, error in
                guard let self = self else {
                    connection.cancel()
                    return
                }
                if let chunk = data, !chunk.isEmpty {
                    received.append(chunk)
                }
                let sep = Data([13, 10, 13, 10])
                if let range = received.range(of: sep) {
                    let head = String(data: received[..<range.lowerBound], encoding: .isoLatin1) ?? ""
                    let response = self.buildResponse(forRequestHeader: head)
                    connection.send(content: response, completion: .contentProcessed { _ in
                        connection.cancel()
                    })
                    return
                }
                if isComplete || error != nil || received.count > 8192 {
                    connection.cancel()
                    return
                }
                readHeader()
            }
        }
        readHeader()
    }

    private func buildResponse(forRequestHeader head: String) -> Data {
        guard let firstLine = head.components(separatedBy: "\r\n").first else {
            return plainError(400, "Bad Request")
        }
        let parts = firstLine.split(separator: " ", omittingEmptySubsequences: true)
        guard parts.count >= 2 else {
            return plainError(400, "Bad Request")
        }
        let method = String(parts[0])
        guard method == "GET" || method == "HEAD" else {
            return plainError(405, "Method Not Allowed")
        }

        let rawTarget = String(parts[1])
        let pathOnly = rawTarget.split(separator: "?", maxSplits: 1).first.map(String.init) ?? "/"
        let cleanPath = pathOnly == "/" ? "/index.html" : pathOnly

        guard Self.isSafeRelativeAssetPath(cleanPath) else {
            return plainError(404, "Not Found")
        }

        let relative = String(cleanPath.dropFirst())
        let fileURL = rootURL.appendingPathComponent(relative).standardizedFileURL
        guard fileURL.path.hasPrefix(rootURL.path + "/"),
              let body = try? Data(contentsOf: fileURL) else {
            return plainError(404, "Not Found")
        }

        let mime = Self.mimeType(for: cleanPath)
        let csp = "default-src 'self'; media-src 'self' blob:; img-src 'self' data:; object-src 'none'; frame-src 'none'; base-uri 'none'; form-action 'none'"
        let header = [
            "HTTP/1.1 200 OK",
            "Content-Type: \(mime)",
            "Content-Length: \(body.count)",
            "Content-Security-Policy: \(csp)",
            "X-Content-Type-Options: nosniff",
            "Cache-Control: no-store",
            "Connection: close",
            "",
            ""
        ].joined(separator: "\r\n")
        var out = Data(header.utf8)
        if method == "GET" {
            out.append(body)
        }
        return out
    }

    private func plainError(_ code: Int, _ reason: String) -> Data {
        let body = Data(reason.utf8)
        let header = [
            "HTTP/1.1 \(code) \(reason)",
            "Content-Type: text/plain; charset=utf-8",
            "Content-Length: \(body.count)",
            "Cache-Control: no-store",
            "Connection: close",
            "",
            ""
        ].joined(separator: "\r\n")
        var out = Data(header.utf8)
        out.append(body)
        return out
    }

    static func isSafeRelativeAssetPath(_ path: String) -> Bool {
        guard path.hasPrefix("/"), !path.contains(".."), !path.contains("\\") else {
            return false
        }
        let pattern = #"^/(?:brand/)?[A-Za-z0-9_-]+\.[A-Za-z0-9]+$"#
        return path.range(of: pattern, options: .regularExpression) != nil
    }

    private static func mimeType(for path: String) -> String {
        switch (path as NSString).pathExtension.lowercased() {
        case "html": return "text/html; charset=utf-8"
        case "js", "mjs": return "text/javascript; charset=utf-8"
        case "css": return "text/css; charset=utf-8"
        case "png": return "image/png"
        case "svg": return "image/svg+xml"
        case "ttf": return "font/ttf"
        case "woff2": return "font/woff2"
        case "json": return "application/json; charset=utf-8"
        case "txt": return "text/plain; charset=utf-8"
        default: return "application/octet-stream"
        }
    }
}
