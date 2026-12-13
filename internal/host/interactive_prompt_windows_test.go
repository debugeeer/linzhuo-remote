//go:build windows

package host

import (
	"context"
	"errors"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestInteractivePromptConsent(t *testing.T) {
	request := ApprovalRequest{Name: "书房电脑", Address: "192.168.1.8"}
	failure := errors.New("WTS unavailable")
	for _, test := range []struct {
		name     string
		response uint32
		callErr  error
		cancel   bool
		want     error
	}{
		{"yes", 6, nil, false, nil},
		{"no", 7, nil, false, errInteractiveDenied},
		{"ok", 1, nil, false, errInteractiveDenied},
		{"dismiss", 2, nil, false, errInteractiveDenied},
		{"async", 32001, nil, false, errInteractiveDenied},
		{"timeout", 32000, nil, false, context.DeadlineExceeded},
		{"error", 6, failure, false, failure},
		{"canceled", 6, nil, true, context.Canceled},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			called := false
			err := confirmInteractiveRequest(ctx, request, 3, 3,
				func(session uint32, title, body string, style, timeout uint32) (uint32, error) {
					called = true
					if session != 3 || timeout != 18 || style != windows.MB_YESNO|windows.MB_DEFBUTTON2|windows.MB_ICONWARNING {
						t.Fatalf("unexpected prompt options: %d %d %#x", session, timeout, style)
					}
					if !strings.Contains(title, "邻桌") {
						t.Fatal(title)
					}
					for _, item := range []string{request.Name, request.Address, "仅允许本次", "锁屏", "键鼠", "屏幕", "音频", "文件", "剪贴板"} {
						if !strings.Contains(body, item) {
							t.Fatalf("missing %q in %q", item, body)
						}
					}
					if test.cancel {
						cancel()
					}
					return test.response, test.callErr
				})
			if !called || !errors.Is(err, test.want) {
				t.Fatalf("called=%v err=%v want=%v", called, err, test.want)
			}
		})
	}
}

func TestInteractivePromptRejectsInvalidInputBeforeDisplay(t *testing.T) {
	never := func(uint32, string, string, uint32, uint32) (uint32, error) {
		t.Fatal("invalid request reached prompt")
		return 6, nil
	}
	ctx := context.Background()
	req := ApprovalRequest{Name: "Study", Address: "192.168.1.8"}
	for _, pair := range [][2]uint32{{0, 0}, {^uint32(0), ^uint32(0)}, {3, 4}} {
		if err := confirmInteractiveRequest(ctx, req, pair[0], pair[1], never); err == nil {
			t.Fatal(pair)
		}
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if !errors.Is(confirmInteractiveRequest(canceled, req, 3, 3, never), context.Canceled) {
		t.Fatal("canceled request")
	}
	for _, name := range []string{"a\nb", "a\u202eb", "a\u2028b", "a\u2029b", "a\x00b"} {
		req.Name = name
		if err := confirmInteractiveRequest(ctx, req, 3, 3, never); err == nil {
			t.Fatalf("accepted %q", name)
		}
	}
	req.Name, req.Address = "Study", "192.168.1.8\nFake"
	if err := confirmInteractiveRequest(ctx, req, 3, 3, never); err == nil {
		t.Fatal("accepted invalid address")
	}
}
