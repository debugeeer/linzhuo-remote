package capture

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

type vddTestTransport func(*http.Request) (*http.Response, error)

func (f vddTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestVDDCDNOnly(t *testing.T) {
	const wantURL = "https://yl.zj-ai.cn/linzhuo/runtime/parsec-vdd-0.45.0.0.exe"
	if parsecVDDBytes != 517256 || parsecVDDSHA256 != "e23332448fdaf5aa017cb308db5ef6855fac526a7ded05d80c039404126d5362" {
		t.Fatal("update the package size and digest together with the CDN object")
	}
	for _, tc := range []struct {
		name     string
		status   int
		location string
		length   int64
		size     int
		wantErr  string
	}{
		{"unreachable", 0, "", -1, 0, "offline"},
		{"upstream", 302, "https://builds.parsec.app/vdd/parsec-vdd-0.45.0.0.exe", -1, 0, "HTTP 302"},
		{"untrusted", 302, "https://evil-parsec.app/vdd/parsec-vdd-0.45.0.0.exe", -1, 0, "HTTP 302"},
		{"wrong path", 301, "/linzhuo/runtime/other.exe", -1, 0, "HTTP 301"},
		{"different port", 307, "https://yl.zj-ai.cn:8443/linzhuo/runtime/parsec-vdd-0.45.0.0.exe", -1, 0, "HTTP 307"},
		{"downgrade", 308, "http://yl.zj-ai.cn/linzhuo/runtime/parsec-vdd-0.45.0.0.exe", -1, 0, "HTTP 308"},
		{"loop", 302, wantURL, -1, 0, "HTTP 302"},
		{"http failure", 503, "", -1, 0, "HTTP 503"},
		{"partial", 206, "", -1, 0, "HTTP 206"},
		{"bad length", 200, "", 1, 1, "长度"},
		{"empty", 200, "", -1, 0, "大小"},
		{"truncated", 200, "", parsecVDDBytes, parsecVDDBytes - 1, "大小"},
		{"oversized", 200, "", -1, parsecVDDBytes + 2000, "大小"},
		{"corrupt", 200, "", parsecVDDBytes, parsecVDDBytes, "校验和"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dest := filepath.Join(t.TempDir(), "setup.exe")
			calls := 0
			body := bytes.NewReader(make([]byte, tc.size))
			transport := vddTestTransport(func(req *http.Request) (*http.Response, error) {
				calls++
				if calls != 1 || req.Method != http.MethodGet || req.URL.String() != wantURL {
					t.Fatalf("unexpected request %d %s %s", calls, req.Method, req.URL)
				}
				if tc.status == 0 {
					return nil, errors.New("offline")
				}
				return &http.Response{
					StatusCode:    tc.status,
					Header:        http.Header{"Location": []string{tc.location}},
					ContentLength: tc.length,
					Body:          io.NopCloser(body),
					Request:       req,
				}, nil
			})
			err := downloadVerifiedVDD(t.Context(), dest, transport)
			if calls != 1 || err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("requests=%d error=%v, want %s", calls, err, tc.wantErr)
			}
			if tc.size-body.Len() > parsecVDDBytes+1 {
				t.Fatal("read exceeded the package limit")
			}
			if _, err := os.Stat(dest); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("unexpected staged file: %v", err)
			}
		})
	}
}

func TestVDDBootClaimFailsClosed(t *testing.T) {
	claimErr := errors.New("missing boot record")
	claims := 0
	install := bootVDDInstaller(func(string) (bool, error) {
		claims++
		return false, claimErr
	}, func(context.Context, string) error {
		t.Fatal("unexpected installation")
		return nil
	})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := install(ctx, ""); !errors.Is(err, context.Canceled) || claims != 0 {
		t.Fatalf("cancelled before claim: claims=%d err=%v", claims, err)
	}
	if err := install(t.Context(), ""); !errors.Is(err, claimErr) || claims != 1 {
		t.Fatalf("boot record failure: claims=%d err=%v", claims, err)
	}
}

func TestVDDRejectsTamperedStagingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "setup.exe")
	if err := os.WriteFile(path, make([]byte, parsecVDDBytes), 0600); err != nil {
		t.Fatal(err)
	}
	if f, err := openVerifiedVDD(path); err == nil {
		f.Close()
		t.Fatal("tampered installer accepted")
	}
	if err := os.Remove(path); err != nil {
		t.Fatalf("verification leaked the installer handle: %v", err)
	}
}

func TestVDDInstallLock(t *testing.T) {
	dir := t.TempDir()
	h, err := acquireVDDInstallLock(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Millisecond)
	defer cancel()
	other, err := acquireVDDInstallLock(ctx, dir)
	windows.CloseHandle(h)
	if err == nil {
		windows.CloseHandle(other)
		t.Fatal("concurrent setup acquired the same lock")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("contending installer did not respect cancellation: %v", err)
	}
	again, err := acquireVDDInstallLock(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	windows.CloseHandle(again)
	if items, err := os.ReadDir(dir); err != nil || len(items) > 0 {
		t.Fatalf("install lock not cleaned up: %v %v", items, err)
	}
}

func TestVDDBootInstallOnce(t *testing.T) {
	dir := t.TempDir()
	var claims, executions int
	failure := errors.New("installer failed")
	install := func(context.Context, string) error {
		executions++
		return failure
	}
	atBoot := bootVDDInstaller(func(action string) (bool, error) {
		if action != "install-vdd" {
			t.Fatalf("unexpected claim %q", action)
		}
		claims++
		return claims == 1, nil
	}, install)
	offline := errors.New("offline")
	for _, tc := range []struct {
		manual            bool
		downloadErr, want error
		wantExecutions    int
	}{
		{false, offline, offline, 0},
		{false, nil, failure, 1},
		{false, nil, ErrVDDBootInstallAttempted, 1},
		{true, nil, failure, 2},
	} {
		run := atBoot
		if tc.manual {
			run = install
		}
		err := provisionVDD(t.Context(), dir,
			func() (bool, error) { return true, nil },
			func(context.Context, string) error { return tc.downloadErr },
			run, func() (bool, string) { return false, "" })
		if !errors.Is(err, tc.want) || executions != tc.wantExecutions {
			t.Fatalf("runs=%d error=%v, want runs=%d error=%v", executions, err, tc.wantExecutions, tc.want)
		}
	}
	if claims != 2 {
		t.Fatalf("unexpected boot claims: %d", claims)
	}
}
