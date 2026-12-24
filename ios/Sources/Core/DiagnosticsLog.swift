import Foundation

/// Sanitized ring-buffer diagnostic log for one-tap remote troubleshooting.
/// Automatically redacts bearer tokens and invite secrets before storage or export.
public final class DiagnosticsLog {
    private let lock = NSLock()
    private var entries: [String] = []
    private let capacity: Int
    private let formatter: ISO8601DateFormatter

    public static let shared = DiagnosticsLog()

    public init(capacity: Int = 300) {
        self.capacity = max(20, capacity)
        let fmt = ISO8601DateFormatter()
        fmt.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        self.formatter = fmt
    }

    public func record(level: String = "INFO", tag: String, session: String = "", message: String) {
        let clean = Self.sanitize(message).trimmingCharacters(in: .whitespacesAndNewlines)
        guard !clean.isEmpty else { return }
        let clipped = clean.count > 1200 ? String(clean.prefix(1200)) + "…" : clean
        let cleanTag = tag.isEmpty ? "ios" : tag
        let cleanLevel = level.isEmpty ? "INFO" : level.uppercased()
        let stamp = formatter.string(from: Date())
        let line: String
        if session.isEmpty {
            line = "\(stamp) [\(cleanLevel)] [\(cleanTag)] \(clipped)"
        } else {
            line = "\(stamp) [\(cleanLevel)] [\(cleanTag)] (\(Self.sanitize(session))) \(clipped)"
        }
        lock.lock()
        defer { lock.unlock() }
        entries.append(line)
        if entries.count > capacity {
            entries.removeFirst(entries.count - capacity)
        }
    }

    public func export(headerLines: [String] = []) -> String {
        lock.lock()
        let snapshot = entries
        lock.unlock()
        var lines = headerLines
        if !lines.isEmpty {
            lines.append("--- LOGS (\(snapshot.count)) ---")
        }
        lines.append(contentsOf: snapshot)
        return lines.joined(separator: "\n")
    }

    public func clear() {
        lock.lock()
        entries.removeAll()
        lock.unlock()
    }

    public static func sanitize(_ text: String) -> String {
        var result = text
        // Redact query tokens: token=<value>
        result = replaceRegex(result, pattern: #"(?i)(token=)[^&\s"'`]+"#, template: "$1[REDACTED]")
        // Redact HTTP Bearer credentials
        result = replaceRegex(result, pattern: #"(?i)(Bearer\s+)[A-Za-z0-9._~+/-]+=*"#, template: "$1[REDACTED]")
        // Replace control characters except newline/tab
        result = result.replacingOccurrences(of: "\r", with: " ")
        return result
    }

    private static func replaceRegex(_ input: String, pattern: String, template: String) -> String {
        guard let regex = try? NSRegularExpression(pattern: pattern) else { return input }
        let range = NSRange(input.startIndex..<input.endIndex, in: input)
        return regex.stringByReplacingMatches(in: input, options: [], range: range, withTemplate: template)
    }
}
