package host

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
)

func TestClassifyForegroundApp(t *testing.T) {
	cases := []struct {
		name          string
		exe           string
		title         string
		bundle        string
		wantSensitive bool
		wantApp       string
		wantCategory  string
	}{
		{
			name:          "WeChat Windows exe with private chat title",
			exe:           `C:\Program Files (x86)\Tencent\WeChat\WeChat.exe`,
			title:         "Private Chat with Alice - Secret Deal 9999",
			wantSensitive: true,
			wantApp:       "WeChat",
			wantCategory:  "messaging",
		},
		{
			name:          "Weixin Windows exe",
			exe:           "Weixin.exe",
			title:         "微信",
			wantSensitive: true,
			wantApp:       "WeChat",
			wantCategory:  "messaging",
		},
		{
			name:          "WeChat macOS bundle",
			exe:           "WeChat",
			title:         "Secret DM",
			bundle:        "com.tencent.xinWeChat",
			wantSensitive: true,
			wantApp:       "WeChat",
			wantCategory:  "messaging",
		},
		{
			name:          "QQ Windows exe",
			exe:           `D:\Apps\QQ\QQ.exe`,
			title:         "QQ Private Group",
			wantSensitive: true,
			wantApp:       "QQ",
			wantCategory:  "messaging",
		},
		{
			name:          "QQ macOS bundle",
			exe:           "QQ",
			bundle:        "com.tencent.qq",
			wantSensitive: true,
			wantApp:       "QQ",
			wantCategory:  "messaging",
		},
		{
			name:          "1Password Windows",
			exe:           `C:\Users\me\AppData\Local\1Password\app\8\1Password.exe`,
			title:         "1Password — Vault SecretEntry",
			wantSensitive: true,
			wantApp:       "1Password",
			wantCategory:  "password_manager",
		},
		{
			name:          "Bitwarden",
			exe:           "Bitwarden.exe",
			title:         "Bitwarden Vault",
			wantSensitive: true,
			wantApp:       "Bitwarden",
			wantCategory:  "password_manager",
		},
		{
			name:          "KeePassXC",
			exe:           "KeePassXC.exe",
			title:         "passwords.kdbx - KeePassXC",
			wantSensitive: true,
			wantApp:       "KeePass",
			wantCategory:  "password_manager",
		},
		{
			name:          "Enpass",
			exe:           "Enpass.exe",
			wantSensitive: true,
			wantApp:       "Enpass",
			wantCategory:  "password_manager",
		},
		{
			name:          "Windows UAC consent.exe",
			exe:           `C:\Windows\System32\consent.exe`,
			title:         "User Account Control",
			wantSensitive: true,
			wantApp:       "UAC",
			wantCategory:  "uac",
		},
		{
			name:          "Windows Security SecHealthUI",
			exe:           "SecHealthUI.exe",
			title:         "Windows Security",
			wantSensitive: true,
			wantApp:       "Windows Security",
			wantCategory:  "security",
		},
		{
			name:          "360 Security",
			exe:           "360tray.exe",
			wantSensitive: true,
			wantApp:       "360 Security",
			wantCategory:  "security",
		},
		{
			name:          "Huorong Security",
			exe:           "HRTray.exe",
			wantSensitive: true,
			wantApp:       "Huorong Security",
			wantCategory:  "security",
		},
		{
			name:          "Alipay browser tab",
			exe:           "chrome.exe",
			title:         "支付宝 - 网上支付 安全快速！订单号 887766",
			wantSensitive: true,
			wantApp:       "Alipay",
			wantCategory:  "banking",
		},
		{
			name:          "Banking keyword in browser title",
			exe:           "msedge.exe",
			title:         "中国工商银行个人网银登录 - ICBC",
			wantSensitive: true,
			wantApp:       "Banking",
			wantCategory:  "banking",
		},
		{
			name:          "Payment password dialog keyword",
			exe:           "chrome.exe",
			title:         "请输入支付密码 - 账户 1234",
			wantSensitive: true,
			wantApp:       "Banking",
			wantCategory:  "banking",
		},
		{
			name:          "Normal Chrome tab",
			exe:           `C:\Program Files\Google\Chrome\Application\chrome.exe`,
			title:         "GitHub - golang/go - Google Chrome",
			wantSensitive: false,
		},
		{
			name:          "Normal VS Code with ccbuild/boca substrings does not false-positive",
			exe:           "Code.exe",
			title:         "ccbuild_boca_config.go - local-remote - Visual Studio Code",
			wantSensitive: false,
		},
		{
			name:          "Normal Notepad",
			exe:           "notepad.exe",
			title:         "notes.txt - Notepad",
			wantSensitive: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifyForegroundApp(tc.exe, tc.title, tc.bundle)
			if got.Sensitive != tc.wantSensitive {
				t.Fatalf("Sensitive = %v, want %v (got %+v)", got.Sensitive, tc.wantSensitive, got)
			}
			if got.App != tc.wantApp {
				t.Errorf("App = %q, want %q", got.App, tc.wantApp)
			}
			if got.Category != tc.wantCategory {
				t.Errorf("Category = %q, want %q", got.Category, tc.wantCategory)
			}
			// Raw user window titles and private identifiers must NEVER appear in the output.
			rawJSON, _ := json.Marshal(got)
			for _, secret := range []string{"Alice", "Secret Deal", "9999", "SecretEntry", "passwords.kdbx", "887766", "1234", "Secret DM"} {
				if strings.Contains(string(rawJSON), secret) {
					t.Errorf("ClassifyForegroundApp leaked raw title content %q in %s", secret, rawJSON)
				}
			}
		})
	}
}

func TestSessionHandleForegroundCheckControlChannel(t *testing.T) {
	prevDetect := detectForegroundAppFunc
	t.Cleanup(func() { detectForegroundAppFunc = prevDetect })
	detectForegroundAppFunc = func() ForegroundGuardResult {
		return ClassifyForegroundApp("WeChat.exe", "Private Chat With Boss SecretToken123", "")
	}

	viewerPC, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer viewerPC.Close()
	hostPC, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer hostPC.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sess := &session{
		host:   &host{options: Options{approvals: true}},
		ctx:    ctx,
		cancel: cancel,
	}

	results := make(chan foregroundCheckResponse, 4)
	hostReady := make(chan struct{})
	hostPC.OnDataChannel(func(dc *webrtc.DataChannel) {
		dc.OnOpen(func() {
			sess.controlDC.Store(dc)
			close(hostReady)
		})
		dc.OnMessage(func(msg webrtc.DataChannelMessage) {
			var header controlMessage
			if json.Unmarshal(msg.Data, &header) == nil {
				sess.handleForegroundCheck(dc, header.Type, msg.Data)
			}
		})
	})

	ordered := true
	controlDC, err := viewerPC.CreateDataChannel("control", &webrtc.DataChannelInit{Ordered: &ordered})
	if err != nil {
		t.Fatal(err)
	}
	dcOpen := make(chan struct{})
	controlDC.OnOpen(func() { close(dcOpen) })
	controlDC.OnMessage(func(msg webrtc.DataChannelMessage) {
		var res foregroundCheckResponse
		if json.Unmarshal(msg.Data, &res) == nil && res.Type == "foreground-check-result" {
			results <- res
		}
	})

	offer, err := viewerPC.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gatherViewer := webrtc.GatheringCompletePromise(viewerPC)
	if err := viewerPC.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	<-gatherViewer
	if err := hostPC.SetRemoteDescription(*viewerPC.LocalDescription()); err != nil {
		t.Fatal(err)
	}
	answer, err := hostPC.CreateAnswer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gatherHost := webrtc.GatheringCompletePromise(hostPC)
	if err := hostPC.SetLocalDescription(answer); err != nil {
		t.Fatal(err)
	}
	<-gatherHost
	if err := viewerPC.SetRemoteDescription(*hostPC.LocalDescription()); err != nil {
		t.Fatal(err)
	}

	select {
	case <-dcOpen:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for viewer control channel open")
	}
	select {
	case <-hostReady:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for host control channel open")
	}

	// 1. Standard host replies with sanitized WeChat classification and ZERO raw title leak.
	if err := controlDC.SendText(`{"type":"foreground-check","id":"fg-1"}`); err != nil {
		t.Fatal(err)
	}
	select {
	case res := <-results:
		if res.ID != "fg-1" || !res.Sensitive || res.App != "WeChat" || res.Category != "messaging" {
			t.Fatalf("unexpected foreground-check-result: %+v", res)
		}
		raw, _ := json.Marshal(res)
		if strings.Contains(string(raw), "Boss") || strings.Contains(string(raw), "SecretToken123") {
			t.Fatalf("raw title leaked into DataChannel reply: %s", raw)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for foreground-check-result")
	}

	// 2. Restricted host does not probe or disclose foreground state.
	sess.host.options.restrictedHost = true
	if err := controlDC.SendText(`{"type":"foreground-check","id":"fg-2"}`); err != nil {
		t.Fatal(err)
	}
	select {
	case res := <-results:
		if res.ID != "fg-2" || res.Sensitive || res.App != "" {
			t.Fatalf("expected neutral reply for restrictedHost, got %+v", res)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for restrictedHost foreground-check-result")
	}
}
