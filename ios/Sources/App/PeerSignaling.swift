import Foundation
import Network
import Security
import CryptoKit

public struct SignalingResult {
    public let status: Int
    public let body: String

    public static func error(_ status: Int, _ message: String) -> SignalingResult {
        let obj: [String: Any] = ["error": message]
        let data = (try? JSONSerialization.data(withJSONObject: obj)) ?? Data("{\"error\":\"请求失败\"}".utf8)
        return SignalingResult(status: status, body: String(data: data, encoding: .utf8) ?? "{\"error\":\"请求失败\"}")
    }
}

/// Cancellable TLS 1.3 pinned HTTP/1.1 call over Network.framework.
final class PinnedTLSRequest {
    private let lock = NSLock()
    private var connection: NWConnection?
    private var cancelled = false

    func cancel() {
        lock.lock()
        cancelled = true
        let conn = connection
        connection = nil
        lock.unlock()
        conn?.cancel()
    }

    func execute(
        endpoints: [ResolvedEndpoint],
        hostHeader: String,
        fingerprint: Data,
        path: String,
        headers: [(String, String)],
        body: Data,
        timeout: TimeInterval
    ) -> SignalingResult {
        let wireData: Data
        do {
            wireData = try HTTPWire.buildPOSTRequest(
                path: path,
                hostHeader: hostHeader,
                headers: headers,
                body: body
            )
        } catch {
            return .error(400, "信令请求格式无效")
        }

        var lastResult: SignalingResult?
        let totalDeadline = Date().addingTimeInterval(timeout)

        for (index, endpoint) in endpoints.enumerated() {
            lock.lock()
            let wasCancelled = cancelled
            lock.unlock()
            if wasCancelled {
                return .error(499, "连接请求已取消。")
            }
            let remaining = totalDeadline.timeIntervalSinceNow
            if remaining <= 0.2 {
                break
            }
            let connectTimeout: TimeInterval = endpoints.count > 1 && index + 1 < endpoints.count
                ? min(2.0, remaining)
                : remaining
            let outcome = dialAndExchange(
                endpoint: endpoint,
                fingerprint: fingerprint,
                requestData: wireData,
                timeout: connectTimeout,
                path: path
            )
            switch outcome {
            case .http(let resp):
                return resp
            case .fingerprintMismatch:
                // Never retry other endpoints once a certificate fingerprint failed.
                return .error(502, "被控端证书与配对链接不符，请从被控端重新复制链接")
            case .cancelled:
                return .error(499, "连接请求已取消。")
            case .networkFailure(let res):
                lastResult = res
            }
        }
        return lastResult ?? .error(502, "无法连接被控端 \(hostHeader)，请确认已开启被控并检查网络与端口。")
    }

    private enum DialOutcome {
        case http(SignalingResult)
        case fingerprintMismatch
        case cancelled
        case networkFailure(SignalingResult)
    }

    private func dialAndExchange(
        endpoint: ResolvedEndpoint,
        fingerprint: Data,
        requestData: Data,
        timeout: TimeInterval,
        path: String
    ) -> DialOutcome {
        let queue = DispatchQueue(label: "cn.zj-ai.linzhuo.tls.\(UUID().uuidString)")
        let tlsOptions = NWProtocolTLS.Options()
        let secOptions = tlsOptions.securityProtocolOptions
        sec_protocol_options_set_min_tls_protocol_version(secOptions, .TLSv13)
        sec_protocol_options_set_max_tls_protocol_version(secOptions, .TLSv13)

        let stateLock = NSLock()
        var certChecked = false
        var certValid = false
        var certFailureReason = ""
        var reachedReady = false
        var finished = false
        var responseBuffer = Data()
        var finalOutcome: DialOutcome = .networkFailure(
            .error(502, "无法连接被控端 \(endpoint.authority) 的 TCP 端口。请确认已开启被控、地址可达，并检查该端口的入站规则。")
        )
        let done = DispatchSemaphore(value: 0)

        sec_protocol_options_set_verify_block(secOptions, { _, secTrust, completion in
            let trust = sec_trust_copy_ref(secTrust).takeRetainedValue()
            let (ok, reason) = Self.verifyLeafCertificate(trust: trust, expectedFingerprint: fingerprint)
            stateLock.lock()
            certChecked = true
            certValid = ok
            certFailureReason = reason
            stateLock.unlock()
            completion(ok)
        }, queue)

        let tcpOptions = NWProtocolTCP.Options()
        tcpOptions.connectionTimeout = max(2, Int(min(timeout, 5.0)))
        tcpOptions.noDelay = true
        let params = NWParameters(tls: tlsOptions, tcp: tcpOptions)
        params.prohibitExpensivePaths = false

        guard let nwPort = NWEndpoint.Port(rawValue: endpoint.port) else {
            return .networkFailure(.error(400, "端口无效"))
        }
        let nwHost = NWEndpoint.Host(endpoint.host)
        let conn = NWConnection(host: nwHost, port: nwPort, using: params)

        func finish(_ outcome: DialOutcome) {
            stateLock.lock()
            if finished {
                stateLock.unlock()
                return
            }
            finished = true
            finalOutcome = outcome
            stateLock.unlock()
            conn.cancel()
            lock.lock()
            if connection === conn { connection = nil }
            lock.unlock()
            done.signal()
        }

        lock.lock()
        if cancelled {
            lock.unlock()
            return .cancelled
        }
        connection = conn
        lock.unlock()

        let timer = DispatchSource.makeTimerSource(queue: queue)
        timer.schedule(deadline: .now() + timeout)
        timer.setEventHandler {
            stateLock.lock()
            let isReady = reachedReady
            let checked = certChecked
            let valid = certValid
            stateLock.unlock()
            if checked && !valid {
                finish(.fingerprintMismatch)
            } else if isReady {
                finish(.networkFailure(.error(504, "已与 \(endpoint.authority) 完成 TLS 握手，等待信令响应超时。")))
            } else {
                finish(.networkFailure(.error(502, "连接被控端 \(endpoint.authority) 超时，请确认对方已开启被控且端口放通。")))
            }
        }
        timer.resume()

        func receiveLoop() {
            conn.receive(minimumIncompleteLength: 1, maximumLength: 16384) { data, _, isComplete, error in
                if let chunk = data, !chunk.isEmpty {
                    responseBuffer.append(chunk)
                    if responseBuffer.count > HTTPWire.maxHeaderBytes + HTTPWire.maxBodyBytes + 4096 {
                        finish(.networkFailure(.error(502, "被控端返回了过大的响应。")))
                        return
                    }
                }
                if isComplete {
                    do {
                        let parsed = try HTTPWire.parseResponse(responseBuffer)
                        if parsed.status == 204 {
                            finish(.http(SignalingResult(status: 204, body: "")))
                            return
                        }
                        guard (parsed.status == 200 || parsed.status >= 400),
                              (try? JSONSerialization.jsonObject(with: parsed.body)) != nil,
                              let bodyText = String(data: parsed.body, encoding: .utf8) else {
                            finish(.networkFailure(.error(502, "被控端返回了无效的连接响应")))
                            return
                        }
                        finish(.http(SignalingResult(status: parsed.status, body: bodyText)))
                    } catch {
                        finish(.networkFailure(.error(502, "被控端返回了无效的连接响应")))
                    }
                    return
                }
                if let err = error {
                    // Some servers close the TLS stream abruptly after sending the full body.
                    if !responseBuffer.isEmpty, let parsed = try? HTTPWire.parseResponse(responseBuffer) {
                        if parsed.status == 204 {
                            finish(.http(SignalingResult(status: 204, body: "")))
                            return
                        }
                        if (parsed.status == 200 || parsed.status >= 400),
                           (try? JSONSerialization.jsonObject(with: parsed.body)) != nil,
                           let bodyText = String(data: parsed.body, encoding: .utf8) {
                            finish(.http(SignalingResult(status: parsed.status, body: bodyText)))
                            return
                        }
                    }
                    DiagnosticsLog.shared.record(
                        level: "WARN",
                        tag: "tls",
                        message: "POST \(endpoint.authority)\(path) 读取中断: \(err.localizedDescription)"
                    )
                    finish(.networkFailure(.error(502, "与被控端 \(endpoint.authority) 通信中断，请重试。")))
                    return
                }
                receiveLoop()
            }
        }

        conn.stateUpdateHandler = { state in
            switch state {
            case .ready:
                stateLock.lock()
                reachedReady = true
                stateLock.unlock()
                conn.send(content: requestData, completion: .contentProcessed { sendErr in
                    if let sendErr = sendErr {
                        DiagnosticsLog.shared.record(
                            level: "WARN",
                            tag: "tls",
                            message: "POST \(endpoint.authority)\(path) 发送失败: \(sendErr.localizedDescription)"
                        )
                        finish(.networkFailure(.error(502, "发送信令请求失败，请检查网络连接。")))
                        return
                    }
                    receiveLoop()
                })
            case .waiting(let err):
                DiagnosticsLog.shared.record(
                    level: "WARN",
                    tag: "tls",
                    message: "等待连接 \(endpoint.authority)\(path): \(err.localizedDescription)"
                )
            case .failed(let err):
                stateLock.lock()
                let checked = certChecked
                let valid = certValid
                let reason = certFailureReason
                stateLock.unlock()
                if checked && !valid {
                    DiagnosticsLog.shared.record(
                        level: "ERROR",
                        tag: "tls",
                        message: "证书校验失败 \(endpoint.authority): \(reason)"
                    )
                    finish(.fingerprintMismatch)
                } else {
                    DiagnosticsLog.shared.record(
                        level: "ERROR",
                        tag: "tls",
                        message: "连接失败 \(endpoint.authority)\(path): \(err.localizedDescription)"
                    )
                    finish(.networkFailure(.error(
                        502,
                        "无法连接被控端 \(endpoint.authority) 的 TCP 端口。请确认已开启被控、地址可达，并检查该端口的入站规则。"
                    )))
                }
            case .cancelled:
                self.lock.lock()
                let userCancelled = self.cancelled
                self.lock.unlock()
                if userCancelled {
                    finish(.cancelled)
                }
            default:
                break
            }
        }

        conn.start(queue: queue)
        done.wait()
        timer.cancel()
        return finalOutcome
    }

    static func verifyLeafCertificate(trust: SecTrust, expectedFingerprint: Data) -> (Bool, String) {
        guard let chain = SecTrustCopyCertificateChain(trust) as? [SecCertificate], chain.count == 1 else {
            return (false, "unexpected certificate chain length")
        }
        let der = SecCertificateCopyData(chain[0]) as Data
        let digest = Data(SHA256.hash(data: der))
        guard X509Validity.constantTimeEqual(digest, expectedFingerprint) else {
            return (false, "sha256 fingerprint mismatch")
        }
        guard let window = X509Validity.extractValidity(from: der) else {
            return (false, "failed to parse certificate validity")
        }
        let now = Date()
        guard window.contains(now) else {
            return (false, "certificate expired or not yet valid (check phone clock)")
        }
        return (true, "ok")
    }
}

/// High-level signaling handlers matching internal/viewer/viewer.go and Android PeerSignaling.java.
public final class PeerSignaling {
    private let workQueue = DispatchQueue(label: "cn.zj-ai.linzhuo.signaling", attributes: .concurrent)
    private let pathMonitor = NWPathMonitor()
    private let pathQueue = DispatchQueue(label: "cn.zj-ai.linzhuo.path")
    private let linkLock = NSLock()
    private var currentLink: String = "wifi"

    private let nearbyLock = NSLock()
    private var nearbyRequests: [Int: PinnedTLSRequest] = [:]

    public init() {
        pathMonitor.pathUpdateHandler = { [weak self] path in
            guard let self = self else { return }
            let link: String
            if path.usesInterfaceType(.wiredEthernet) {
                link = ""
            } else if path.usesInterfaceType(.wifi) || path.usesInterfaceType(.cellular) {
                link = "wifi"
            } else {
                link = ""
            }
            self.linkLock.lock()
            self.currentLink = link
            self.linkLock.unlock()
        }
        pathMonitor.start(queue: pathQueue)
    }

    deinit {
        pathMonitor.cancel()
    }

    public func linkType() -> String {
        linkLock.lock()
        defer { linkLock.unlock() }
        return currentLink
    }

    public func changePairingAddress(body: String) -> SignalingResult {
        guard let data = body.data(using: .utf8), data.count <= HTTPWire.maxBodyBytes,
              let obj = (try? JSONSerialization.jsonObject(with: data)) as? [String: Any],
              let rawInvite = obj["invite"] as? String else {
            return .error(400, "配对参数无效")
        }
        let address = (obj["address"] as? String) ?? ""
        do {
            var invite = try PairingInvite.parse(rawInvite)
            if !address.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                invite = try invite.withEndpoint(address)
            }
            let out: [String: Any] = [
                "invite": invite.urlString,
                "address": invite.authority
            ]
            let outData = try JSONSerialization.data(withJSONObject: out)
            return SignalingResult(status: 200, body: String(data: outData, encoding: .utf8) ?? "{}")
        } catch let err as PairingError {
            return .error(400, err.localizedDescription)
        } catch {
            return .error(400, "配对链接无效，请完整复制被控电脑显示的链接")
        }
    }

    public func post(path: String, body: String, completion: @escaping (SignalingResult) -> Void) {
        workQueue.async {
            let result = self.postSync(path: path, body: body)
            completion(result)
        }
    }

    private func postSync(path: String, body: String) -> SignalingResult {
        let isConnect = (path == "/api/connect")
        guard isConnect || path == "/api/disconnect" else {
            return .error(404, "未知信令接口")
        }
        guard let data = body.data(using: .utf8), data.count <= HTTPWire.maxBodyBytes else {
            return .error(400, "信令请求过大或为空")
        }
        guard let local = (try? JSONSerialization.jsonObject(with: data)) as? [String: Any],
              let rawInvite = local["invite"] as? String else {
            return .error(400, "信令请求格式无效")
        }

        let invite: PairingInvite
        do {
            invite = try PairingInvite.parse(rawInvite)
        } catch let err as PairingError {
            return .error(400, err.localizedDescription)
        } catch {
            return .error(400, "配对链接无效，请完整复制被控电脑显示的链接")
        }

        var remotePayload: [String: Any] = [:]
        var extraHeaders: [(String, String)] = [
            ("Authorization", "Bearer \(invite.token)")
        ]

        if isConnect {
            guard let offer = local["offer"] as? [String: Any],
                  (offer["type"] as? String) == "offer",
                  let sdp = offer["sdp"] as? String, !sdp.isEmpty,
                  let preset = local["preset"] as? String else {
                return .error(400, "连接描述无效")
            }
            remotePayload["offer"] = ["type": "offer", "sdp": sdp]
            remotePayload["preset"] = preset
            if let w = local["viewerWidth"] as? Int, let h = local["viewerHeight"] as? Int,
               w >= 640, h >= 480 {
                extraHeaders.append(("X-Linzhuo-Screen", "\(w)x\(h)"))
            }
        } else {
            guard let session = local["session"] as? String, !session.isEmpty else {
                return .error(400, "会话编号无效")
            }
            remotePayload["session"] = session
        }

        let payloadData: Data
        do {
            payloadData = try JSONSerialization.data(withJSONObject: remotePayload)
        } catch {
            return .error(400, "信令请求格式无效")
        }

        let endpoints: [ResolvedEndpoint]
        do {
            endpoints = try invite.resolveEndpoints()
        } catch let err as PairingError {
            DiagnosticsLog.shared.record(level: "ERROR", tag: "signaling", message: "解析地址失败 \(invite.authority): \(err.localizedDescription)")
            return .error(502, err.localizedDescription)
        } catch {
            return .error(502, "无法解析被控端地址 \(invite.authority)")
        }

        let remotePath = isConnect ? "/connect" : "/disconnect"
        DiagnosticsLog.shared.record(
            level: "INFO",
            tag: "signaling",
            message: "POST https://\(invite.authority)\(remotePath) endpoints=\(endpoints.map(\.authority).joined(separator: ","))"
        )
        let req = PinnedTLSRequest()
        let result = req.execute(
            endpoints: endpoints,
            hostHeader: invite.authority,
            fingerprint: invite.fingerprint,
            path: remotePath,
            headers: extraHeaders,
            body: payloadData,
            timeout: isConnect ? 18.0 : 14.0
        )
        if result.status >= 400 {
            DiagnosticsLog.shared.record(
                level: "WARN",
                tag: "signaling",
                message: "POST \(invite.authority)\(remotePath) -> HTTP \(result.status): \(result.body)"
            )
        } else {
            DiagnosticsLog.shared.record(
                level: "INFO",
                tag: "signaling",
                message: "POST \(invite.authority)\(remotePath) -> HTTP \(result.status)"
            )
        }
        return result
    }

    public func requestNearby(
        requestId: Int,
        device: DiscoveredDevice,
        requesterName: String,
        completion: @escaping (SignalingResult) -> Void
    ) {
        let req = PinnedTLSRequest()
        nearbyLock.lock()
        if !nearbyRequests.isEmpty {
            nearbyLock.unlock()
            completion(.error(409, "已有连接请求正在进行。"))
            return
        }
        nearbyRequests[requestId] = req
        nearbyLock.unlock()

        workQueue.async {
            defer {
                self.nearbyLock.lock()
                self.nearbyRequests.removeValue(forKey: requestId)
                self.nearbyLock.unlock()
            }
            guard let pin = PairingInvite.decodeFingerprint(device.id) else {
                completion(.error(400, "附近设备的身份指纹无效。"))
                return
            }
            let payload: [String: Any] = ["name": DiscoveryCodec.sanitizeLocalDeviceName(requesterName)]
            guard let payloadData = try? JSONSerialization.data(withJSONObject: payload) else {
                completion(.error(400, "请求格式无效"))
                return
            }
            let endpoint = ResolvedEndpoint(host: device.ip, port: device.port, isIPv6: false)
            DiagnosticsLog.shared.record(level: "INFO", tag: "nearby", message: "POST https://\(device.address)/request name=\(device.name)")
            let res = req.execute(
                endpoints: [endpoint],
                hostHeader: device.address,
                fingerprint: pin,
                path: "/request",
                headers: [],
                body: payloadData,
                timeout: 25.0
            )
            switch res.status {
            case 403:
                completion(.error(403, "对方未授权此请求，请使用机主提供的配对链接。"))
            case 408:
                completion(.error(408, "对方未在规定时间内确认连接，请重试。"))
            case 409:
                completion(.error(409, "对方正在处理其他连接，请稍后重试。"))
            case 404, 503:
                completion(.error(res.status, "对方当前未接受附近请求，可粘贴机主的配对链接。"))
            case 499:
                completion(res)
            case 200:
                guard let bodyData = res.body.data(using: .utf8),
                      let obj = (try? JSONSerialization.jsonObject(with: bodyData)) as? [String: Any],
                      let link = obj["invite"] as? String,
                      let parsed = try? PairingInvite.parse(link),
                      case .ipv4(let inviteIP) = parsed.target,
                      inviteIP == device.ip,
                      parsed.port == device.port,
                      X509Validity.constantTimeEqual(parsed.fingerprint, pin) else {
                    completion(.error(502, "附近设备返回的配对授权无效。"))
                    return
                }
                completion(res)
            default:
                completion(res.status >= 400 ? res : .error(502, "附近设备返回的配对授权无效。"))
            }
        }
    }

    public func cancelNearby(requestId: Int) {
        nearbyLock.lock()
        let req = nearbyRequests.removeValue(forKey: requestId)
        nearbyLock.unlock()
        req?.cancel()
    }

    public func cancelAllNearby() {
        nearbyLock.lock()
        let all = Array(nearbyRequests.values)
        nearbyRequests.removeAll()
        nearbyLock.unlock()
        all.forEach { $0.cancel() }
    }

    /// Lightweight online check for a saved host: verifies TCP reachability and
    /// pinned TLS 1.3 leaf certificate fingerprint without sending bearer credentials.
    public func probeOnline(invite rawInvite: String, timeout: TimeInterval = 2.5, completion: @escaping (Bool) -> Void) {
        workQueue.async {
            guard let invite = try? PairingInvite.parse(rawInvite),
                  let endpoints = try? invite.resolveEndpoints(),
                  let first = endpoints.first,
                  let nwPort = NWEndpoint.Port(rawValue: first.port) else {
                completion(false)
                return
            }
            let queue = DispatchQueue(label: "cn.zj-ai.linzhuo.probe.\(UUID().uuidString)")
            let tlsOptions = NWProtocolTLS.Options()
            let secOptions = tlsOptions.securityProtocolOptions
            sec_protocol_options_set_min_tls_protocol_version(secOptions, .TLSv13)
            sec_protocol_options_set_max_tls_protocol_version(secOptions, .TLSv13)
            sec_protocol_options_set_verify_block(secOptions, { _, secTrust, verifyDone in
                let trust = sec_trust_copy_ref(secTrust).takeRetainedValue()
                let (ok, _) = PinnedTLSRequest.verifyLeafCertificate(trust: trust, expectedFingerprint: invite.fingerprint)
                verifyDone(ok)
            }, queue)

            let tcpOptions = NWProtocolTCP.Options()
            tcpOptions.connectionTimeout = max(1, Int(timeout.rounded(.up)))
            let params = NWParameters(tls: tlsOptions, tcp: tcpOptions)
            params.prohibitExpensivePaths = false

            let conn = NWConnection(host: NWEndpoint.Host(first.host), port: nwPort, using: params)
            let gate = NSLock()
            var settled = false
            let timer = DispatchSource.makeTimerSource(queue: queue)

            func finish(_ online: Bool) {
                gate.lock()
                if settled {
                    gate.unlock()
                    return
                }
                settled = true
                gate.unlock()
                timer.cancel()
                conn.cancel()
                completion(online)
            }

            timer.schedule(deadline: .now() + timeout)
            timer.setEventHandler { finish(false) }
            timer.resume()

            conn.stateUpdateHandler = { state in
                switch state {
                case .ready:
                    finish(true)
                case .failed:
                    finish(false)
                default:
                    break
                }
            }
            conn.start(queue: queue)
        }
    }
}
