import Foundation
import Darwin

/// Passive UDP 48732 LAN discovery listener matching internal/discovery/discovery.go.
/// Gracefully reports a non-fatal error when multicast/broadcast permission is unavailable
/// (e.g., sideloaded without Apple's multicast entitlement) so pairing links still work.
public final class NearbyDiscovery {
    private let lock = NSLock()
    private let table = DiscoveredPeerTable()
    private var running = false
    private var socketFD: Int32 = -1
    private var lastError: String = ""
    private let queue = DispatchQueue(label: "cn.zj-ai.linzhuo.discovery", qos: .utility)

    public init() {}

    public func start() {
        lock.lock()
        if running {
            lock.unlock()
            return
        }
        running = true
        lock.unlock()
        queue.async { [weak self] in
            self?.runLoop()
        }
    }

    public func stop() {
        lock.lock()
        running = false
        let fd = socketFD
        socketFD = -1
        lock.unlock()
        if fd >= 0 {
            close(fd)
        }
    }

    public func errorMessage() -> String {
        lock.lock()
        defer { lock.unlock() }
        return lastError
    }

    public func find(id: String) -> DiscoveredDevice? {
        lock.lock()
        defer { lock.unlock() }
        return table.find(id: id, now: ProcessInfo.processInfo.systemUptime)
    }

    public func devicesJSON() -> [[String: Any]] {
        lock.lock()
        defer { lock.unlock() }
        return table.sortedDevices(now: ProcessInfo.processInfo.systemUptime).map { $0.jsonObject() }
    }

    private func setError(_ message: String) {
        lock.lock()
        let changed = (lastError != message)
        lastError = message
        lock.unlock()
        if changed && !message.isEmpty {
            DiagnosticsLog.shared.record(level: "WARN", tag: "discovery", message: message)
        }
    }

    private func isRunning() -> Bool {
        lock.lock()
        defer { lock.unlock() }
        return running
    }

    private func runLoop() {
        while isRunning() {
            let fd = socket(AF_INET, SOCK_DGRAM, IPPROTO_UDP)
            if fd < 0 {
                setError("局域网发现服务暂不可用（可直接使用配对链接连接）。")
                Thread.sleep(forTimeInterval: 3.0)
                continue
            }

            var one: Int32 = 1
            setsockopt(fd, SOL_SOCKET, SO_REUSEADDR, &one, socklen_t(MemoryLayout<Int32>.size))
            setsockopt(fd, SOL_SOCKET, SO_REUSEPORT, &one, socklen_t(MemoryLayout<Int32>.size))
            setsockopt(fd, SOL_SOCKET, SO_BROADCAST, &one, socklen_t(MemoryLayout<Int32>.size))

            var addr = sockaddr_in()
            addr.sin_len = UInt8(MemoryLayout<sockaddr_in>.size)
            addr.sin_family = sa_family_t(AF_INET)
            addr.sin_port = DiscoveryCodec.port.bigEndian
            addr.sin_addr = in_addr(s_addr: INADDR_ANY.bigEndian)

            let bindResult = withUnsafePointer(to: &addr) {
                $0.withMemoryRebound(to: sockaddr.self, capacity: 1) {
                    bind(fd, $0, socklen_t(MemoryLayout<sockaddr_in>.size))
                }
            }
            if bindResult != 0 {
                let code = errno
                close(fd)
                if code == EPERM || code == EACCES {
                    setError("当前安装环境未授予局域网广播权限；跨网或同局域网请直接使用「配对链接」连接。")
                } else {
                    setError("未能监听局域网发现端口 48732（errno=\(code)），请使用配对链接连接。")
                }
                Thread.sleep(forTimeInterval: 5.0)
                continue
            }

            lock.lock()
            if !running {
                lock.unlock()
                close(fd)
                return
            }
            socketFD = fd
            lock.unlock()
            setError("")
            DiagnosticsLog.shared.record(level: "INFO", tag: "discovery", message: "已监听 UDP 48732 附近设备发现")

            var buffer = [UInt8](repeating: 0, count: 2048)
            while isRunning() {
                var pfd = pollfd(fd: fd, events: Int16(POLLIN), revents: 0)
                let ready = poll(&pfd, 1, 1000)
                if ready == 0 {
                    lock.lock()
                    table.expire(now: ProcessInfo.processInfo.systemUptime)
                    lock.unlock()
                    continue
                }
                if ready < 0 {
                    if errno == EINTR { continue }
                    break
                }
                var sender = sockaddr_in()
                var senderLen = socklen_t(MemoryLayout<sockaddr_in>.size)
                let count = withUnsafeMutablePointer(to: &sender) {
                    $0.withMemoryRebound(to: sockaddr.self, capacity: 1) { saPtr in
                        recvfrom(fd, &buffer, buffer.count, 0, saPtr, &senderLen)
                    }
                }
                if count <= 0 {
                    if errno == EINTR { continue }
                    break
                }
                var ipBuf = [CChar](repeating: 0, count: Int(INET_ADDRSTRLEN))
                var sinAddr = sender.sin_addr
                guard inet_ntop(AF_INET, &sinAddr, &ipBuf, socklen_t(ipBuf.count)) != nil else {
                    continue
                }
                let senderIP = String(cString: ipBuf)
                let packet = Data(buffer[0..<count])
                if let device = DiscoveryCodec.decode(packet: packet, senderIP: senderIP) {
                    lock.lock()
                    let changed = table.update(device: device, now: ProcessInfo.processInfo.systemUptime)
                    lock.unlock()
                    if changed {
                        DiagnosticsLog.shared.record(level: "INFO", tag: "discovery", message: "发现附近设备: \(device.name) (\(device.address))")
                    }
                }
            }

            lock.lock()
            if socketFD == fd {
                socketFD = -1
            }
            lock.unlock()
            close(fd)
            if isRunning() {
                Thread.sleep(forTimeInterval: 1.5)
            }
        }
    }

    /// Returns a compact list of local IPv4/IPv6 private/overlay interfaces (e.g., Wi-Fi & Tailscale utun)
    /// for inclusion in the one-tap diagnostics report.
    public static func localInterfaceSummary() -> [String] {
        var ifaddrPtr: UnsafeMutablePointer<ifaddrs>?
        guard getifaddrs(&ifaddrPtr) == 0, let first = ifaddrPtr else { return [] }
        defer { freeifaddrs(first) }

        var lines: [String] = []
        var cursor: UnsafeMutablePointer<ifaddrs>? = first
        while let ptr = cursor {
            let entry = ptr.pointee
            let flags = Int32(entry.ifa_flags)
            if (flags & IFF_UP) != 0, (flags & IFF_LOOPBACK) == 0, let sa = entry.ifa_addr {
                let name = String(cString: entry.ifa_name)
                if sa.pointee.sa_family == UInt8(AF_INET) {
                    var sin = sa.withMemoryRebound(to: sockaddr_in.self, capacity: 1) { $0.pointee }
                    var buf = [CChar](repeating: 0, count: Int(INET_ADDRSTRLEN))
                    if inet_ntop(AF_INET, &sin.sin_addr, &buf, socklen_t(buf.count)) != nil {
                        let ip = String(cString: buf)
                        if PairingInvite.isLocalIPv4(ip) {
                            lines.append("\(name): \(ip)")
                        }
                    }
                } else if sa.pointee.sa_family == UInt8(AF_INET6) {
                    var sin6 = sa.withMemoryRebound(to: sockaddr_in6.self, capacity: 1) { $0.pointee }
                    var buf = [CChar](repeating: 0, count: Int(INET6_ADDRSTRLEN))
                    if inet_ntop(AF_INET6, &sin6.sin6_addr, &buf, socklen_t(buf.count)) != nil {
                        let ip = String(cString: buf)
                        if PairingInvite.isLocalIPv6(ip, hasZone: false) && ip != "::1" {
                            lines.append("\(name): \(ip)")
                        }
                    }
                }
            }
            cursor = entry.ifa_next
        }
        return lines.sorted()
    }
}
