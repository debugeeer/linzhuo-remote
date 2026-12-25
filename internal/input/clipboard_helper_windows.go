//go:build windows

package input

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	clipboardHelperFlag        = "--clipboard-read-helper"
	clipboardHelperTimeout     = 2500 * time.Millisecond
	clipboardHelperMaxOutput   = 32 << 20
	clipboardHelperMaxStderr   = 1024
	clipboardElevationFull     = 2
	clipboardSessionUnlocked   = 1
	clipboardWTSSessionInfoEx  = 25
	clipboardDesktopReadObject = 0x0001
	clipboardUOIName           = 2
)

var (
	helperUser32            = windows.NewLazySystemDLL("user32.dll")
	helperWTSAPI32          = windows.NewLazySystemDLL("wtsapi32.dll")
	helperOpenInputDesktop  = helperUser32.NewProc("OpenInputDesktop")
	helperCloseDesktop      = helperUser32.NewProc("CloseDesktop")
	helperGetUserObjectInfo = helperUser32.NewProc("GetUserObjectInformationW")
	helperQuerySessionInfo  = helperWTSAPI32.NewProc("WTSQuerySessionInformationW")

	localSystemCheckOnce sync.Once
	localSystemProcess   bool

	userClipboardMu            sync.Mutex
	userSessionClipboardReader func(context.Context) ([]string, string, []byte, string, error)
	lastUserClipboardSeq       uint64
	lastUserClipboardDiag      string
	lastUserClipboardAt        time.Time
)

type clipboardHelperOutput struct {
	Seq      uint64   `json:"seq"`
	Files    []string `json:"files,omitempty"`
	Text     string   `json:"text,omitempty"`
	ImagePNG []byte   `json:"imagePng,omitempty"`
	Empty    bool     `json:"empty,omitempty"`
	Formats  string   `json:"formats,omitempty"`
	Error    string   `json:"error,omitempty"`
}

// Prefix of WTSINFOEXW; Level1 starts at offset 8 on 32-bit and 64-bit Windows.
type helperSessionInfoPrefix struct {
	level     uint32
	_         uint32
	sessionID uint32
	state     uint32
	flags     uint32
}

// EnableUserSessionClipboardHelper enables the LocalSystem service agent to fall
// back to a short-lived interactive-user helper when direct LocalSystem clipboard
// reads see a changed sequence number with no visible files or text.
func EnableUserSessionClipboardHelper() {
	userClipboardMu.Lock()
	userSessionClipboardReader = readUserSessionClipboardHelper
	userClipboardMu.Unlock()
}

func currentUserClipboardReader() func(context.Context) ([]string, string, []byte, string, error) {
	userClipboardMu.Lock()
	fn := userSessionClipboardReader
	userClipboardMu.Unlock()
	return fn
}

func recordUserClipboardDiag(seq uint64, diag string) {
	if diag == "" {
		return
	}
	userClipboardMu.Lock()
	lastUserClipboardSeq = seq
	lastUserClipboardDiag = diag
	lastUserClipboardAt = time.Now()
	userClipboardMu.Unlock()
}

func recentUserClipboardDiag(seq uint64) string {
	userClipboardMu.Lock()
	defer userClipboardMu.Unlock()
	if lastUserClipboardDiag == "" || time.Since(lastUserClipboardAt) > 10*time.Second {
		return ""
	}
	if seq != 0 && lastUserClipboardSeq != 0 && seq != lastUserClipboardSeq {
		return ""
	}
	return lastUserClipboardDiag
}

func isRunningAsLocalSystem() bool {
	localSystemCheckOnce.Do(func() {
		tok := windows.GetCurrentProcessToken()
		user, err := tok.GetTokenUser()
		if err != nil || user == nil || user.User.Sid == nil {
			return
		}
		sysSID, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
		if err != nil {
			return
		}
		localSystemProcess = windows.EqualSid(user.User.Sid, sysSID)
	})
	return localSystemProcess
}

func activeHelperInputDesktop() string {
	hDesk, _, _ := helperOpenInputDesktop.Call(0, 0, clipboardDesktopReadObject)
	if hDesk == 0 {
		return ""
	}
	defer helperCloseDesktop.Call(hDesk)
	var buf [128]uint16
	var needed uint32
	if ok, _, _ := helperGetUserObjectInfo.Call(
		hDesk,
		clipboardUOIName,
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)*2),
		uintptr(unsafe.Pointer(&needed)),
	); ok == 0 {
		return ""
	}
	return windows.UTF16ToString(buf[:])
}

func readHelperSessionInfo(session uint32) (helperSessionInfoPrefix, bool) {
	var info *helperSessionInfoPrefix
	var size uint32
	ok, _, _ := helperQuerySessionInfo.Call(0, uintptr(session), clipboardWTSSessionInfoEx,
		uintptr(unsafe.Pointer(&info)), uintptr(unsafe.Pointer(&size)))
	if ok == 0 || info == nil {
		return helperSessionInfoPrefix{}, false
	}
	defer windows.WTSFreeMemory(uintptr(unsafe.Pointer(info)))
	if uintptr(size) < unsafe.Sizeof(*info) || info.level != 1 || info.sessionID != session {
		return helperSessionInfoPrefix{}, false
	}
	return *info, true
}

func sessionAllowsClipboardHelper(session, console uint32, desktop string, info helperSessionInfoPrefix, hasInfo bool) bool {
	if session == 0 || session == ^uint32(0) || session != console {
		return false
	}
	if !strings.EqualFold(desktop, "Default") {
		return false
	}
	if hasInfo {
		// On Windows 10/11, WTS_SESSIONSTATE_LOCK is 0 and UNLOCK is 1
		// (UNKNOWN is 0xFFFFFFFF). Reject locked or non-active sessions.
		if info.state != windows.WTSActive || info.flags == 0 {
			return false
		}
	}
	return true
}

func openConsoleUserClipboardToken() (windows.Token, string, error) {
	if !isRunningAsLocalSystem() {
		return 0, "not-system", errors.New("not running as LocalSystem")
	}
	var session uint32
	if err := windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session); err != nil {
		return 0, "session-err", err
	}
	console := windows.WTSGetActiveConsoleSessionId()
	desktop := activeHelperInputDesktop()
	info, hasInfo := readHelperSessionInfo(session)
	if !sessionAllowsClipboardHelper(session, console, desktop, info, hasInfo) {
		return 0, fmt.Sprintf("skip(sess=%d/%d desk=%s state=%d flags=%d)", session, console, desktop, info.state, info.flags), errors.New("console desktop unavailable")
	}
	var token windows.Token
	if err := windows.WTSQueryUserToken(session, &token); err != nil {
		return 0, fmt.Sprintf("wts-token-err(%v)", err), err
	}
	selected, err := preferLimitedPrimaryToken(token)
	if err != nil {
		return token, "elevated-fallback", nil
	}
	if selected != token {
		_ = token.Close()
		return selected, "limited", nil
	}
	return selected, "user", nil
}

// preferLimitedPrimaryToken returns the non-elevated linked primary token for a
// split-admin user so the helper matches Explorer's Medium IL and LogonId LUID.
func preferLimitedPrimaryToken(token windows.Token) (windows.Token, error) {
	var elevationType uint32
	var n uint32
	if err := windows.GetTokenInformation(token, windows.TokenElevationType, (*byte)(unsafe.Pointer(&elevationType)), 4, &n); err != nil || n != 4 {
		return token, nil
	}
	if elevationType != clipboardElevationFull {
		return token, nil
	}
	linked, err := token.GetLinkedToken()
	if err != nil {
		return 0, err
	}
	var kind uint32
	if err := windows.GetTokenInformation(linked, windows.TokenType, (*byte)(unsafe.Pointer(&kind)), 4, &n); err == nil && n == 4 && kind == windows.TokenPrimary {
		return linked, nil
	}
	var primary windows.Token
	err = windows.DuplicateTokenEx(linked, windows.MAXIMUM_ALLOWED, nil, windows.SecurityIdentification, windows.TokenPrimary, &primary)
	_ = linked.Close()
	if err != nil {
		return 0, err
	}
	return primary, nil
}

type helperLimitedBuf struct {
	buf bytes.Buffer
	max int
}

func (l *helperLimitedBuf) Write(p []byte) (int, error) {
	orig := len(p)
	if remain := l.max - l.buf.Len(); remain > 0 {
		if len(p) > remain {
			p = p[:remain]
		}
		_, _ = l.buf.Write(p)
	}
	return orig, nil
}

func readUserSessionClipboardHelper(ctx context.Context) ([]string, string, []byte, string, error) {
	seqBefore := uint64(clipboardSequenceNumber())
	token, tokenMode, err := openConsoleUserClipboardToken()
	if err != nil {
		recordUserClipboardDiag(seqBefore, tokenMode)
		return nil, "", nil, tokenMode, nil
	}
	defer token.Close()

	exe, err := os.Executable()
	if err != nil || !filepath.IsAbs(exe) {
		diag := "exe-err"
		recordUserClipboardDiag(seqBefore, diag)
		return nil, "", nil, diag, nil
	}

	helperCtx, cancel := context.WithTimeout(ctx, clipboardHelperTimeout)
	defer cancel()

	cmd := exec.CommandContext(helperCtx, exe, clipboardHelperFlag)
	cmd.Dir = filepath.Dir(exe)
	if env, envErr := token.Environ(false); envErr == nil && len(env) > 0 {
		cmd.Env = env
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Token:         syscall.Token(token),
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW,
	}
	cmd.WaitDelay = 300 * time.Millisecond

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		diag := "pipe-err"
		recordUserClipboardDiag(seqBefore, diag)
		return nil, "", nil, diag, nil
	}
	stderrBuf := &helperLimitedBuf{max: clipboardHelperMaxStderr}
	cmd.Stderr = stderrBuf

	if err := cmd.Start(); err != nil {
		diag := fmt.Sprintf("start-err(%s:%v)", tokenMode, err)
		recordUserClipboardDiag(seqBefore, diag)
		return nil, "", nil, diag, nil
	}

	raw, readErr := io.ReadAll(io.LimitReader(stdoutPipe, clipboardHelperMaxOutput+1))
	waitErr := cmd.Wait()
	if readErr != nil {
		diag := fmt.Sprintf("read-err(%v)", readErr)
		recordUserClipboardDiag(seqBefore, diag)
		return nil, "", nil, diag, nil
	}
	if len(raw) > clipboardHelperMaxOutput {
		diag := "output-too-large"
		recordUserClipboardDiag(seqBefore, diag)
		return nil, "", nil, diag, nil
	}
	if waitErr != nil {
		detail := strings.TrimSpace(stderrBuf.buf.String())
		if detail != "" {
			diag := fmt.Sprintf("exit-err(%s:%s)", tokenMode, detail)
			recordUserClipboardDiag(seqBefore, diag)
			return nil, "", nil, diag, nil
		}
		diag := fmt.Sprintf("exit-err(%s:%v)", tokenMode, waitErr)
		recordUserClipboardDiag(seqBefore, diag)
		return nil, "", nil, diag, nil
	}

	var out clipboardHelperOutput
	if err := json.Unmarshal(raw, &out); err != nil {
		diag := fmt.Sprintf("json-err(%s)", tokenMode)
		recordUserClipboardDiag(seqBefore, diag)
		return nil, "", nil, diag, nil
	}
	seq := out.Seq
	if seq == 0 {
		seq = uint64(clipboardSequenceNumber())
	}
	if out.Error != "" {
		diag := fmt.Sprintf("clip-err(%s:%s)", tokenMode, out.Error)
		recordUserClipboardDiag(seq, diag)
		if out.Error == errClipboardFileList.Error() {
			return nil, "", nil, diag, errClipboardFileList
		}
		return nil, "", nil, diag, nil
	}
	if len(out.Files) > 0 {
		diag := fmt.Sprintf("ok(%s:files=%d)", tokenMode, len(out.Files))
		recordUserClipboardDiag(seq, diag)
		return out.Files, "", nil, diag, nil
	}
	if out.Text != "" {
		diag := fmt.Sprintf("ok(%s:text=%d)", tokenMode, len(out.Text))
		recordUserClipboardDiag(seq, diag)
		return nil, out.Text, nil, diag, nil
	}
	if len(out.ImagePNG) > 0 && ValidateClipboardPNG(out.ImagePNG) == nil {
		diag := fmt.Sprintf("ok(%s:image=%d)", tokenMode, len(out.ImagePNG))
		recordUserClipboardDiag(seq, diag)
		return nil, "", out.ImagePNG, diag, nil
	}
	diag := fmt.Sprintf("empty(%s:%s)", tokenMode, out.Formats)
	recordUserClipboardDiag(seq, diag)
	return nil, "", nil, diag, nil
}

// RunClipboardReadHelper executes inside the logged-in user's interactive desktop
// session to read clipboard files or plain text and return sanitized JSON to the
// parent LocalSystem service agent over stdout pipe.
func RunClipboardReadHelper() error {
	kind, err := windows.GetFileType(windows.Handle(os.Stdout.Fd()))
	if err != nil || kind != windows.FILE_TYPE_PIPE {
		return errors.New("clipboard helper requires stdout pipe")
	}
	ctx, cancel := context.WithTimeout(context.Background(), clipboardHelperTimeout)
	defer cancel()

	out := readClipboardForHelper(ctx)
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	return enc.Encode(out)
}

func readClipboardForHelper(ctx context.Context) clipboardHelperOutput {
	out := clipboardHelperOutput{Seq: uint64(clipboardSequenceNumber())}
	if err := acquireWinClipboard(ctx); err != nil {
		out.Error = err.Error()
		return out
	}
	defer releaseWinClipboard()
	return readClipboardForHelperLocked(ctx, out)
}

func readClipboardForHelperLocked(ctx context.Context, out clipboardHelperOutput) clipboardHelperOutput {
	files, text, imgPNG, empty, formats, err := readWinClipboardSnapshotDetailed(ctx)
	out.Seq = uint64(clipboardSequenceNumber())
	if err != nil {
		out.Error = err.Error()
		return out
	}
	out.Files = files
	out.Text = text
	out.ImagePNG = imgPNG
	out.Empty = empty
	if len(files) == 0 && text == "" && len(imgPNG) == 0 {
		out.Formats = formats
	}
	return out
}
