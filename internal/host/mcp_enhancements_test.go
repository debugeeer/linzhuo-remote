package host

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestClassifyForegroundAppWithCustomRulesAndUACProtection(t *testing.T) {
	// Custom extra keyword triggers sensitive guard with canonical rule name (never raw title).
	got := ClassifyForegroundAppWithRules("Feishu.exe", "Secret Salary Sheet 2026", "", []string{"feishu", "telegram"}, nil)
	if !got.Sensitive || got.App != "feishu" || got.Category != "custom" {
		t.Fatalf("expected custom feishu match, got %+v", got)
	}
	if strings.Contains(got.App, "Salary") {
		t.Fatalf("leaked raw window title into App: %q", got.App)
	}

	// Allowlist permits a user-exempted messaging app.
	allowed := ClassifyForegroundAppWithRules("WeChat.exe", "Chat", "", nil, []string{"wechat"})
	if allowed.Sensitive {
		t.Fatalf("expected allowlisted wechat to pass, got %+v", allowed)
	}

	// UAC (consent.exe) can NEVER be bypassed by allowKeywords.
	uac := ClassifyForegroundAppWithRules(`C:\Windows\System32\consent.exe`, "User Account Control", "", nil, []string{"uac", "consent"})
	if !uac.Sensitive || uac.App != "UAC" || uac.Category != "uac" {
		t.Fatalf("expected UAC to stay strictly blocked despite allowlist, got %+v", uac)
	}
}

func TestSanitizeMCPWindowsAndFocusMatching(t *testing.T) {
	raw := []rawDesktopWindow{
		{ID: "0x10", ExeName: `C:\Apps\WeChat\WeChat.exe`, Title: "Private Chat With Boss Secret999", Width: 800, Height: 600, Active: false},
		{ID: "0x20", ExeName: `C:\Apps\VSCode\Code.exe`, Title: "main.go - Visual Studio Code", Width: 1280, Height: 720, Active: true},
		{ID: "0x30", ExeName: "chrome.exe", Title: "Token lanremote://1.2.3.4#deadbeef", Width: 1000, Height: 700},
	}
	sanitized := SanitizeMCPWindows(raw, nil, nil)
	if len(sanitized) != 3 {
		t.Fatalf("got %d windows, want 3", len(sanitized))
	}
	if !sanitized[0].Sensitive || sanitized[0].Title != "[protected]" || sanitized[0].App != "WeChat" {
		t.Fatalf("sensitive window not masked properly: %+v", sanitized[0])
	}
	if strings.Contains(sanitized[0].Title, "Secret999") {
		t.Fatalf("raw title leaked on sensitive window")
	}
	if sanitized[2].Title != "[redacted]" {
		t.Fatalf("expected secret URI title redacted, got %q", sanitized[2].Title)
	}

	// Matching by app finds Code.exe.
	target, err := matchTargetWindow(sanitized, "", "code", "")
	if err != nil || target.ID != "0x20" {
		t.Fatalf("matchTargetWindow(code) = %+v, err=%v", target, err)
	}
	// Matching sensitive window by title fails because title is masked.
	if _, err := matchTargetWindow(sanitized, "", "", "Boss"); err == nil {
		t.Fatalf("expected sensitive title substring match to fail")
	}
}

func TestListMCPFilesSecurityAndSorting(t *testing.T) {
	dir := t.TempDir()
	older := filepath.Join(dir, "a-old.txt")
	newer := filepath.Join(dir, "b-new.png")
	secret := filepath.Join(dir, "id_rsa")
	ignored := filepath.Join(dir, "pending.crdownload")
	if err := os.WriteFile(older, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newer, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secret, []byte("private"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ignored, []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-2 * time.Hour)
	newTime := time.Now().Add(-1 * time.Minute)
	_ = os.Chtimes(older, oldTime, oldTime)
	_ = os.Chtimes(newer, newTime, newTime)

	resolvedDir, entries, truncated, err := ListMCPFiles("downloads", dir, false, 10)
	if err != nil {
		t.Fatalf("ListMCPFiles: %v", err)
	}
	if resolvedDir == "" || truncated {
		t.Fatalf("unexpected resolvedDir=%q truncated=%v", resolvedDir, truncated)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 safe entries (filtering id_rsa and .crdownload), got %+v", entries)
	}
	if entries[0].Name != "b-new.png" || entries[1].Name != "a-old.txt" {
		t.Fatalf("expected newest-first order, got %+v", entries)
	}

	// Blocked directory must be rejected.
	if _, _, _, err := ListMCPFiles(filepath.Join(dir, ".ssh"), dir, false, 10); err == nil {
		t.Fatalf("expected .ssh directory listing to be blocked")
	}
}

type fakeWriteOnlyClipboard struct {
	pasted  []string
	written []string
}

func (f *fakeWriteOnlyClipboard) ClipboardAvailable() bool { return true }
func (f *fakeWriteOnlyClipboard) ClipboardPaste(_ context.Context, text string) error {
	f.pasted = append(f.pasted, text)
	return nil
}
func (f *fakeWriteOnlyClipboard) ClipboardWrite(_ context.Context, text string) error {
	f.written = append(f.written, text)
	return nil
}
func (f *fakeWriteOnlyClipboard) ClipboardCopy(context.Context) (string, error) { return "", nil }
func (f *fakeWriteOnlyClipboard) ClipboardRead(context.Context) (string, error) { return "", nil }

func TestRunClipboardWriteOnlyDoesNotPaste(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sess := &session{ctx: ctx, cancel: cancel}
	dev := &fakeWriteOnlyClipboard{}

	raw, _ := json.Marshal(map[string]any{"text": "no-auto-paste", "writeOnly": true})
	var res clipboardResult
	sess.runClipboard(dev, "clipboard-paste", raw, &res)
	if res.Error != "" {
		t.Fatalf("unexpected clipboard error: %s", res.Error)
	}
	if len(dev.written) != 1 || dev.written[0] != "no-auto-paste" || len(dev.pasted) != 0 {
		t.Fatalf("expected ClipboardWrite only, got written=%v pasted=%v", dev.written, dev.pasted)
	}
}
