package viewer

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"lanremote/internal/diag"
	"lanremote/internal/host"
)

// The local API persists host preferences, even when exercising Linux routes
// on another OS. Keep all Desktop instances out of the developer's profile.
func isolateDesktopProfile(t *testing.T) {
	t.Helper()
	root := t.TempDir()
	for _, name := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "APPDATA", "LOCALAPPDATA", "ProgramData"} {
		t.Setenv(name, filepath.Join(root, name))
	}
}

func TestDesktopHostAPI(t *testing.T) {
	isolateDesktopProfile(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	launch, _, stop, err := StartDesktop(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	address, err := url.Parse(launch)
	if err != nil {
		t.Fatal(err)
	}
	prefix := "desktop="
	if runtime.GOOS == "linux" {
		prefix = "share="
	}
	key, ok := strings.CutPrefix(address.Fragment, prefix)
	if !ok || len(key) < 20 || address.RawQuery != "" {
		t.Fatal("desktop key is missing or exposed in the request URL")
	}
	origin := "http://" + address.Host
	tests := []struct {
		name, method, path, capability, requestOrigin, fetchSite, body string
		want                                                           int
	}{
		{name: "anonymous status", method: http.MethodGet, path: "status", want: http.StatusForbidden},
		{name: "unauthorized start", method: http.MethodPost, path: "start", capability: "wrong", requestOrigin: origin, body: "{}", want: http.StatusForbidden},
		{name: "cross origin status", method: http.MethodGet, path: "status", capability: key, requestOrigin: "https://example.test", want: http.StatusForbidden},
		{name: "cross site status", method: http.MethodGet, path: "status", capability: key, fetchSite: "cross-site", want: http.StatusForbidden},
		{name: "desktop status", method: http.MethodGet, path: "status", capability: key, fetchSite: "same-origin", want: http.StatusOK},
		{name: "no post origin", method: http.MethodPost, path: "stop", capability: key, body: "{}", want: http.StatusForbidden},
		{name: "desktop stop", method: http.MethodPost, path: "stop", capability: key, requestOrigin: origin, body: "{}", want: http.StatusOK},
		{name: "invalid start body", method: http.MethodPost, path: "start", capability: key, requestOrigin: origin, body: "null", want: http.StatusBadRequest},
		{name: "invalid request body", method: http.MethodPost, path: "request", capability: key, requestOrigin: origin, body: "{}", want: http.StatusBadRequest},
		{name: "unauthorized owner link", method: http.MethodPost, path: "owner-link", requestOrigin: origin, body: "{}", want: http.StatusForbidden},
		{name: "malformed owner link", method: http.MethodPost, path: "owner-link", capability: key, requestOrigin: origin, body: `{"invite":"invalid"}`, want: http.StatusBadRequest},
		{name: "unauthorized approve", method: http.MethodPost, path: "approve", requestOrigin: origin, body: `{"id":"some-id","allow":true}`, want: http.StatusForbidden},
		{name: "anonymous startup setting", method: http.MethodPost, path: "share-on-launch", requestOrigin: origin, body: `{"enabled":true}`, want: http.StatusForbidden},
		{name: "missing startup setting", method: http.MethodPost, path: "share-on-launch", capability: key, requestOrigin: origin, body: "{}", want: http.StatusBadRequest},
		{name: "enable on next launch", method: http.MethodPost, path: "share-on-launch", capability: key, requestOrigin: origin, body: `{"enabled":true}`, want: http.StatusOK},
		{name: "disable on next launch", method: http.MethodPost, path: "share-on-launch", capability: key, requestOrigin: origin, body: `{"enabled":false}`, want: http.StatusOK},
		{name: "anonymous forget", method: http.MethodPost, path: "forget-controllers", requestOrigin: origin, body: "{}", want: http.StatusForbidden},
		{name: "cross-origin forget", method: http.MethodPost, path: "forget-controllers", capability: key, requestOrigin: "https://example.test", body: "{}", want: http.StatusForbidden},
		{name: "local forget", method: http.MethodPost, path: "forget-controllers", capability: key, requestOrigin: origin, body: "{}", want: http.StatusOK},
		{name: "detached approve", method: http.MethodPost, path: "approve", capability: key, requestOrigin: origin, body: `{"id":"some-id","allow":false}`, want: http.StatusConflict},
	}
	for _, tc := range tests {
		if tc.path == "share-on-launch" && runtime.GOOS != "linux" && runtime.GOOS != "windows" {
			continue
		}
		if tc.path == "forget-controllers" && runtime.GOOS != "linux" {
			continue
		}
		t.Run(tc.name, func(t *testing.T) {
			request, err := http.NewRequestWithContext(ctx, tc.method, origin+"/api/host/"+tc.path, strings.NewReader(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			request.Header.Set("X-LanRemote-Desktop", tc.capability)
			request.Header.Set("Origin", tc.requestOrigin)
			request.Header.Set("Sec-Fetch-Site", tc.fetchSite)
			request.Header.Set("Content-Type", "application/json")
			response, err := http.DefaultClient.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			wantStatus := tc.want
			if runtime.GOOS == "linux" && tc.path == "owner-link" {
				wantStatus = http.StatusNotFound
			}
			if response.StatusCode != wantStatus {
				t.Fatalf("status = %s, want %d", response.Status, wantStatus)
			}
			if response.StatusCode == http.StatusOK {
				var status host.DesktopStatus
				if err := json.NewDecoder(response.Body).Decode(&status); err != nil {
					t.Fatal(err)
				}
				if !status.Available || status.Name == "" || status.Devices == nil || status.Request != nil {
					t.Fatalf("unexpected desktop status: %+v", status)
				}
				if tc.path == "status" && (status.State != "idle" || status.Invite != "") {
					t.Fatal("desktop host must stay idle until the local user starts sharing")
				}
				if tc.path == "stop" && (status.Invite != "" || status.State != "idle" && status.State != "stopping") {
					t.Fatalf("desktop stop did not revoke the visible invite: %+v", status)
				}
				if tc.path == "share-on-launch" && (status.State != "idle" || status.ShareOnLaunch != (tc.body == `{"enabled":true}`)) {
					t.Fatal("changing the next launch preference affected current sharing or returned an incorrect value")
				}
			}
		})
	}
}

func TestCLIHostAPIUnavailable(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	server, listener, origin, err := localServer(0, nil)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- serveLocal(ctx, server, listener) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+"/api/host/start", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("CLI host API returned %s", response.Status)
	}
}

func TestLinuxDesktopControls(t *testing.T) {
	isolateDesktopProfile(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d := &desktopEndpoints{key: "local-test-key", host: host.NewDesktop(ctx), linuxDesktop: true}
	defer d.host.Close()
	server, listener, origin, err := localServer(0, d)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	for _, body := range []string{`{"port":0}`, `{"port":-1}`, `{"port":65536}`, `{"port":1.5}`, `{"port":"48731"}`} {
		req := httptest.NewRequest(http.MethodPost, origin+"/api/host/start", strings.NewReader(body))
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-LanRemote-Desktop", d.key)
		response := httptest.NewRecorder()
		server.Handler.ServeHTTP(response, req)
		if response.Code != http.StatusBadRequest || d.host.Status().State != "idle" {
			t.Fatalf("invalid port %s: status=%d, host=%s", body, response.Code, d.host.Status().State)
		}
	}
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{"GET", "status", http.StatusOK}, {"POST", "stop", http.StatusOK},
		{"POST", "request", http.StatusBadRequest}, {"POST", "approve", http.StatusBadRequest},
		{"POST", "sync-update", http.StatusNotFound}, {"POST", "owner-link", http.StatusNotFound},
		{"POST", "files/share", http.StatusNotFound}, {"POST", "headless/setup", http.StatusNotFound},
	} {
		req := httptest.NewRequest(tc.method, origin+"/api/host/"+tc.path, strings.NewReader("{}"))
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-LanRemote-Desktop", d.key)
		response := httptest.NewRecorder()
		server.Handler.ServeHTTP(response, req)
		if response.Code != tc.want {
			t.Errorf("%s %s = %d, want %d", tc.method, tc.path, response.Code, tc.want)
		}
	}
}

func TestLinuxDesktopLogs(t *testing.T) {
	isolateDesktopProfile(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d := &desktopEndpoints{key: "local-test-key", host: host.NewDesktop(ctx), linuxDesktop: true}
	defer d.host.Close()
	server, listener, origin, err := localServer(0, d)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	path := filepath.Join(t.TempDir(), "linzhuo.log")
	if err := os.WriteFile(path, []byte("Linux cold-start failure lanremote://test-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	previous := diag.LogFile()
	diag.SetLogFile(path)
	t.Cleanup(func() { diag.SetLogFile(previous) })

	logURL := origin + "/api/host/logs?target=another-device&mode=raw"
	for _, tc := range []struct {
		key, requestOrigin string
		want               int
	}{{"", origin, http.StatusForbidden}, {d.key, "https://example.test", http.StatusForbidden}, {d.key, origin, http.StatusOK}} {
		request := httptest.NewRequest(http.MethodGet, logURL, nil)
		request.Header.Set("X-LanRemote-Desktop", tc.key)
		request.Header.Set("Origin", tc.requestOrigin)
		response := httptest.NewRecorder()
		server.Handler.ServeHTTP(response, request)
		if response.Code != tc.want {
			t.Fatalf("log request status = %d, want %d", response.Code, tc.want)
		}
		if tc.want != http.StatusOK {
			continue
		}
		var result struct {
			Reports   []diag.NodeReport
			Formatted string
		}
		if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
			t.Fatal(err)
		}
		if len(result.Reports) != 1 || !result.Reports[0].Local || result.Reports[0].Mode != "raw" {
			t.Fatalf("expected the raw local report, got %+v", result.Reports)
		}
		wantLine := "Linux cold-start failure lanremote://[REDACTED]"
		if len(result.Reports[0].Lines) != 1 || result.Reports[0].Lines[0] != wantLine ||
			!strings.Contains(result.Formatted, wantLine) || strings.Contains(result.Formatted, "test-secret") {
			t.Fatalf("expected sanitized preview and report, got %+v", result)
		}
	}
}

// Guard against Safari 15 / macOS 12 Monterey WebKit regressions:
// AbortSignal.timeout (Safari 16+), Object.hasOwn and crypto.randomUUID (Safari 15.4+)
// must go through compat.js so macOS 12 WKWebView never throws during startup/polling.
func TestWebAssetsAvoidSafari15MissingAPIs(t *testing.T) {
	entries, err := fs.ReadDir(assets, "web")
	if err != nil {
		t.Fatal(err)
	}
	forbidden := []string{"AbortSignal.timeout(", "Object.hasOwn(", "crypto.randomUUID("}
	foundCompat := false
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".js") {
			continue
		}
		if name == "compat.js" {
			foundCompat = true
			continue
		}
		raw, err := fs.ReadFile(assets, "web/"+name)
		if err != nil {
			t.Fatal(err)
		}
		src := string(raw)
		for _, tok := range forbidden {
			if strings.Contains(src, tok) {
				t.Errorf("web/%s uses %s directly (breaks macOS 12 Safari 15 WKWebView); use compat.js helper instead", name, tok)
			}
		}
	}
	if !foundCompat {
		t.Fatal("web/compat.js missing from embedded viewer assets")
	}
}

// Guard against macOS WKWebView / Safari 15 visual regressions in styles.css:
// undefined CSS custom properties, unprefixed backdrop-filter / user-select,
// and missing -webkit-appearance reset on native form controls.
func TestWebStylesMacOSWebKitParity(t *testing.T) {
	raw, err := fs.ReadFile(assets, "web/styles.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(raw)

	defRe := regexp.MustCompile(`(--[a-zA-Z0-9_-]+)\s*:`)
	useRe := regexp.MustCompile(`var\(\s*(--[a-zA-Z0-9_-]+)`)
	defined := make(map[string]bool)
	for _, m := range defRe.FindAllStringSubmatch(css, -1) {
		defined[m[1]] = true
	}
	for _, m := range useRe.FindAllStringSubmatch(css, -1) {
		if !defined[m[1]] {
			t.Errorf("styles.css references undefined CSS variable %s", m[1])
		}
	}

	if !strings.Contains(css, "-webkit-appearance: none") {
		t.Error("styles.css must reset -webkit-appearance: none for macOS WebKit form controls")
	}

	// Every rule block containing unprefixed backdrop-filter or user-select must include the -webkit- prefix.
	blocks := strings.Split(css, "}")
	for _, block := range blocks {
		body := block
		if idx := strings.LastIndex(block, "{"); idx >= 0 {
			body = block[idx+1:]
		}
		hasUnprefixedBackdrop := regexp.MustCompile(`(^|[;\s])backdrop-filter\s*:`).MatchString(body)
		if hasUnprefixedBackdrop && !strings.Contains(body, "-webkit-backdrop-filter:") {
			t.Errorf("styles.css block uses backdrop-filter without -webkit-backdrop-filter: %q", strings.TrimSpace(block))
		}
		hasUnprefixedSelect := regexp.MustCompile(`(^|[;\s])user-select\s*:`).MatchString(body)
		if hasUnprefixedSelect && !strings.Contains(body, "-webkit-user-select:") {
			t.Errorf("styles.css block uses user-select without -webkit-user-select: %q", strings.TrimSpace(block))
		}
	}
}

// Guard against ReferenceError and cross-OS keymap regressions in clipboard.js + keymap.js.
func TestWebClipboardShortcutAllPairs(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed; skipping JS clipboard shortcut runtime check")
	}
	// Ubuntu packages also ship Node versions that require an explicit ESM marker.
	moduleDir := t.TempDir()
	if err := os.CopyFS(moduleDir, assets); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(moduleDir, "package.json"), []byte(`{"type":"module"}`), 0600); err != nil {
		t.Fatal(err)
	}
	// Stub browser globals before dynamically importing clipboard.js + keymap.js.
	script := `
const store = new Map();
globalThis.localStorage = {
  getItem: (k) => (store.has(k) ? store.get(k) : null),
  setItem: (k, v) => store.set(k, String(v)),
};
const navStub = { platform: "Win32", clipboard: { writeText: async () => {}, readText: async () => "" } };
Object.defineProperty(globalThis, "navigator", { value: navStub, configurable: true, writable: true });
const fakeEl = () => ({
  textContent: "",
  value: "",
  dataset: {},
  hidden: true,
  disabled: false,
  checked: false,
  classList: { add: () => {}, remove: () => {}, toggle: () => {}, contains: () => false },
  addEventListener: () => {},
  removeEventListener: () => {},
  setAttribute: () => {},
  removeAttribute: () => {},
  querySelector: () => fakeEl(),
  querySelectorAll: () => [],
  replaceChildren: () => {},
  focus: () => {},
  blur: () => {},
  click: () => {},
});
globalThis.document = {
  documentElement: fakeEl(),
  body: fakeEl(),
  querySelector: () => fakeEl(),
  querySelectorAll: () => [],
  addEventListener: () => {},
  createElement: () => fakeEl(),
};
globalThis.window = {
  __linzhuoPlatform: "windows",
  location: { origin: "http://127.0.0.1", hash: "", pathname: "/", search: "" },
  addEventListener: () => {},
  removeEventListener: () => {},
  matchMedia: () => ({ matches: false, addEventListener: () => {} }),
  lanremoteClipboard: null,
};
globalThis.location = globalThis.window.location;
globalThis.history = { replaceState: () => {} };
const {
  viewerPlatform, metaKeyLabel, clipboardModifier, isMacPCPair,
  loadCrossOSKeymap, mapCrossOSKeyCode, saveCrossOSKeymap, shouldSwapAltTab,
} = await import("./keymap.js");
const { DEFAULT_SWITCH_SHORTCUTS, matchesShortcut, formatShortcut } = await import("./shortcuts.js");
const {
  attachClipboard, readyClipboard, clipboardMessage, clipboardShortcut, noteRemoteClipboardWrite,
} = await import("./clipboard.js");

function assertEq(label, got, want) {
  if (got !== want) {
    console.error("FAIL", label, "got=" + JSON.stringify(got), "want=" + JSON.stringify(want));
    process.exit(1);
  }
}

assertEq("unset keymap", loadCrossOSKeymap(), "physical");
store.set("linzhuo.crossOSKeymap.v1", "habit");
assertEq("existing habit preference", loadCrossOSKeymap(), "habit");
store.set("linzhuo.crossOSKeymap.v1", "invalid");
assertEq("invalid keymap", loadCrossOSKeymap(), "physical");

// The Ubuntu launcher opens a browser without a native bridge.
navigator.platform = "Linux x86_64";
assertEq("native platform takes precedence", viewerPlatform(), "windows");
delete window.__linzhuoPlatform;
for (const [platform, want] of [["MacIntel", "darwin"], ["Win32", "windows"], ["GNU/LINUX aarch64", "linux"]]) {
  navigator.platform = platform;
  assertEq(platform, viewerPlatform(), want);
}
navigator.platform = "Win32";
navigator.userAgentData = { platform: "Linux" };
assertEq("browser platform hint", viewerPlatform(), "linux");
delete navigator.userAgentData;
navigator.platform = "";
navigator.userAgent = "Mozilla/5.0 (X11; Ubuntu; Linux x86_64)";
assertEq("browser UA fallback", viewerPlatform(), "linux");
delete navigator.userAgent;

function checkPair(local, host, mode) {
  const name = local + "->" + host + " " + mode;
  const macPC = (host === "darwin") !== (local === "darwin");
  const swap = mode === "habit" && macPC;
  saveCrossOSKeymap(mode);
  assertEq(name + " cross-platform mapping", isMacPCPair(local, host), macPC);
  assertEq(name + " Alt+Tab", shouldSwapAltTab(local, host), swap && host === "darwin");
  for (const side of ["Left", "Right"]) {
    for (const modifier of ["Control", "Alt", "Meta", "Shift"]) {
      const target = swap ? ({Control:"Meta", Meta:"Control"}[modifier] || modifier) : modifier;
      assertEq(name + " " + modifier + side, mapCrossOSKeyCode(modifier + side, local, host), target + side);
    }
  }
  const ch = { readyState: "open", send: () => {} };
  attachClipboard(ch, { name });
  readyClipboard(ch, true);
  const cap = { type: "capabilities", hostOS: host };
  if (host !== "linux") cap.clipboard = true;
  clipboardMessage(ch, cap, JSON.stringify(cap));

  const meta = (host === "darwin") !== swap;
  const copy = { code: "KeyC", ctrlKey: !meta, metaKey: meta };
  const paste = { ...copy, code: "KeyV" };
  if (local === "linux" && host === "darwin") {
    const hudKey = clipboardModifier(local, host, mode) === "metaKey" ? metaKeyLabel(local) : "Ctrl";
    assertEq(name + " clipboard hint", hudKey, mode === "physical" ? "Super" : "Ctrl");
  }
  assertEq(name + " copy", clipboardShortcut(copy), cap.clipboard ? "copy" : "");
  assertEq(name + " other modifier", clipboardShortcut({ code: "KeyC", ctrlKey: meta, metaKey: !meta }), "");
  assertEq(name + " both modifiers", clipboardShortcut({ code: "KeyC", ctrlKey: true, metaKey: true }), "");
  assertEq(name + " paste", clipboardShortcut(paste), cap.clipboard ? "paste" : "");
  if (host === "linux") {
    for (const code of ["KeyC", "KeyV"]) {
      assertEq(name + " terminal " + code, clipboardShortcut({ code, ctrlKey: true, shiftKey: true }), "");
      assertEq(name + " terminal key", mapCrossOSKeyCode(code, local, host), code);
    }
  }
  noteRemoteClipboardWrite();
  assertEq(name + " post-copy paste", clipboardShortcut(paste), cap.clipboard && swap ? "paste-remote" : "");
}
const platforms = { linux: "Linux x86_64", windows: "Win32", darwin: "MacIntel" };
for (const [local, platform] of Object.entries(platforms)) {
  navigator.platform = platform;
  for (const host of Object.keys(platforms)) {
    for (const mode of ["physical", "habit"]) checkPair(viewerPlatform(), host, mode);
  }
}
navigator.platform = platforms.linux;
assertEq("Ubuntu local switch", matchesShortcut({ code:"ArrowRight", ctrlKey:true, altKey:true }, DEFAULT_SWITCH_SHORTCUTS.next), true);
assertEq("Ubuntu shortcut label", formatShortcut({ code:"KeyK", meta:true }), "Super+K");
console.log("ALL_CLIPBOARD_CASES_PASSED");
`
	cmd := exec.Command(nodeBin, "--input-type=module", "-e", script)
	cmd.Dir = filepath.Join(moduleDir, "web")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("clipboard.js shortcut check failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "ALL_CLIPBOARD_CASES_PASSED") {
		t.Fatalf("unexpected node test output: %s", string(out))
	}
}

func TestDesktopHostAudioMuteAPI(t *testing.T) {
	isolateDesktopProfile(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d := &desktopEndpoints{key: "audio-mute-test-key", host: host.NewDesktop(ctx)}
	defer d.host.Close()
	server, listener, origin, err := localServer(0, d)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	doReq := func(method, key, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, origin+"/api/host/audio-mute", strings.NewReader(body))
		req.Host = listener.Addr().String()
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/json")
		if key != "" {
			req.Header.Set("X-LanRemote-Desktop", key)
		}
		w := httptest.NewRecorder()
		server.Handler.ServeHTTP(w, req)
		return w
	}

	if w := doReq(http.MethodGet, "", ""); w.Code != http.StatusForbidden {
		t.Fatalf("unauthenticated GET /api/host/audio-mute = %d, want 403", w.Code)
	}

	w := doReq(http.MethodGet, d.key, "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/host/audio-mute = %d, want 200", w.Code)
	}
	var status host.AudioMuteStatus
	if err := json.NewDecoder(w.Body).Decode(&status); err != nil {
		t.Fatal(err)
	}
	if !status.MuteLocalSpeaker {
		t.Fatalf("default GET /api/host/audio-mute = %+v, want MuteLocalSpeaker=true", status)
	}

	if w := doReq(http.MethodPost, d.key, `{}`); w.Code != http.StatusBadRequest {
		t.Fatalf("POST missing muteLocalSpeaker = %d, want 400", w.Code)
	}

	w = doReq(http.MethodPost, d.key, `{"muteLocalSpeaker":false}`)
	if w.Code != http.StatusOK {
		t.Fatalf("POST muteLocalSpeaker=false = %d, want 200", w.Code)
	}
	status = host.AudioMuteStatus{}
	if err := json.NewDecoder(w.Body).Decode(&status); err != nil || status.MuteLocalSpeaker {
		t.Fatalf("POST muteLocalSpeaker=false body = %+v (err=%v), want false", status, err)
	}

	w = doReq(http.MethodGet, d.key, "")
	status = host.AudioMuteStatus{}
	if err := json.NewDecoder(w.Body).Decode(&status); err != nil || status.MuteLocalSpeaker {
		t.Fatalf("subsequent GET = %+v (err=%v), want persisted false", status, err)
	}
}
