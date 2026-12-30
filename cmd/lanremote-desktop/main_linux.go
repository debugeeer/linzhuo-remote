package main

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"github.com/godbus/dbus/v5"

	"lanremote/internal/diag"
	"lanremote/internal/linuxdesktop"
	"lanremote/internal/update"
	"lanremote/internal/viewer"
)

func main() {
	if handled, err := maybeRunMCPMode(os.Args[1:]); handled {
		if err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	closeLog := initLinuxDesktopLog()
	defer closeLog()
	sessionType := "unknown"
	if linuxdesktop.IsWayland() {
		sessionType = "wayland"
	} else if os.Getenv("DISPLAY") != "" {
		sessionType = "x11"
	}
	slog.Info("Linzhuo Linux 启动", "version", update.BuildVersion, "pid", os.Getpid(), "arch", runtime.GOARCH, "session", sessionType)

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer cancel()
	launchURL, desktop, stop, err := viewer.StartDesktop(ctx)
	if err != nil {
		slog.Error("无法启动本机页面", "error", err)
		os.Exit(1)
	}
	defer stop()
	desktop.StartSharingIfConfigured()
	fmt.Printf("请在本机支持 WebRTC 和 H.264 的浏览器中打开：\n%s\n请保留此终端，按 Ctrl+C 可退出邻桌并停止共享。\n", launchURL)
	if linuxdesktop.XvfbRequested() {
		fmt.Println("已关闭自动打开管理页。请仅在本机实体桌面的浏览器中打开上面的私密地址，切勿分享。")
		fmt.Println("请先确认共享的是独立 Xvfb 桌面。保密功能须由机主授权，主控开启并确认后才生效。")
	} else if os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != "" {
		page, err := openBrowser(ctx, launchURL)
		if err == nil {
			defer os.Remove(page)
		} else {
			slog.Warn("无法自动打开浏览器，请手动打开上面的本机地址。", "error", err)
		}
	}
	<-ctx.Done()
}

func initLinuxDesktopLog() func() {
	path := diag.DefaultLogFile()
	file, err := openLinuxDesktopLog(path)
	output := &linuxDesktopLog{file: file, fallback: io.MultiWriter(diag.CaptureWriter(nil), os.Stderr)}
	if err == nil {
		diag.SetLogFile(path)
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(output, &slog.HandlerOptions{Level: slog.LevelInfo})))
	if err != nil {
		slog.Warn("无法写入本机日志文件，本次日志可从内存导出", "error", err)
		return func() {}
	}
	return func() { _ = file.Close() }
}

type linuxDesktopLog struct {
	file     *os.File
	fallback io.Writer
}

// Write is called serially by the slog text handler.
func (l *linuxDesktopLog) Write(p []byte) (int, error) {
	if l.file != nil {
		if _, err := l.file.Write(p); err != nil {
			diag.SetLogFile("")
			_ = l.file.Close()
			l.file = nil
			_, _ = fmt.Fprintf(l.fallback, "无法继续写入本机日志文件，后续日志从内存导出：%v\n", err)
		}
	}
	return l.fallback.Write(p)
}

func openLinuxDesktopLog(path string) (*os.File, error) {
	if path == "" {
		return nil, errors.New("无法确定用户缓存目录")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if info, err := os.Stat(path); err == nil && info.Size() > 2<<20 {
		if err := os.Rename(path, path+".old"); err != nil {
			return nil, err
		}
	}
	return os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
}

func openBrowser(ctx context.Context, launchURL string) (string, error) {
	// Only the private bootstrap page contains the local sharing key.
	page, err := os.CreateTemp("", "linzhuo-*.html")
	if err != nil {
		return "", err
	}
	name := page.Name()
	target := html.EscapeString(launchURL)
	_, err = fmt.Fprintf(page, `<!doctype html><meta charset="utf-8"><meta name="referrer" content="no-referrer"><meta http-equiv="refresh" content="0;url=%s"><a href="%s">打开邻桌</a>`, target, target)
	closeErr := page.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(name)
		return "", err
	}
	go func() {
		if err := openPageViaPortal(ctx, name); err == nil || ctx.Err() != nil {
			return
		}
		cmd := exec.Command("xdg-open", name)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := cmd.Run(); err != nil && ctx.Err() == nil {
			slog.Warn("无法自动打开浏览器，请手动打开终端显示的本机地址。", "error", err)
		}
	}()
	return name, nil
}

func openPageViaPortal(ctx context.Context, name string) error {
	// A confined browser may have a private /tmp. OpenFile exports just this
	// document to the selected application via a read-only descriptor.
	file, err := os.Open(name)
	if err != nil {
		return err
	}
	defer file.Close()
	conn, err := dbus.ConnectSessionBus(dbus.WithContext(ctx))
	if err != nil {
		return err
	}
	defer conn.Close()
	if !conn.SupportsUnixFDs() {
		return errors.New("desktop bus does not support Unix file descriptors")
	}
	const portal = "org.freedesktop.portal.Desktop"
	const response = "org.freedesktop.portal.Request.Response"
	notices := make(chan *dbus.Signal, 8)
	conn.Signal(notices)
	callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := conn.AddMatchSignalContext(callCtx, dbus.WithMatchSender(portal),
		dbus.WithMatchInterface("org.freedesktop.portal.Request"), dbus.WithMatchMember("Response")); err != nil {
		return err
	}
	var request dbus.ObjectPath
	desktop := conn.Object(portal, "/org/freedesktop/portal/desktop")
	options := map[string]dbus.Variant{"writable": dbus.MakeVariant(false)}
	if err := desktop.CallWithContext(callCtx, "org.freedesktop.portal.OpenURI.OpenFile", 0,
		"", dbus.UnixFD(file.Fd()), options).Store(&request); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case notice, ok := <-notices:
			if !ok {
				return errors.New("desktop portal disconnected")
			}
			if notice.Path != request || notice.Name != response {
				continue
			}
			if len(notice.Body) > 0 {
				switch notice.Body[0] {
				case uint32(0), uint32(1):
					// The URI opened or the user cancelled the app chooser.
					return nil
				}
			}
			return errors.New("desktop portal could not open the browser")
		}
	}
}
