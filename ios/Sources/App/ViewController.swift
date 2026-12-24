import UIKit
import WebKit
import AVFoundation

final class ViewController: UIViewController, WKScriptMessageHandler, WKNavigationDelegate {
    private var webView: WKWebView!
    private var localServer: LocalWebServer?
    private let signaling = PeerSignaling()
    private let discovery = NearbyDiscovery()
    private let savedHosts = SavedHostStore()
    private var savedOnlineState: [String: Bool] = [:]
    private var pageReady = false
    private var pendingDeepLinkInvite: String?
    private var orientationMode: String = "auto"

    override var prefersStatusBarHidden: Bool {
        return orientationMode == "landscape"
    }

    override var preferredStatusBarStyle: UIStatusBarStyle {
        return .lightContent
    }

    override var supportedInterfaceOrientations: UIInterfaceOrientationMask {
        switch orientationMode {
        case "landscape":
            return .landscape
        case "portrait":
            return .portrait
        default:
            return UIDevice.current.userInterfaceIdiom == .pad ? .all : .allButUpsideDown
        }
    }

    override func viewDidLoad() {
        super.viewDidLoad()
        view.backgroundColor = UIColor(red: 0.05, green: 0.07, blue: 0.11, alpha: 1.0)
        configureAudioSession()
        configureWebView()
        startServicesAndLoad()
    }

    deinit {
        UIApplication.shared.isIdleTimerDisabled = false
        signaling.cancelAllNearby()
        discovery.stop()
        localServer?.stop()
    }

    func openIncomingInvite(_ rawInvite: String) {
        let trimmed = rawInvite.trimmingCharacters(in: .whitespacesAndNewlines)
        guard trimmed.lowercased().hasPrefix("lanremote://") else { return }
        if pageReady {
            deliverInviteToPage(trimmed)
        } else {
            pendingDeepLinkInvite = trimmed
        }
    }

    private func configureAudioSession() {
        let session = AVAudioSession.sharedInstance()
        do {
            try session.setCategory(.playback, mode: .default, options: [.mixWithOthers])
            try session.setActive(true)
        } catch {
            DiagnosticsLog.shared.record(level: "WARN", tag: "audio", message: "音频会话初始化失败: \(error.localizedDescription)")
        }
    }

    private func configureWebView() {
        let contentController = WKUserContentController()
        contentController.add(WeakScriptMessageHandler(self), name: "linzhuo")

        let config = WKWebViewConfiguration()
        config.userContentController = contentController
        config.allowsInlineMediaPlayback = true
        config.mediaTypesRequiringUserActionForPlayback = []
        config.allowsAirPlayForMediaPlayback = false
        config.allowsPictureInPictureMediaPlayback = false

        let wv = WKWebView(frame: view.bounds, configuration: config)
        wv.autoresizingMask = [.flexibleWidth, .flexibleHeight]
        wv.navigationDelegate = self
        wv.allowsLinkPreview = false
        wv.allowsBackForwardNavigationGestures = false
        wv.isOpaque = false
        wv.backgroundColor = view.backgroundColor
        wv.scrollView.bounces = false
        wv.scrollView.contentInsetAdjustmentBehavior = .never
        wv.scrollView.backgroundColor = view.backgroundColor
        #if DEBUG
        if #available(iOS 16.4, *) {
            wv.isInspectable = true
        }
        #endif
        view.addSubview(wv)
        self.webView = wv
    }

    private func startServicesAndLoad() {
        guard let viewerRoot = Bundle.main.resourceURL?.appendingPathComponent("viewer", isDirectory: true) else {
            showStartupError("应用资源缺失，请重新安装邻桌。")
            return
        }
        discovery.start()
        let server = LocalWebServer(rootURL: viewerRoot)
        do {
            let entryURL = try server.start()
            self.localServer = server
            DiagnosticsLog.shared.record(
                level: "INFO",
                tag: "app",
                message: "iOS 邻桌已启动 version=\(appVersionString()) ios=\(UIDevice.current.systemVersion) model=\(UIDevice.current.model)"
            )
            let interfaces = NearbyDiscovery.localInterfaceSummary()
            if !interfaces.isEmpty {
                DiagnosticsLog.shared.record(level: "INFO", tag: "net", message: "本机私有网络接口: \(interfaces.joined(separator: ", "))")
            }
            webView.load(URLRequest(url: entryURL))
        } catch {
            DiagnosticsLog.shared.record(level: "ERROR", tag: "app", message: "本机界面服务启动失败: \(error.localizedDescription)")
            showStartupError("无法启动本机界面服务：\(error.localizedDescription)")
        }
    }

    private func showStartupError(_ message: String) {
        let label = UILabel()
        label.text = message
        label.textColor = .white
        label.numberOfLines = 0
        label.textAlignment = .center
        label.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(label)
        NSLayoutConstraint.activate([
            label.leadingAnchor.constraint(equalTo: view.safeAreaLayoutGuide.leadingAnchor, constant: 24),
            label.trailingAnchor.constraint(equalTo: view.safeAreaLayoutGuide.trailingAnchor, constant: -24),
            label.centerYAnchor.constraint(equalTo: view.centerYAnchor)
        ])
    }

    // MARK: - WKNavigationDelegate

    func webView(
        _ webView: WKWebView,
        decidePolicyFor navigationAction: WKNavigationAction,
        decisionHandler: @escaping (WKNavigationActionPolicy) -> Void
    ) {
        guard let url = navigationAction.request.url,
              let server = localServer,
              url.scheme == "http",
              url.host == "127.0.0.1",
              url.port == Int(server.port) else {
            decisionHandler(.cancel)
            return
        }
        decisionHandler(.allow)
    }

    func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
        pageReady = true
        if let pending = pendingDeepLinkInvite {
            pendingDeepLinkInvite = nil
            deliverInviteToPage(pending)
        }
    }

    func webViewWebContentProcessDidTerminate(_ webView: WKWebView) {
        DiagnosticsLog.shared.record(level: "WARN", tag: "webview", message: "WebContent 进程被系统回收，正在重新加载界面")
        pageReady = false
        if let server = localServer, server.port > 0,
           let url = URL(string: "http://127.0.0.1:\(server.port)/index.html") {
            webView.load(URLRequest(url: url))
        } else {
            startServicesAndLoad()
        }
    }

    // MARK: - WKScriptMessageHandler

    func userContentController(_ userContentController: WKUserContentController, didReceive message: WKScriptMessage) {
        guard let server = localServer,
              message.frameInfo.isMainFrame,
              message.frameInfo.securityOrigin.protocol == "http",
              message.frameInfo.securityOrigin.host == "127.0.0.1",
              message.frameInfo.securityOrigin.port == Int(server.port) else {
            return
        }
        guard let raw = message.body as? String,
              raw.utf8.count <= 256 * 1024,
              let data = raw.data(using: .utf8),
              let req = (try? JSONSerialization.jsonObject(with: data)) as? [String: Any] else {
            return
        }

        if let cancelId = req["cancelNearby"] as? Int {
            signaling.cancelNearby(requestId: cancelId)
            return
        }

        if let uiAction = req["ui"] as? String {
            handleUIAction(uiAction, req: req)
            return
        }

        guard let id = req["id"] as? Int,
              let path = req["path"] as? String else {
            return
        }
        let body = (req["body"] as? String) ?? ""

        switch path {
        case "/api/logs/client":
            recordClientLog(body)
            replyToPage(id: id, status: 204, body: "")
        case "/api/host/status":
            let payload: [String: Any] = [
                "available": true,
                "state": "idle",
                "devices": discovery.devicesJSON(),
                "discoveryError": discovery.errorMessage()
            ]
            replyJSON(id: id, status: 200, object: payload)
        case "/api/link":
            replyJSON(id: id, status: 200, object: ["link": signaling.linkType()])
        case "/api/pairing/address":
            let res = signaling.changePairingAddress(body: body)
            replyToPage(id: id, status: res.status, body: res.body)
        case "/api/host/request":
            guard let bodyData = body.data(using: .utf8),
                  let obj = (try? JSONSerialization.jsonObject(with: bodyData)) as? [String: Any],
                  let deviceId = obj["id"] as? String else {
                replyToPage(id: id, status: 400, body: SignalingResult.error(400, "设备编号无效。").body)
                return
            }
            guard let device = discovery.find(id: deviceId) else {
                replyToPage(id: id, status: 409, body: SignalingResult.error(409, "设备已离线，请刷新附近设备。").body)
                return
            }
            let localName = DiscoveryCodec.sanitizeLocalDeviceName(UIDevice.current.name)
            signaling.requestNearby(requestId: id, device: device, requesterName: localName) { [weak self] res in
                DispatchQueue.main.async {
                    self?.replyToPage(id: id, status: res.status, body: res.body)
                }
            }
        case "/api/connect", "/api/disconnect":
            signaling.post(path: path, body: body) { [weak self] res in
                guard let self = self else { return }
                if path == "/api/connect", res.status == 200 {
                    self.rememberConnectedInviteIfValid(requestBody: body)
                }
                DispatchQueue.main.async {
                    self.replyToPage(id: id, status: res.status, body: res.body)
                }
            }
        default:
            replyToPage(id: id, status: 404, body: SignalingResult.error(404, "未知接口").body)
        }
    }

    private func handleUIAction(_ action: String, req: [String: Any]) {
        switch action {
        case "keepScreenOn":
            let active = (req["active"] as? Bool) ?? false
            UIApplication.shared.isIdleTimerDisabled = active
        case "orientation":
            let mode = (req["mode"] as? String) ?? "auto"
            applyOrientation(mode)
        case "writeClipboard":
            if let text = req["text"] as? String, text.utf8.count <= 64 * 1024 {
                UIPasteboard.general.string = text
            }
        case "copyDiagnostics":
            let report = buildDiagnosticsReport()
            UIPasteboard.general.string = report
            if let id = req["id"] as? Int {
                replyJSON(id: id, status: 200, object: [
                    "ok": true,
                    "lines": report.split(separator: "\n").count
                ])
            }
        case "clearDiagnostics":
            DiagnosticsLog.shared.clear()
            if let id = req["id"] as? Int {
                replyJSON(id: id, status: 200, object: ["ok": true])
            }
        case "readClipboard":
            if let id = req["id"] as? Int {
                let text = UIPasteboard.general.string ?? ""
                replyJSON(id: id, status: 200, object: ["text": text])
            }
        case "listSavedHosts":
            if let id = req["id"] as? Int {
                let probe = (req["probe"] as? Bool) ?? false
                replyJSON(id: id, status: 200, object: ["hosts": savedHostsPayload()])
                if probe {
                    probeAllSavedHosts()
                }
            }
        case "getSavedHostInvite":
            if let id = req["id"] as? Int, let hostId = req["hostId"] as? String,
               let record = savedHosts.find(id: hostId) {
                replyJSON(id: id, status: 200, object: [
                    "id": record.id,
                    "name": record.name,
                    "address": record.address,
                    "invite": record.invite
                ])
            } else if let id = req["id"] as? Int {
                replyToPage(id: id, status: 404, body: SignalingResult.error(404, "未找到已保存的电脑。").body)
            }
        case "renameSavedHost":
            if let id = req["id"] as? Int, let hostId = req["hostId"] as? String,
               let newName = req["name"] as? String,
               let existing = savedHosts.find(id: hostId) {
                _ = savedHosts.upsert(invite: existing.invite, name: newName)
                replyJSON(id: id, status: 200, object: ["hosts": savedHostsPayload()])
            } else if let id = req["id"] as? Int {
                replyToPage(id: id, status: 400, body: SignalingResult.error(400, "名称无效。").body)
            }
        case "deleteSavedHost":
            if let id = req["id"] as? Int, let hostId = req["hostId"] as? String {
                savedHosts.remove(id: hostId)
                savedOnlineState.removeValue(forKey: hostId.lowercased())
                replyJSON(id: id, status: 200, object: ["hosts": savedHostsPayload()])
            }
        default:
            break
        }
    }

    private func rememberConnectedInviteIfValid(requestBody: String) {
        guard let data = requestBody.data(using: .utf8),
              let obj = (try? JSONSerialization.jsonObject(with: data)) as? [String: Any],
              let rawInvite = obj["invite"] as? String,
              let parsed = try? PairingInvite.parse(rawInvite) else {
            return
        }
        // Only auto-save non-ephemeral manual/overlay invites (or update existing saved host).
        // Skip overriding if this host was discovered via LAN broadcast unless already saved.
        let discovered = discovery.find(id: parsed.fingerprintHex)
        let displayName = discovered?.name ?? parsed.authority
        if let saved = savedHosts.upsert(invite: parsed.urlString, name: displayName) {
            DispatchQueue.main.async { [weak self] in
                self?.savedOnlineState[saved.id] = true
                self?.pushSavedHostsToPage()
            }
        }
    }

    private func savedHostsPayload() -> [[String: Any]] {
        return savedHosts.list().map { item in
            var entry: [String: Any] = [
                "id": item.id,
                "name": item.name,
                "address": item.address
            ]
            if let online = savedOnlineState[item.id] {
                entry["online"] = online
            }
            return entry
        }
    }

    private func probeAllSavedHosts() {
        let items = savedHosts.list()
        guard !items.isEmpty else { return }
        for item in items {
            signaling.probeOnline(invite: item.invite, timeout: 2.5) { [weak self] online in
                DispatchQueue.main.async {
                    guard let self = self else { return }
                    if self.savedOnlineState[item.id] != online {
                        self.savedOnlineState[item.id] = online
                        self.pushSavedHostsToPage()
                    }
                }
            }
        }
    }

    private func pushSavedHostsToPage() {
        guard pageReady else { return }
        let payload: [String: Any] = ["hosts": savedHostsPayload()]
        guard let data = try? JSONSerialization.data(withJSONObject: payload),
              let rawLiteral = String(data: data, encoding: .utf8) else {
            return
        }
        let jsonLiteral = rawLiteral
            .replacingOccurrences(of: "\u{2028}", with: "\\u2028")
            .replacingOccurrences(of: "\u{2029}", with: "\\u2029")
        let js = "window.__linzhuoIosSavedHosts && window.__linzhuoIosSavedHosts(\(jsonLiteral));"
        webView.evaluateJavaScript(js, completionHandler: nil)
    }

    private func applyOrientation(_ mode: String) {
        orientationMode = mode
        setNeedsStatusBarAppearanceUpdate()
        if #available(iOS 16.0, *) {
            setNeedsUpdateOfSupportedInterfaceOrientations()
            if let scene = view.window?.windowScene {
                let mask: UIInterfaceOrientationMask
                switch mode {
                case "landscape": mask = .landscapeRight
                case "portrait": mask = .portrait
                default: mask = supportedInterfaceOrientations
                }
                let prefs = UIWindowScene.GeometryPreferences.iOS(interfaceOrientations: mask)
                scene.requestGeometryUpdate(prefs) { _ in }
            }
        } else {
            let target: UIInterfaceOrientation
            switch mode {
            case "landscape": target = .landscapeRight
            case "portrait": target = .portrait
            default: target = .unknown
            }
            if target != .unknown {
                UIDevice.current.setValue(target.rawValue, forKey: "orientation")
            }
            UIViewController.attemptRotationToDeviceOrientation()
        }
    }

    private func recordClientLog(_ body: String) {
        guard let data = body.data(using: .utf8),
              let obj = (try? JSONSerialization.jsonObject(with: data)) as? [String: Any] else {
            return
        }
        let level = (obj["level"] as? String) ?? "INFO"
        let tag = (obj["tag"] as? String) ?? "web"
        let session = (obj["session"] as? String) ?? ""
        let message = (obj["message"] as? String) ?? ""
        DiagnosticsLog.shared.record(level: level, tag: "web-\(tag)", session: session, message: message)
    }

    private func buildDiagnosticsReport() -> String {
        let interfaces = NearbyDiscovery.localInterfaceSummary()
        let discErr = discovery.errorMessage()
        let headers = [
            "Linzhuo iOS Diagnostics",
            "App Version: \(appVersionString())",
            "iOS: \(UIDevice.current.systemName) \(UIDevice.current.systemVersion) (\(UIDevice.current.model))",
            "Network Link: \(signaling.linkType().isEmpty ? "other/wired" : signaling.linkType())",
            "Private Interfaces: \(interfaces.isEmpty ? "none" : interfaces.joined(separator: ", "))",
            "Discovery Devices: \(discovery.devicesJSON().count)\(discErr.isEmpty ? "" : " | err=\(discErr)")"
        ]
        return DiagnosticsLog.shared.export(headerLines: headers)
    }

    private func appVersionString() -> String {
        let short = Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String ?? "0.0.0"
        let build = Bundle.main.object(forInfoDictionaryKey: "CFBundleVersion") as? String ?? "0"
        return "\(short) (\(build))"
    }

    private func replyJSON(id: Int, status: Int, object: [String: Any]) {
        let data = (try? JSONSerialization.data(withJSONObject: object)) ?? Data("{}".utf8)
        let text = String(data: data, encoding: .utf8) ?? "{}"
        replyToPage(id: id, status: status, body: text)
    }

    private func replyToPage(id: Int, status: Int, body: String) {
        let envelope: [String: Any] = ["id": id, "status": status, "body": body]
        guard let data = try? JSONSerialization.data(withJSONObject: envelope),
              let rawLiteral = String(data: data, encoding: .utf8) else {
            return
        }
        let jsonLiteral = rawLiteral
            .replacingOccurrences(of: "\u{2028}", with: "\\u2028")
            .replacingOccurrences(of: "\u{2029}", with: "\\u2029")
        let js = "window.__linzhuoIosReply && window.__linzhuoIosReply(\(jsonLiteral));"
        webView.evaluateJavaScript(js, completionHandler: nil)
    }

    private func deliverInviteToPage(_ invite: String) {
        guard let data = try? JSONSerialization.data(withJSONObject: ["invite": invite]),
              let rawLiteral = String(data: data, encoding: .utf8) else {
            return
        }
        let jsonLiteral = rawLiteral
            .replacingOccurrences(of: "\u{2028}", with: "\\u2028")
            .replacingOccurrences(of: "\u{2029}", with: "\\u2029")
        let js = "window.__linzhuoIosInvite && window.__linzhuoIosInvite(\(jsonLiteral));"
        webView.evaluateJavaScript(js, completionHandler: nil)
    }
}

private final class WeakScriptMessageHandler: NSObject, WKScriptMessageHandler {
    private weak var target: WKScriptMessageHandler?
    init(_ target: WKScriptMessageHandler) {
        self.target = target
    }
    func userContentController(_ userContentController: WKUserContentController, didReceive message: WKScriptMessage) {
        target?.userContentController(userContentController, didReceive: message)
    }
}
