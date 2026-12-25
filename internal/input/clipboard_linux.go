package input

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xfixes"
	"github.com/jezek/xgb/xproto"
)

type x11Clipboard struct {
	executable string
	display    string
	seq        atomic.Uint64
}

func openX11Clipboard(conn *xgb.Conn, root xproto.Window, display string) *x11Clipboard {
	executable, err := exec.LookPath("xclip")
	if err != nil || xfixes.Init(conn) != nil {
		return nil
	}
	if _, err := xfixes.QueryVersion(conn, 1, 0).Reply(); err != nil {
		return nil
	}
	atom, err := xproto.InternAtom(conn, false, 9, "CLIPBOARD").Reply()
	if err != nil {
		return nil
	}
	mask := uint32(xfixes.SelectionEventMaskSetSelectionOwner | xfixes.SelectionEventMaskSelectionWindowDestroy | xfixes.SelectionEventMaskSelectionClientClose)
	if xfixes.SelectSelectionInputChecked(conn, root, atom.Atom, mask).Check() != nil {
		return nil
	}
	return &x11Clipboard{executable: executable, display: display}
}

func (c *Controller) ClipboardAvailable() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return false
	}
	if c.native.portal != nil {
		return c.native.portal.ClipboardEnabled()
	}
	return c.native.clipboard != nil
}

func (c *Controller) ClipboardSeq() uint64 {
	if c == nil {
		return 0
	}
	if c.native.portal != nil {
		return c.native.portal.ClipboardSeq()
	}
	if cb := c.native.clipboard; cb != nil {
		return cb.seq.Load()
	}
	return 0
}

func (cb *x11Clipboard) command(ctx context.Context, mode string) *exec.Cmd {
	return exec.CommandContext(ctx, cb.executable, "-display", cb.display, "-selection", "clipboard", "-target", "UTF8_STRING", mode)
}

func (c *Controller) ClipboardRead(ctx context.Context) (string, error) {
	var data []byte
	var err error
	if c.native.portal != nil {
		data, err = c.native.portal.ReadClipboardText(ctx, MaxClipboardBytes)
	} else if cb := c.native.clipboard; cb != nil {
		cmd := cb.command(ctx, "-out")
		out, err := cmd.StdoutPipe()
		if err != nil {
			return "", err
		}
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Start(); err != nil {
			return "", err
		}
		buffer, readErr := io.ReadAll(io.LimitReader(out, MaxClipboardBytes+1))
		_ = out.Close()
		waitErr := cmd.Wait()
		if len(buffer) > MaxClipboardBytes {
			return "", errClipboardTooLarge
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if readErr != nil {
			return "", readErr
		}
		if waitErr != nil {
			if strings.Contains(stderr.String(), "not available") {
				return "", nil // Selection empty or owned by a non-text application.
			}
			return "", waitErr
		}
		data = buffer
	} else {
		return "", errors.New("此桌面未启用剪贴板共享")
	}
	if err != nil {
		return "", err
	}
	return normalizeClipboardText(string(data))
}

func (c *Controller) ClipboardWrite(ctx context.Context, text string) error {
	text, err := normalizeClipboardText(text)
	if err != nil {
		return err
	}
	if c.native.portal != nil {
		return c.native.portal.WriteClipboardText(ctx, text)
	}
	if cb := c.native.clipboard; cb != nil {
		cmd := cb.command(ctx, "-in")
		cmd.Stdin = strings.NewReader(text)
		// xclip forks a selection owner. Its stdout/stderr must not be pipes
		// held open after the parent exits, or Run would wait until the next copy.
		return cmd.Run()
	}
	return errors.New("此桌面未启用剪贴板共享")
}

func (c *Controller) ClipboardPaste(ctx context.Context, text string) error {
	if err := c.ClipboardWrite(ctx, text); err != nil {
		return err
	}
	return c.ClipboardSendPaste(ctx)
}

func (c *Controller) ClipboardSendPaste(ctx context.Context) error {
	return c.clipboardChord(ctx, "KeyV")
}

func (c *Controller) ClipboardBeginCopy(ctx context.Context) (uint64, error) {
	before := c.ClipboardSeq()
	return before, c.clipboardChord(ctx, "KeyC")
}

func (c *Controller) clipboardChord(ctx context.Context, code string) (err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return errors.New("input controller is closed")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !c.keys["ControlLeft"] && !c.keys["ControlRight"] {
		if err := c.native.key(Event{Code: "ControlLeft", Down: true}, false); err != nil {
			return err
		}
		defer func() {
			err = errors.Join(err, c.native.key(Event{Code: "ControlLeft"}, false))
		}()
	}
	if err := c.native.key(Event{Code: code, Down: true}, false); err != nil {
		return err
	}
	return c.native.key(Event{Code: code}, false)
}

func (c *Controller) ClipboardWaitCopy(ctx context.Context, before uint64) (string, []string, error) {
	deadline := time.NewTimer(time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(15 * time.Millisecond)
	defer tick.Stop()
	for c.ClipboardSeq() == before {
		select {
		case <-ctx.Done():
			return "", nil, ctx.Err()
		case <-deadline.C:
			return "", nil, ErrClipboardUnchanged
		case <-tick.C:
		}
	}
	text, err := c.ClipboardRead(ctx)
	return text, nil, err
}

func (c *Controller) ClipboardCopy(ctx context.Context) (string, error) {
	before, err := c.ClipboardBeginCopy(ctx)
	if err != nil {
		return "", err
	}
	text, _, err := c.ClipboardWaitCopy(ctx, before)
	return text, err
}

// These are called by the local desktop file endpoints. Linux hosts only
// implement the text protocol and do not advertise the file clipboard interface.
func (*Controller) ClipboardReadFiles(context.Context) ([]string, error) { return nil, nil }
func (*Controller) ClipboardWriteFiles(context.Context, []string) error {
	return errors.New("Linux 剪贴板仅支持文本")
}
func (*Controller) ClipboardHasImage() bool                             { return false }
func (*Controller) ClipboardReadImage(context.Context) ([]byte, error)  { return nil, nil }
func (*Controller) ClipboardWriteImage(context.Context, []byte) error {
	return errors.New("Linux 剪贴板仅支持文本")
}
