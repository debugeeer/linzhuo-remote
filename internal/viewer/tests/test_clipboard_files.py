"""Browser regression coverage for large clipboard batches and file progress."""

import os
import unittest

from playwright.sync_api import expect, sync_playwright

if __package__:
    from .test_key_release import ORIGIN, serve_viewer
else:
    from test_key_release import ORIGIN, serve_viewer


CLIPBOARD_TEST_SETUP = """
    // The Windows desktop bridge answers paste-snapshot and write-if-current
    // atomically in Go. Model both on top of each test's seq/read/write mock so
    // every scenario also runs through the Windows-only paste path.
    (() => {
        let inner = null;
        const call = async (action, payload, key) => inner(action, payload, key);
        const currentSeq = async (key) => {
            const seq = await call("seq", "", key);
            return seq === undefined || seq === null ? "" : String(seq);
        };
        const bridge = async (action, payload, key) => {
            if (action === "paste-snapshot") {
                const seq = await currentSeq(key);
                if (payload !== "" && payload === seq) return JSON.stringify({ seq, kind: "unchanged" });
                if ((await call("has-files", "", key)) === "1") return JSON.stringify({ seq, kind: "other" });
                const text = await call("read", "", key);
                if (typeof text === "string" && new TextEncoder().encode(text).length > 4 << 20) {
                    throw new Error("clipboard text exceeds the 4 MiB limit");
                }
                return JSON.stringify(typeof text === "string" && text ? { seq, kind: "text", text } : { seq, kind: "other" });
            }
            if (action === "write-if-current") {
                const { expectedSeq, text } = JSON.parse(payload);
                const seq = await currentSeq(key);
                if (expectedSeq === "" || expectedSeq !== seq) return JSON.stringify({ seq, skipped: true });
                await call("write", text, key);
                return JSON.stringify({ seq: await currentSeq(key), skipped: false });
            }
            return call(action, payload, key);
        };
        Object.defineProperty(window, "lanremoteClipboard", {
            configurable: true,
            get: () => inner && bridge,
            set: (fn) => { inner = fn; },
        });
    })();
    const clipboardTestChannel = {
        readyState: "open",
        send(data) { window.clipboardCommands.push(JSON.parse(data)); },
    };
    const clipboardTestSession = { id: "remote-session", invite: "remote-invite", name: "工作站 A" };
    const clipboardOtherChannel = { ...clipboardTestChannel };
    const clipboardRelayChannel = { ...clipboardTestChannel };
    window.clipboardCommands = [];
    window.clipboardSeq = "71";
    window.lanremoteClipboard = (action) => action === "has-files" ? "1" : window.clipboardSeq;
    window.clipboardSelect = (selected) => {
        attachClipboard(selected ? clipboardTestChannel : null, clipboardTestSession);
    };
    window.clipboardSelect(true);
    workspace.hidden = true;
    remote.hidden = false;
    readyClipboard(clipboardTestChannel);
    window.clipboardReceive = (message) => {
        clipboardMessage(clipboardTestChannel, message, JSON.stringify(message));
    };
    const capabilities = {
        type: "capabilities", clipboard: true, clipboardFiles: true, clipboardFileBatches: true,
        clipboardFolders: true,
    };
    window.clipboardReceive(capabilities);
    window.enableDirect = () => {
        clipboardTestSession.name = "eagle";
        window.clipboardReceive({ ...capabilities, clipboardDirect: true });
    };
    window.otherReceive = (message) => clipboardMessage(clipboardOtherChannel, message, JSON.stringify(message));
    window.mockTextTarget = () => {
        window.targetSeq = 20;
        window.targetText = "old";
        window.pasted = [];
        const snapshots = new Map();
        clipboardOtherChannel.send = data => {
            clipboardTestChannel.send(data);
            const command = clipboardCommands.at(-1);
            if (command.type === "clipboard-snapshot") {
                snapshots.set(command.id, targetSeq);
            } else if (command.type === "clipboard-probe" && command.seqOnly) {
                const seq = targetSeq;
                queueMicrotask(() => otherReceive({type:"clipboard-result", id:command.id, seq, unchanged:true}));
            } else if (command.type === "clipboard-paste") {
                // Match the host's clipboardChangedSince check.
                const usedRemote = snapshots.has(command.anchor) && snapshots.get(command.anchor) !== targetSeq;
                if (!usedRemote) {
                    targetText = command.text;
                    targetSeq++;
                }
                pasted.push(targetText);
                queueMicrotask(() => otherReceive({type:"clipboard-result", id:command.id, usedRemote}));
            }
        };
        window.pasteText = () => {
            const shortcut = pasteShortcut();
            const native = () => pasted.push(targetText);
            return shortcut ? performClipboard(shortcut, native) : native();
        };
        window.cutText = noteRemoteClipboardWrite;
    };
    window.selectDirectTarget = (overrides = {}) => {
        attachClipboard(clipboardOtherChannel, { id:"session-b", invite:"invite-b", name:"pc2" });
        readyClipboard(clipboardOtherChannel);
        window.otherReceive({ ...capabilities, clipboardDirect:true, ...overrides });
    };
    window.otherDisconnect = () => detachClipboard(clipboardOtherChannel);
    window.claimFocus = () => clipboardFocusGained();
    window.loseFocus = () => clipboardFocusLost();
    window.pasteShortcut = () => clipboardShortcut({code:"KeyV", ctrlKey:true});
    window.pasteWithFallback = () => { void performClipboard("paste", () => window.nativePaste = true); };
    window.fileRequests = [];
    window.selectOther = () => {
        attachClipboard(clipboardOtherChannel, { ...clipboardTestSession, id: "session-b", name: "工作站 B" });
        readyClipboard(clipboardOtherChannel);
        clipboardMessage(clipboardOtherChannel, capabilities);
    };
    window.selectRelayTarget = () => {
        attachClipboard(clipboardRelayChannel, { id: "session-c", invite: "invite-c", name: "工作站 C" });
        readyClipboard(clipboardRelayChannel);
        clipboardMessage(clipboardRelayChannel, { ...capabilities, clipboardDirect: true });
    };
    window.clipboardStart = (direction) => { void performClipboard(direction); };
    window.clipboardReading = clipboardReading;
    window.hasPriorityTransfers = async () => (await import("./clipboard.js")).clipboardTransfers();
    window.clipboardInput = async () => (await import("./clipboard.js")).noteClipboardInput(clipboardTestChannel);
    window.clipboardDisconnect = () => detachClipboard(clipboardTestChannel);
    window.qualityRequests = [];
    window.sampleClipboardQuality = async (video) => {
        if (active !== clipboardTestSession) {
            active = Object.assign(clipboardTestSession, {
                key: "clipboard-telemetry", hasFrame: true, picture: document.createElement("div"),
                video: document.createElement("video"), peer: {}, control: clipboardTestChannel,
            });
            sessions.set(active.key, active);
            screen.focus();
            captured = true;
        }
        active.peer.getStats = async () => new Map([
            ["v", video],
            ["transport", { type: "transport", selectedCandidatePairId: "pair" }],
            ["pair", { currentRoundTripTime: 0.035 }],
        ]);
        await updateStats(active);
    };
    const originalFetch = window.fetch;
    window.fetch = (url, options) => {
        if (!url.startsWith("/api/host/clipboard/")) return originalFetch(url, options);
        if (url === "/api/host/clipboard/quality") {
            qualityRequests.push({ method: options.method, headers: options.headers, body: JSON.parse(options.body) });
            return Promise.resolve(new Response(null, { status: 204 }));
        }
        window.clipboardRequest = {
            url, headers: options.headers, body: JSON.parse(options.body),
        };
        window.fileRequests.push(window.clipboardRequest);
        if (window.clipboardError) {
            return Promise.resolve(Response.json({ error: window.clipboardError }, { status: 409 }));
        }
        if (window.clipboardRequest.body.probe) {
            return Promise.resolve(Response.json(window.probeResult || { count: 128, seq: Number(window.clipboardSeq) }));
        }
        const stream = new ReadableStream({
            start(controller) {
                options.signal.addEventListener("abort", () => {
                    window.clipboardAborted = true;
                    controller.error(options.signal.reason);
                }, { once: true });
                window.clipboardChunk = (text, done) => {
                    controller.enqueue(new TextEncoder().encode(text));
                    if (done) controller.close();
                };
            },
        });
        return Promise.resolve(new Response(stream, {
            headers: { "Content-Type": "application/x-ndjson; charset=utf-8" },
        }));
    };
"""


class ClipboardFileProgressTest(unittest.TestCase):
    # The desktop platform selects the paste path. Linux/macOS read the
    # controller clipboard directly; Windows uses the native snapshot bridge.
    PLATFORM = "linux"

    @classmethod
    def setUpClass(cls):
        playwright = sync_playwright().start()
        cls.addClassCleanup(playwright.stop)
        cls.browser = playwright.chromium.launch(channel=os.getenv("LINZHUO_TEST_BROWSER"))
        cls.addClassCleanup(cls.browser.close)

    def setUp(self):
        self.page = self.browser.new_page(locale="zh-CN")
        self.addCleanup(self.page.close)
        self.page.add_init_script(f"window.__linzhuoPlatform = {self.PLATFORM!r};")
        self.page.route("**/*", lambda route: serve_viewer(route, CLIPBOARD_TEST_SETUP))
        self.page.goto(ORIGIN + "/#desktop=test-key")
        self.page.wait_for_function("typeof window.clipboardStart === 'function'")
        self.transfer = self.page.locator("#clipboard-file-feedback")
        self.card = self.transfer.locator(".clipboard-transfer")
        self.stage = self.card.locator(".transfer-stage")
        self.meter = self.card.get_by_role("progressbar")
        self.stats = self.card.locator(".transfer-stats")
        self.action = self.card.locator(".transfer-action")
        self.priority = self.card.get_by_role("button", name="优先远控")
        self.full_speed = self.card.get_by_role("button", name="全速复制")

    def event(self, **event):
        self.page.evaluate(r"(e) => clipboardChunk(JSON.stringify(e) + '\n', e.done === true)", event)

    def assert_next_paste_is_native(self):
        """Nothing new on the controller: Ctrl+V must paste the target's own clipboard."""
        if self.PLATFORM != "windows":
            self.assertEqual(self.page.evaluate("pasteShortcut()"), "")
            return
        # Windows rechecks the controller on every Ctrl+V (dictation changes
        # it without a focus event), then pastes natively when nothing is new.
        self.assertEqual(self.page.evaluate("pasteShortcut()"), "paste")
        before = self.page.evaluate("clipboardCommands.length")
        self.page.evaluate("window.nativePaste = false; pasteWithFallback()")
        self.page.wait_for_function("window.nativePaste === true")
        sent = self.page.evaluate(f"clipboardCommands.slice({before}).map(c => c.type)")
        for kind in ("clipboard-paste", "clipboard-paste-chunk", "clipboard-paste-files", "clipboard-paste-image"):
            self.assertNotIn(kind, sent)

    def prompt_download(self, count=1, folders=1):
        self.page.evaluate("clipboardStart('copy')")
        command = self.page.evaluate("clipboardCommands.at(-1)")
        self.assertEqual(command["type"], "clipboard-copy")
        self.assertTrue(command["fileBatches"])
        self.assertTrue(command["folders"])
        self.page.evaluate(
            """(e) => clipboardReceive({type:"clipboard-result", fileBatch:"remote-batch", ...e})""",
            dict(id=command["id"], fileCount=count, folders=folders, name="项目文件"),
        )
        expect(self.transfer).to_be_hidden()
        self.page.evaluate("selectRelayTarget()")
        expect(self.transfer).to_be_hidden()
        self.page.evaluate("clipboardStart('paste')")
        expect(self.card.locator(".transfer-note")).to_contain_text("来源设备不支持局域网直传")
        self.assertEqual(self.page.evaluate("fileRequests"), [])
        self.card.get_by_role("button", name="复制到主控").click()
        expect(self.priority).to_be_visible()
        expect(self.card.locator(".transfer-name")).to_have_text("项目文件")
        self.assertTrue(self.page.evaluate("typeof clipboardRequest === 'undefined'"))

    def start_download(self, count=1, folders=1):
        self.prompt_download(count, folders)
        self.full_speed.click()
        self.page.wait_for_function("typeof window.clipboardChunk === 'function'")
        request = self.page.evaluate("clipboardRequest")
        self.assertEqual(request["body"]["fileBatch"], "remote-batch")
        self.assertEqual(request["body"]["expectedCount"], count)
        self.assertEqual(request["body"]["expectedSeq"], 71)
        self.assertTrue(request["body"]["fullSpeed"])
        self.assertFalse(self.page.evaluate("hasPriorityTransfers()"))

    def start_upload(self):
        self.page.evaluate("clipboardStart('paste')")
        expect(self.priority).to_be_visible()
        expect(self.card.locator(".transfer-warning")).to_contain_text("可能占满带宽，导致远控画面暂停")
        self.assertTrue(self.page.evaluate("clipboardRequest.body.probe"))
        self.assertFalse(self.page.evaluate("hasPriorityTransfers()"))
        self.priority.click()
        self.page.wait_for_function("typeof window.clipboardChunk === 'function'")
        self.assertTrue(self.page.evaluate("hasPriorityTransfers()"))
        self.assertFalse(self.page.evaluate("clipboardRequest.body.fullSpeed"))
        self.assertEqual(self.page.evaluate("clipboardRequest.body.expectedSeq"), 71)

    def select_remote(self, early=False):
        self.page.evaluate("enableDirect(); clipboardStart('copy')")
        request = self.page.evaluate("clipboardCommands.at(-1)")
        self.assertTrue(request["folders"])
        if early:
            self.page.evaluate("selectDirectTarget(); clipboardStart('paste')")
            self.assertFalse(self.page.evaluate("clipboardReading()"))
        self.page.evaluate("""id => clipboardReceive({type:"clipboard-result", id,
            fileBatch:"source-batch", fileCount:1, folders:1, name:"工程项目"})""", request["id"])
        if not early:
            expect(self.transfer).to_be_hidden()
        self.assertEqual(self.page.evaluate("fileRequests"), [])

    def start_direct(self, early=False, full=False, anchor=False):
        self.select_remote(early=early)
        if not early:
            self.page.evaluate("selectDirectTarget({clipboardAnchor:true}); claimFocus()" if anchor else "selectDirectTarget()")
            expect(self.transfer).to_be_hidden()
            if anchor:
                self.page.evaluate("""() => {
                    const p = clipboardCommands.findLast(c => c.type === "clipboard-probe" && c.seqOnly);
                    otherReceive({type:"clipboard-result", id:p.id, seq:10, unchanged:true});
                }""")
            self.assertEqual(self.page.evaluate("pasteShortcut()"), "paste")
            self.page.evaluate("clipboardStart('paste')")
            if anchor:
                self.page.wait_for_function("clipboardCommands.filter(c => c.type === 'clipboard-probe' && c.seqOnly).length === 2")
                self.page.evaluate("""() => {
                    const p = clipboardCommands.findLast(c => c.type === "clipboard-probe" && c.seqOnly);
                    otherReceive({type:"clipboard-result", id:p.id, seq:10, unchanged:true});
                }""")
        expect(self.stage).to_have_text("选择传输速度")
        expect(self.card.locator(".transfer-route")).to_have_text("eagle → pc2 局域网直传")
        expect(self.card.locator(".transfer-path")).to_contain_text("不经过主控，不占主控硬盘")
        expect(self.card.locator(".transfer-path")).to_contain_text("暂存")
        self.assertEqual(self.page.evaluate("fileRequests"), [])
        (self.full_speed if full else self.priority).click()
        self.page.wait_for_function("typeof clipboardChunk === 'function'")
        requests = self.page.evaluate("fileRequests")
        self.assertEqual(len(requests), 1)
        self.assertEqual(requests[0]["url"], "/api/host/clipboard/direct-files")
        self.assertEqual(requests[0]["headers"]["X-LanRemote-Desktop"], "test-key")
        self.assertEqual(requests[0]["body"], dict(invite="invite-b", session="session-b",
            sourceInvite="remote-invite", sourceSession="remote-session", fileBatch="source-batch",
            expectedCount=1, fullSpeed=full))
        self.assertEqual(self.page.evaluate("hasPriorityTransfers()"), not full)

    def test_direct_keeps_anchor_progress_and_pastes_only_destination_batch(self):
        self.start_direct(anchor=True)
        self.event(completed=0, total=1, folders=1, filesDone=1, filesTotal=9, bytes=512, totalBytes=1024)
        expect(self.stage).to_have_text("正在直传")
        expect(self.meter).to_have_js_property("value", 0.5)
        self.event(done=True, batch="destination-batch", count=1, folders=1, filesTotal=9)
        expect(self.stage).to_have_text("正在请求粘贴")
        commands = self.page.evaluate("clipboardCommands")
        self.assertEqual([c["type"] for c in commands], [
            "clipboard-copy", "clipboard-probe", "clipboard-snapshot", "clipboard-probe", "clipboard-paste-files",
        ])
        paste = commands[-1]
        self.assertEqual(paste["anchor"], commands[2]["id"])
        self.assertNotIn("clipboardOnly", paste)
        self.assertEqual(paste["fileBatch"], "destination-batch")
        self.assertEqual(paste["fileCount"], 1)
        self.page.evaluate("id => otherReceive({type:'clipboard-result',id})", paste["id"])
        expect(self.stage).to_have_text("已发送粘贴请求")
        self.assertFalse(self.page.evaluate("hasPriorityTransfers()"))
        self.assert_next_paste_is_native()
        self.assertEqual(len(self.page.evaluate("fileRequests")), 1)

    def test_direct_early_paste_and_switch_stage_on_destination(self):
        self.start_direct(early=True, full=True)
        self.page.evaluate("clipboardSelect(true)")
        expect(self.transfer).to_be_hidden()
        self.event(done=True, batch="target", count=1)
        self.page.wait_for_function("clipboardCommands.length === 2")
        paste = self.page.evaluate("clipboardCommands.at(-1)")
        self.assertTrue(paste["clipboardOnly"])
        self.page.evaluate("id => otherReceive({type:'clipboard-result',id,clipboardOnly:true})", paste["id"])
        self.page.evaluate("selectDirectTarget()")
        expect(self.stage).to_have_text("已复制到对方剪贴板")
        expect(self.card.locator(".transfer-note")).to_contain_text("Ctrl+V")

    def test_direct_fails_closed_without_upload_or_stale_paste(self):
        self.start_direct()
        self.event(error="来源文件已更改")
        expect(self.stage).to_have_text("复制失败")
        expect(self.card.locator(".transfer-note")).to_contain_text("未改用主控中转")
        self.page.evaluate("pasteWithFallback()")
        expect(self.page.locator("#clipboard-feedback")).to_contain_text("请重新复制")
        self.assertTrue(self.page.evaluate("!window.nativePaste"))
        self.assertEqual(len(self.page.evaluate("fileRequests")), 1)
        self.assertEqual(len(self.page.evaluate("clipboardCommands")), 1)

    def test_direct_cancel_confirmation_does_not_reuse_reference(self):
        self.select_remote()
        self.page.evaluate("selectDirectTarget(); clipboardStart('paste')")
        expect(self.priority).to_be_visible()
        self.action.click()
        expect(self.stage).to_have_text("已取消传输")
        self.page.evaluate("clipboardStart('paste')")
        expect(self.page.locator("#clipboard-feedback")).to_contain_text("请重新复制")
        self.assertEqual(self.page.evaluate("fileRequests"), [])

    def test_direct_cancel_does_not_permanently_lock_target_local_paste(self):
        self.select_remote()
        self.page.evaluate("selectDirectTarget(); clipboardStart('paste')")
        expect(self.priority).to_be_visible()
        self.action.click()
        expect(self.stage).to_have_text("已取消传输")
        # First Ctrl+V with no new copy fails closed once to avoid stale/wrong paste.
        self.page.evaluate("window.nativePaste = false; pasteWithFallback()")
        expect(self.page.locator("#clipboard-feedback")).to_contain_text("请重新复制")
        self.assertFalse(self.page.evaluate("window.nativePaste"))
        # Subsequent Ctrl+V on target PC must never remain permanently locked out.
        self.assert_next_paste_is_native()
        self.page.evaluate("window.nativePaste = false; pasteWithFallback()")
        self.page.wait_for_function("window.nativePaste === true")
        self.assertEqual(self.page.evaluate("fileRequests"), [])

    def test_direct_cancel_allows_immediate_paste_after_target_right_click_copy(self):
        self.select_remote()
        self.page.evaluate("""() => {
            selectDirectTarget({ clipboardAnchor: true });
            const initProbe = clipboardCommands.findLast(c => c.type === 'clipboard-probe' && c.seqOnly);
            if (initProbe) otherReceive({ type: 'clipboard-result', id: initProbe.id, seq: 10, unchanged: true });
            clipboardStart('paste');
        }""")
        self.page.wait_for_function("clipboardCommands.filter(c => c.type === 'clipboard-probe' && c.seqOnly).length >= 2")
        self.page.evaluate("""() => {
            const p = clipboardCommands.findLast(c => c.type === 'clipboard-probe' && c.seqOnly);
            otherReceive({ type: 'clipboard-result', id: p.id, seq: 10, unchanged: true });
        }""")
        expect(self.priority).to_be_visible()
        self.action.click()
        expect(self.stage).to_have_text("已取消传输")
        # User copies inside pc2 via right-click/app Copy button (remote seq 10 -> 11; controller seq stays 71).
        self.page.evaluate("window.nativePaste = false; pasteWithFallback()")
        self.page.wait_for_function("clipboardCommands.filter(c => c.type === 'clipboard-probe' && c.seqOnly).length >= 3")
        self.page.evaluate("""() => {
            const p = clipboardCommands.findLast(c => c.type === 'clipboard-probe' && c.seqOnly);
            otherReceive({ type: 'clipboard-result', id: p.id, seq: 11, unchanged: true });
        }""")
        self.page.wait_for_function("window.nativePaste === true")
        expect(self.page.locator("#clipboard-feedback")).to_be_hidden()
        self.assertEqual(self.page.evaluate("fileRequests"), [])

    def test_target_right_click_copy_wins_over_stale_remote_file_selection(self):
        self.select_remote()
        self.page.evaluate("""() => {
            selectDirectTarget({ clipboardAnchor: true });
            const initProbe = clipboardCommands.findLast(c => c.type === 'clipboard-probe' && c.seqOnly);
            if (initProbe) otherReceive({ type: 'clipboard-result', id: initProbe.id, seq: 20, unchanged: true });
            window.nativePaste = false;
            pasteWithFallback();
        }""")
        self.page.wait_for_function("clipboardCommands.filter(c => c.type === 'clipboard-probe' && c.seqOnly).length >= 2")
        self.page.evaluate("""() => {
            const p = clipboardCommands.findLast(c => c.type === 'clipboard-probe' && c.seqOnly);
            otherReceive({ type: 'clipboard-result', id: p.id, seq: 21, unchanged: true });
        }""")
        self.page.wait_for_function("window.nativePaste === true")
        expect(self.transfer).to_be_hidden()
        expect(self.page.locator("#clipboard-feedback")).to_be_hidden()
        self.assertEqual(self.page.evaluate("fileRequests"), [])

    def test_direct_source_disconnect_stops_transfer(self):
        self.start_direct()
        self.page.evaluate("clipboardDisconnect()")
        expect(self.stage).to_have_text("复制失败")
        self.assertTrue(self.page.evaluate("clipboardAborted"))
        self.assertFalse(self.page.evaluate("hasPriorityTransfers()"))
        self.assertEqual(len(self.page.evaluate("clipboardCommands")), 1)

    def test_direct_target_disconnect_stops_transfer(self):
        self.start_direct()
        self.page.evaluate("otherDisconnect(); clipboardSelect(true)")
        expect(self.transfer).to_be_hidden()
        self.assertTrue(self.page.evaluate("clipboardAborted"))
        self.assertFalse(self.page.evaluate("hasPriorityTransfers()"))
        self.assertEqual(len(self.page.evaluate("clipboardCommands")), 1)

    def test_direct_same_host_paste_and_explicit_controller_download(self):
        self.select_remote()
        self.page.evaluate("pasteWithFallback()")
        self.page.wait_for_function("window.nativePaste === true")
        self.assertEqual(self.page.evaluate("fileRequests"), [])
        # A tab switch stays silent. Pasting on the incompatible destination
        # offers a controller relay but never starts it automatically.
        self.page.evaluate("selectOther()")
        expect(self.transfer).to_be_hidden()
        self.page.evaluate("clipboardStart('paste')")
        expect(self.card.locator(".transfer-note")).to_contain_text("不支持局域网直传")
        self.card.get_by_role("button", name="复制到主控").click()
        expect(self.stage).to_have_text("复制到主控")
        self.assertEqual(self.page.evaluate("fileRequests"), [])
        self.priority.click()
        self.page.wait_for_function("fileRequests.length === 1")
        self.assertEqual(self.page.evaluate("clipboardRequest.url"), "/api/host/clipboard/pull-files")
        self.assertEqual(self.page.evaluate("clipboardRequest.body.session"), "remote-session")
        self.event(done=True, count=1, folders=1, seq=72)
        expect(self.stage).to_have_text("已复制到本机剪贴板")

    def test_direct_legacy_target_needs_explicit_controller_relay(self):
        self.select_remote()
        self.page.evaluate("selectDirectTarget({clipboardFolders:false}); clipboardStart('paste')")
        expect(self.card.locator(".transfer-note")).to_contain_text("只能经主控中转，会占用主控磁盘")
        expect(self.page.locator("#clipboard-feedback")).to_contain_text("不支持局域网直传")
        self.assertEqual(self.page.evaluate("fileRequests"), [])
        self.card.get_by_role("button", name="复制到主控").click()
        expect(self.stage).to_have_text("复制到主控")
        self.priority.click()
        self.page.wait_for_function("fileRequests.length === 1")
        self.assertEqual(self.page.evaluate("clipboardRequest.url"), "/api/host/clipboard/pull-files")
        self.assertEqual(self.page.evaluate("clipboardRequest.body.session"), "remote-session")

    def test_direct_rejects_clipboard_change_and_replaced_selection(self):
        self.select_remote()
        self.page.evaluate("selectDirectTarget(); clipboardStart('paste')")
        expect(self.priority).to_be_visible()
        self.page.evaluate("clipboardSeq = '72'")
        self.full_speed.click()
        expect(self.stage).to_have_text("已跳过复制")
        self.assertEqual(self.page.evaluate("fileRequests"), [])

    def test_direct_lost_focus_only_stages_after_completion(self):
        self.start_direct()
        self.page.evaluate("loseFocus()")
        expect(self.card.locator(".transfer-note")).to_contain_text("请手动粘贴")
        self.event(done=True, count=1, batch="target-batch")
        expect(self.stage).to_have_text("正在请求粘贴")
        self.assertTrue(self.page.evaluate("clipboardCommands.at(-1).clipboardOnly"))

    def test_direct_malformed_batch_never_pastes_or_retries(self):
        self.start_direct()
        self.event(done=True, count=2, batch="target-batch")
        expect(self.stage).to_have_text("复制失败")
        expect(self.card.locator(".transfer-note")).to_contain_text("结果不完整")
        self.assertEqual(len(self.page.evaluate("clipboardCommands")), 1)
        self.assertEqual(len(self.page.evaluate("fileRequests")), 1)

    def test_direct_new_source_copy_invalidates_previous_confirmation(self):
        self.select_remote()
        self.page.evaluate("selectDirectTarget(); clipboardStart('paste')")
        expect(self.priority).to_be_visible()
        self.page.evaluate("clipboardSelect(true); clipboardStart('copy')")
        self.page.evaluate("""clipboardReceive({type:"clipboard-result", id:clipboardCommands.at(-1).id,
            fileBatch:"new-batch", fileCount:1, folders:1, name:"新文件夹"})""")
        self.page.evaluate("selectDirectTarget(); clipboardStart('paste')")
        expect(self.card.locator(".transfer-name")).to_have_text("新文件夹")
        self.priority.click()
        self.page.wait_for_function("fileRequests.length === 1")
        self.assertEqual(self.page.evaluate("clipboardRequest.body.fileBatch"), "new-batch")

    def test_direct_local_copy_replaces_selection_before_switch(self):
        self.select_remote()
        self.page.evaluate("clipboardSeq = '72'; selectDirectTarget()")
        expect(self.transfer).to_be_hidden()
        self.page.evaluate("clipboardStart('paste')")
        expect(self.priority).to_be_visible()
        self.assertTrue(self.page.evaluate("clipboardRequest.body.probe"))
        self.assertEqual(self.page.evaluate("clipboardRequest.url"), "/api/host/clipboard/paste-files")

    def test_direct_source_closed_before_paste_discards_selection(self):
        self.select_remote()
        self.page.evaluate("selectDirectTarget(); clipboardDisconnect(); pasteWithFallback()")
        expect(self.transfer).to_be_hidden()
        expect(self.page.locator("#clipboard-feedback")).to_contain_text("请重新复制")
        self.assertTrue(self.page.evaluate("!window.nativePaste"))
        self.assertEqual(self.page.evaluate("fileRequests"), [])

    def test_upload_progress_and_batch_paste(self):
        self.start_upload()
        expect(self.stage).to_have_text("正在准备")
        expect(self.card.locator(".transfer-route")).to_have_text("本机 → 工作站 A")
        expect(self.meter).to_be_visible()
        self.page.wait_for_function("typeof window.clipboardChunk === 'function'")
        request = self.page.evaluate("clipboardRequest")
        self.assertEqual(request["headers"]["Accept"], "application/x-ndjson")
        self.assertTrue(request["body"]["useBatch"])
        self.assertTrue(request["body"]["folders"])
        self.page.evaluate("""() => {
            clipboardChunk('{"completed":0,"total":128}\\n{"completed":64,', false);
            clipboardChunk('"total":128}\\n', false);
        }""")
        expect(self.stage).to_have_text("正在上传")
        expect(self.stats).to_have_text("64/128 个文件")
        expect(self.meter).to_have_js_property("value", 0.5)
        self.page.evaluate("clipboardSelect(false)")
        expect(self.transfer).to_be_hidden()
        self.page.evaluate("clipboardSelect(true)")
        expect(self.stats).to_have_text("64/128 个文件")
        self.page.evaluate("""() => {
            clipboardChunk('{"done":true,"batch":"uploaded-batch","count":128,"seq":71}\\n', true);
        }""")
        expect(self.stage).to_have_text("正在请求粘贴")
        self.assertFalse(self.page.evaluate("hasPriorityTransfers()"))
        expect(self.action).to_be_hidden()
        command = self.page.evaluate("clipboardCommands.at(-1)")
        self.assertEqual(command["type"], "clipboard-paste-files")
        self.assertEqual(command["fileBatch"], "uploaded-batch")
        self.assertEqual(command["fileCount"], 128)
        self.assertNotIn("files", command)
        self.page.evaluate("(id) => clipboardReceive({type:'clipboard-result',id})", command["id"])
        expect(self.stage).to_have_text("已发送粘贴请求")
        expect(self.stats).to_have_text("128 个文件")
        expect(self.page.locator("#clipboard-feedback")).to_be_hidden()
        self.action.click()
        expect(self.transfer).to_be_hidden()

    def test_download_does_not_report_success_for_missing_final_event(self):
        self.start_download(37, 0)
        expect(self.stage).to_have_text("正在下载")
        expect(self.stats).to_have_text("0/37 个文件")
        self.page.evaluate("""() => {
            clipboardChunk('{"completed":11,"total":37}\\n', false);
        }""")
        expect(self.stats).to_have_text("11/37 个文件")
        self.page.evaluate("clipboardChunk('', true)")
        expect(self.transfer).to_contain_text("文件传输未完成，请重试")
        expect(self.card).to_have_attribute("data-state", "error")
        self.action.click()
        expect(self.transfer).to_be_hidden()

    def test_disconnect_aborts_upload_and_clears_status(self):
        self.start_upload()
        expect(self.transfer).to_be_visible()
        self.page.evaluate("clipboardDisconnect()")
        expect(self.transfer).to_be_hidden()
        self.assertTrue(self.page.evaluate("clipboardAborted"))
        self.assertFalse(self.page.evaluate("hasPriorityTransfers()"))
        self.assertEqual(self.page.evaluate("clipboardCommands"), [])

    def test_nested_folder_byte_progress_and_cancel_upload(self):
        self.page.set_viewport_size({"width": 350, "height": 460})
        self.page.evaluate("window.probeResult = {count:1, folders:1, seq:71, name:'工程资料'}")
        self.start_upload()
        name = "工程资料" * 30
        self.event(scanning=True, folders=1, name=name, completed=0, total=1)
        expect(self.stage).to_have_text("正在准备")
        expect(self.meter).to_have_js_property("position", -1)
        self.event(folders=1, completed=0, total=1, filesDone=1, filesTotal=22, bytes=512, totalBytes=2048)
        expect(self.stage).to_have_text("正在上传")
        expect(self.stats).to_have_text("1 个文件夹 · 1/22 个文件 · 512 B / 2 KiB")
        expect(self.meter).to_have_js_property("value", 0.25)
        expect(self.card.locator(".transfer-name")).to_have_text(name)
        expect(self.card.locator(".transfer-percent")).to_have_text("25%")
        expect(self.action).to_be_in_viewport()
        self.assertFalse(self.page.evaluate("clipboardReading()"))
        self.page.locator("#screen").focus()
        self.action.click()
        expect(self.page.locator("#screen")).to_be_focused()
        expect(self.stage).to_have_text("已取消传输")
        self.assertTrue(self.page.evaluate("clipboardAborted"))
        self.assertFalse(self.page.evaluate("hasPriorityTransfers()"))
        self.assertFalse(self.page.evaluate("clipboardReading()"))
        self.assertEqual(self.page.evaluate("clipboardCommands"), [])

    def test_download_empty_folder_and_paste_in_second_session(self):
        self.start_download()
        expect(self.card.locator(".transfer-route")).to_have_text("工作站 A → 本机")
        self.event(name="空文件夹", completed=0, total=1, folders=1, filesTotal=0)
        self.page.evaluate("selectOther(); clipboardStart('paste')")
        expect(self.transfer).to_be_hidden()
        expect(self.page.locator("#clipboard-feedback")).to_contain_text("请等复制完成")
        self.assertEqual(self.page.evaluate("clipboardRequest.url"), "/api/host/clipboard/pull-files")
        self.assertFalse(self.page.evaluate("clipboardReading()"))
        self.page.evaluate("clipboardSeq = '72'")
        self.event(done=True, count=1, folders=1, filesTotal=0, seq=72)
        expect(self.page.locator("#clipboard-feedback")).to_contain_text("已从工作站 A")
        expect(self.priority).to_be_visible()
        expect(self.card.locator(".transfer-route")).to_have_text("本机 → 工作站 B")
        self.assertEqual(self.page.evaluate("clipboardRequest.body.session"), "session-b")
        self.page.evaluate("selectRelayTarget()")
        expect(self.stage).to_have_text("已复制到本机剪贴板")
        expect(self.stats).to_have_text("1 个文件夹 · 0 个文件")
        expect(self.card.locator(".transfer-note")).to_contain_text("Ctrl+V")

    def test_waiting_paste_skips_stale_clipboard_on_failed_download(self):
        self.start_download()
        self.page.evaluate("selectOther(); clipboardStart('paste')")
        self.event(done=True, skipped=True)
        expect(self.page.locator("#clipboard-feedback")).to_contain_text("已取消粘贴")
        self.assertEqual(self.page.evaluate("clipboardRequest.url"), "/api/host/clipboard/pull-files")
        self.assertEqual(len(self.page.evaluate("clipboardCommands")), 1)
        expect(self.transfer).to_be_hidden()

    def test_switching_while_waiting_for_manifest_requires_explicit_relay(self):
        self.page.evaluate("clipboardStart('copy'); selectOther(); clipboardStart('paste')")
        self.page.evaluate("""clipboardReceive({type:"clipboard-result", id:clipboardCommands[0].id,
                            fileBatch:"remote-batch", fileCount:1, folders:1})""")
        expect(self.page.locator("#clipboard-feedback")).to_contain_text("不支持局域网直传")
        self.assertFalse(self.page.evaluate("clipboardReading()"))
        self.assertTrue(self.page.evaluate("typeof clipboardRequest === 'undefined'"))
        self.card.get_by_role("button", name="复制到主控").click()
        expect(self.priority).to_be_visible()
        self.assertEqual(self.page.evaluate("fileRequests"), [])
        self.page.evaluate("clipboardSelect(true)")
        expect(self.transfer).to_be_hidden()
        self.page.evaluate("selectOther()")
        expect(self.priority).to_be_visible()

    def test_skipped_download_keeps_newer_clipboard(self):
        self.start_download()
        self.event(done=True, skipped=True)
        expect(self.stage).to_have_text("已跳过复制")
        expect(self.card.locator(".transfer-note")).to_contain_text("本机剪贴板已有新内容")
        expect(self.meter).to_be_hidden()
        self.action.click()
        expect(self.transfer).to_be_hidden()

    def test_legacy_host_preserves_file_batch_support_without_folders(self):
        self.page.evaluate("""() => {
            clipboardReceive({type:'capabilities',clipboard:true,clipboardFiles:true,clipboardFileBatches:true});
            window.clipboardError = '请更新对方的邻桌后重试';
            clipboardStart('paste');
        }""")
        expect(self.stage).to_have_text("复制失败")
        expect(self.transfer).to_contain_text("请更新对方的邻桌")
        body = self.page.evaluate("clipboardRequest.body")
        self.assertTrue(body["useBatch"])
        self.assertNotIn("folders", body)
        self.action.click()
        self.page.evaluate("clipboardStart('copy')")
        command = self.page.evaluate("clipboardCommands.at(-1)")
        self.assertTrue(command["fileBatches"])
        self.assertNotIn("folders", command)
        self.page.evaluate(
            """id => clipboardReceive({type:'clipboard-result',id,error:'暂不支持直接复制粘贴文件夹，请选择文件'})""",
            command["id"],
        )
        expect(self.transfer).to_contain_text("对方版本不支持复制文件夹")

    def test_error_before_remote_manifest_is_dismissible(self):
        self.page.evaluate("""() => {
            clipboardStart("copy");
            clipboardReceive({type:"clipboard-result",id:clipboardCommands.at(-1).id,fileError:true,error:"项目不可读"});
        }""")
        expect(self.stage).to_have_text("复制失败")
        expect(self.transfer).to_contain_text("项目不可读")
        expect(self.action).to_have_text("关闭")

    def test_folder_upload_full_speed_after_input_only_stages_clipboard(self):
        self.page.evaluate("""() => {
            window.__linzhuoPlatform = "windows";
            clipboardReceive({type:"capabilities", clipboard:true, clipboardFiles:true,
                clipboardFileBatches:true, clipboardFolders:true, hostOS:"darwin"});
            window.probeResult = {count:1,folders:1,name:'项目文件',seq:71};
            clipboardStart('paste');
        }""")
        expect(self.priority).to_be_visible()
        expect(self.stats).to_have_text("1 个文件夹")
        self.assertFalse(self.page.evaluate("clipboardReading()"))
        self.page.evaluate("clipboardInput()")
        self.full_speed.click()
        self.page.wait_for_function("typeof window.clipboardChunk === 'function'")
        self.assertTrue(self.page.evaluate("clipboardRequest.body.fullSpeed"))
        expect(self.card.locator(".transfer-note")).to_have_text("全速复制 · 完成后请手动粘贴")
        self.event(done=True, count=1, folders=1, filesTotal=22, batch="one-folder")
        self.page.wait_for_function("clipboardCommands.length === 1")
        command = self.page.evaluate("clipboardCommands[0]")
        self.assertTrue(command["clipboardOnly"])
        self.assertEqual(command["fileCount"], 1)
        self.page.evaluate("""id => clipboardReceive({type:"clipboard-result",id,clipboardOnly:true})""", command["id"])
        expect(self.stage).to_have_text("已复制到对方剪贴板")
        expect(self.stats).to_have_text("1 个文件夹 · 22 个文件")
        expect(self.card.locator(".transfer-note")).to_contain_text("Win+V")

    def test_switch_while_uploading_prevents_paste_into_unattended_session(self):
        self.start_upload()
        self.page.evaluate("selectOther()")
        expect(self.transfer).to_be_hidden()
        self.assertTrue(self.page.evaluate("hasPriorityTransfers()"))
        self.event(done=True, batch="uploaded", count=128)
        self.page.wait_for_function("clipboardCommands.length === 1")
        self.assertTrue(self.page.evaluate("clipboardCommands[0].clipboardOnly"))
        self.assertFalse(self.page.evaluate("hasPriorityTransfers()"))

    def test_cancel_download_confirmation_sends_no_request(self):
        self.prompt_download()
        self.action.click()
        expect(self.stage).to_have_text("已取消传输")
        self.assertTrue(self.page.evaluate("typeof clipboardRequest === 'undefined'"))

    def test_confirmation_remains_on_original_session_and_blocks_click_through(self):
        self.prompt_download()
        self.assertTrue(self.card.evaluate("""card => {
            const box = card.getBoundingClientRect();
            return card.contains(document.elementFromPoint(box.left + 6, box.top + 30));
        }"""))
        self.page.evaluate("selectOther(); clipboardStart('paste')")
        expect(self.transfer).to_be_hidden()
        expect(self.page.locator("#clipboard-feedback")).to_contain_text("请先回到工作站 C")
        self.page.evaluate("selectRelayTarget()")
        expect(self.priority).to_be_visible()
        self.page.evaluate("clipboardSeq = '72'; window.dispatchEvent(new Event('focus'))")
        expect(self.stage).to_have_text("已跳过复制")
        self.assertTrue(self.page.evaluate("typeof clipboardRequest === 'undefined'"))

    def test_legacy_host_does_not_paste_after_input(self):
        self.page.evaluate("""() => {
            clipboardReceive({type:"capabilities", clipboard:true, clipboardFiles:true, clipboardFileBatches:true});
        }""")
        self.start_upload()
        self.page.evaluate("clipboardInput()")
        expect(self.stage).to_have_text("已跳过复制")
        expect(self.card.locator(".transfer-note")).to_contain_text("对方版本不支持后台复制")
        self.assertTrue(self.page.evaluate("clipboardAborted"))
        self.assertEqual(self.page.evaluate("clipboardCommands"), [])

    def test_new_selection_while_confirming_cancels_upload(self):
        self.page.evaluate("clipboardStart('paste')")
        expect(self.priority).to_be_visible()
        self.page.evaluate("clipboardSeq = '72'")
        self.priority.click()
        expect(self.stage).to_have_text("已跳过复制")
        self.assertTrue(self.page.evaluate("clipboardRequest.body.probe"))
        self.assertTrue(self.page.evaluate("typeof window.clipboardChunk === 'undefined'"))
        self.assertFalse(self.page.evaluate("hasPriorityTransfers()"))

    def test_new_selection_while_confirming_cancels_download(self):
        self.prompt_download()
        self.page.evaluate("clipboardSeq = '72'")
        self.full_speed.click()
        expect(self.stage).to_have_text("已跳过复制")
        self.assertTrue(self.page.evaluate("typeof clipboardRequest === 'undefined'"))

    def test_large_text_preserves_chunked_transfer(self):
        self.page.evaluate("""() => {
            window.lanremoteClipboard = action => ({seq:"71","has-files":"0",read:"a".repeat(4194304)})[action];
            claimFocus();
            clipboardStart('paste');
        }""")
        self.page.wait_for_function("clipboardCommands.length > 1")
        self.assertTrue(self.page.evaluate("""() => clipboardCommands.every((c, i) =>
            c.type === 'clipboard-paste-chunk' && c.id === clipboardCommands[0].id &&
            c.seq === i && c.total === clipboardCommands.length)"""))
        self.assertEqual(self.page.evaluate("clipboardCommands.reduce((n, c) => n + c.data.length, 0)"), 4194304)
        expect(self.transfer).to_be_hidden()

    def test_plain_text_does_not_need_confirmation(self):
        self.page.evaluate("""() => {
            window.lanremoteClipboard = action => ({seq:"71","has-files":"0",read:"示例文字"})[action];
            claimFocus();
            clipboardStart('paste');
        }""")
        self.page.wait_for_function("clipboardCommands.length === 1")
        self.assertEqual(self.page.evaluate("clipboardCommands[0].text"), "示例文字")
        self.assertTrue(self.page.evaluate("typeof clipboardRequest === 'undefined'"))
        expect(self.transfer).to_be_hidden()

    def switch_with_pending_text(self, *, shortcut):
        # A's copy (Ctrl+C) or leave probe (app Copy) completes only after B has focus.
        self.page.evaluate("""shortcut => {
            window.localText = "original";
            window.lanremoteClipboard = async (action, text) => {
                if (action === "write") {
                    localText = text;
                    clipboardSeq = String(Number(clipboardSeq) + 1);
                    return;
                }
                return {seq:clipboardSeq, "has-files":"0", read:localText}[action];
            };
            clipboardReceive({type:"capabilities", clipboard:true, clipboardAnchor:true});
            clipboardReceive({type:"clipboard-result", id:clipboardCommands.at(-1).id, seq:10, unchanged:true});
            claimFocus();
            if (shortcut) clipboardStart("copy");
            loseFocus();
            mockTextTarget();
            selectDirectTarget({clipboardAnchor:true});
            claimFocus();
        }""", shortcut)
        self.page.evaluate("""shortcut => {
            const source = clipboardCommands.findLast(c => shortcut
                ? c.type === "clipboard-copy" : c.type === "clipboard-probe" && !c.seqOnly);
            window.replySource = () => clipboardReceive({type:"clipboard-result", id:source.id, seq:11, text:"1"});
            window.targetSnapshot = clipboardCommands.findLast(c => c.type === "clipboard-snapshot").id;
        }""", shortcut)

    def test_text_target_copy_supersedes_pending_source_copy(self):
        self.switch_with_pending_text(shortcut=True)
        self.page.evaluate("""() => {
            clipboardStart("copy");
            otherReceive({type:"clipboard-result", id:clipboardCommands.at(-1).id, seq:21, text:"2"});
            replySource();
        }""")
        self.assertEqual(self.page.evaluate("localText"), "2")
        self.assert_next_paste_is_native()

    def test_text_target_copy_supersedes_late_leave_probe(self):
        self.switch_with_pending_text(shortcut=False)
        self.page.evaluate("clipboardStart('copy'); replySource()")
        self.page.evaluate('otherReceive({type:"clipboard-result", id:clipboardCommands.at(-1).id, seq:21, text:"2"})')
        self.assertEqual(self.page.evaluate("localText"), "2")
        self.assert_next_paste_is_native()

    def test_text_target_cut_supersedes_pending_source_copy(self):
        self.switch_with_pending_text(shortcut=True)
        self.page.evaluate("cutText(); targetText = '2'; replySource(); pasteText()")
        self.assertEqual(self.page.evaluate("pasted"), ["2"])
        self.assertEqual(self.page.evaluate("localText"), "original")

    def assert_target_app_copy_wins(self, *, retry=False):
        # Right-click Copy on B changes its clipboard without notifying the viewer.
        self.page.evaluate("targetText = '2'; targetSeq++")
        if not retry:
            self.page.evaluate("replySource()")
        self.page.evaluate("void pasteText()")
        if retry:
            self.page.evaluate("""() => {
                const probe = clipboardCommands.findLast(c => c.type === "clipboard-probe" && !c.seqOnly);
                clipboardReceive({type:"clipboard-result", id:probe.id, seq:11, text:"1"});
            }""")
        self.assertEqual(self.page.evaluate("pasted"), ["2"])
        # The viewer may decide with a sequence probe instead of a host anchor,
        # but the stale source text must never be written into the target.
        stale = self.page.evaluate("""() => clipboardCommands.filter(c =>
            c.type === "clipboard-paste" && c.text === "1" && c.anchor !== targetSnapshot).length""")
        self.assertEqual(stale, 0)

    def test_text_target_app_copy_wins_over_late_leave_probe(self):
        self.switch_with_pending_text(shortcut=False)
        self.assert_target_app_copy_wins()
        self.page.evaluate("pasteText()")
        self.assertEqual(self.page.evaluate("pasted"), ["2", "2"])

    def test_text_target_app_copy_wins_over_pending_source_copy(self):
        self.switch_with_pending_text(shortcut=True)
        self.assert_target_app_copy_wins()
        self.assert_next_paste_is_native()

    def test_text_target_app_copy_wins_over_retried_probe(self):
        self.page.clock.install()
        self.switch_with_pending_text(shortcut=False)
        self.page.clock.fast_forward(2000)  # The first leave probe times out before Ctrl+V.
        self.assert_target_app_copy_wins(retry=True)

    def test_text_unchanged_target_still_pastes_source(self):
        self.switch_with_pending_text(shortcut=False)
        self.page.evaluate("replySource()")
        self.assertEqual(self.page.evaluate("pasteShortcut()"), "paste")
        self.page.evaluate("pasteText()")
        self.assertEqual(self.page.evaluate("pasted"), ["1"])

    def test_text_newer_controller_copy_still_wins(self):
        self.switch_with_pending_text(shortcut=False)
        self.page.evaluate("replySource()")
        self.page.evaluate("targetText = '2'; targetSeq++; localText = '3'; clipboardSeq++; pasteText()")
        self.assertEqual(self.page.evaluate("pasted"), ["3"])

    def test_priority_uses_stats_deltas_and_keyboard_input_prevents_automatic_paste(self):
        video = dict(type="inbound-rtp", kind="video", id="v", ssrc=9, timestamp=1000,
                     packetsReceived=1000, packetsLost=80, framesDecoded=250, framesDropped=5,
                     freezeCount=8, jitterBufferEmittedCount=100, jitterBufferDelay=12,
                     jitterBufferMinimumDelay=2)

        def sample(**counters):
            video.update(counters)
            self.page.evaluate("sampleClipboardQuality", video)
            return self.page.evaluate("qualityRequests")

        self.start_upload()
        self.assertEqual(sample(), [])
        requests = sample(timestamp=2000, packetsReceived=1220, packetsLost=83, framesDecoded=270,
                          framesDropped=6, jitterBufferEmittedCount=160, jitterBufferDelay=21,
                          jitterBufferMinimumDelay=5)
        self.assertEqual(len(requests), 1)
        self.assertEqual(requests[0]["method"], "POST")
        self.assertEqual(requests[0]["headers"]["X-LanRemote-Desktop"], "test-key")
        self.assertEqual(requests[0]["body"], dict(rttMs=35, bufferMs=100, received=220,
                                                   lost=3, dropped=True, stalled=False))
        requests = sample(timestamp=3000, packetsReceived=1280, packetsLost=82)
        self.assertEqual(requests[1]["body"], dict(rttMs=35, bufferMs=-1, received=60,
                                                   lost=0, dropped=False, stalled=True))
        self.page.keyboard.press("j")
        keys = self.page.evaluate("clipboardCommands.filter(command => command.type === 'key')")
        self.assertEqual([(key["code"], key["down"]) for key in keys], [("KeyJ", True), ("KeyJ", False)])
        self.event(done=True, count=128, batch="uploaded")
        expect(self.stage).to_have_text("正在请求粘贴")
        command = self.page.evaluate("clipboardCommands.at(-1)")
        self.assertEqual(command["type"], "clipboard-paste-files")
        self.assertTrue(command["clipboardOnly"])
        self.page.evaluate("id => clipboardReceive({type:'clipboard-result',id,clipboardOnly:true})", command["id"])
        expect(self.stage).to_have_text("已复制到对方剪贴板")
        self.assertEqual(sample(timestamp=4000, packetsReceived=1400), requests)

    def test_overlapping_leave_probe_preserves_remote_file_selection(self):
        # Simulate blur starting leave probe #1, then tab switch starting leave probe #2
        # before probe #1's reply arrives. Probe #1 must not advance baselineSeq and
        # cause probe #2 to receive unchanged:true.
        self.page.evaluate("""() => {
            window.lanremoteClipboard = async (action) => ({ seq: clipboardSeq, "has-files": "0", read: "" })[action];
            clipboardReceive({ type: "capabilities", clipboard: true, clipboardAnchor: true,
                clipboardFiles: true, clipboardFileBatches: true, clipboardFolders: true, clipboardDirect: true });
            clipboardReceive({ type: "clipboard-result", id: clipboardCommands.at(-1).id, seq: 10, unchanged: true });
            claimFocus();
            loseFocus();
        }""")
        self.page.wait_for_function("clipboardCommands.some(c => c.type === 'clipboard-probe' && !c.seqOnly)")
        self.page.evaluate("""() => {
            const firstProbe = clipboardCommands.findLast(c => c.type === "clipboard-probe" && !c.seqOnly);
            let releaseSecondSeq;
            window.lanremoteClipboard = (action) => {
                if (action === "seq") {
                    return new Promise(resolve => { releaseSecondSeq = () => resolve(clipboardSeq); });
                }
                return Promise.resolve(action === "has-files" ? "0" : "");
            };
            selectDirectTarget({ clipboardAnchor: true, clipboardFiles: true, clipboardFileBatches: true, clipboardFolders: true, clipboardDirect: true });
            clipboardReceive({ type: "clipboard-result", id: firstProbe.id, seq: 11, fileBatch: "stale-batch", fileCount: 1, folders: 0, name: "clip.mp4" });
            releaseSecondSeq();
        }""")
        self.page.wait_for_function("clipboardCommands.filter(c => c.type === 'clipboard-probe' && !c.seqOnly).length === 2")
        second_probe = self.page.evaluate("clipboardCommands.filter(c => c.type === 'clipboard-probe' && !c.seqOnly)[1]")
        self.assertEqual(second_probe["knownSeq"], 10)
        self.page.evaluate("""id => {
            window.lanremoteClipboard = async (action) => ({ seq: clipboardSeq, "has-files": "0", read: "" })[action];
            clipboardReceive({ type: "clipboard-result", id, seq: 11, fileBatch: "fresh-batch", fileCount: 1, folders: 0, name: "clip.mp4" });
        }""", second_probe["id"])
        self.assertEqual(self.page.evaluate("pasteShortcut()"), "paste")


class WindowsClipboardFileProgressTest(ClipboardFileProgressTest):
    """Run every scenario through the Windows native snapshot bridge.

    1.0.77 shipped a Windows-only paste path that this suite never reached on
    Linux CI, and a controller that had not copied since boot failed every paste.
    """

    PLATFORM = "windows"
