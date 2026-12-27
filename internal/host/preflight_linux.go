package host

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"

	"lanremote/internal/capture"
	"lanremote/internal/input"
	"lanremote/internal/linuxdesktop"
)

func usesPortal() bool { return !linuxdesktop.XvfbRequested() && linuxdesktop.IsWayland() }

func openHostDesktop(ctx context.Context, cancel context.CancelFunc, ffmpeg string) (*input.Controller, captureFunc, error) {
	if linuxdesktop.XvfbRequested() {
		if !curtainSupported() {
			return nil, nil, errors.New("独立 Xvfb 模式需要普通用户在本机 X11 桌面登录，并启用系统锁屏服务。已停止共享。")
		}
		device, err := input.New()
		if err != nil {
			return nil, nil, err
		}
		if err := capture.CheckLinuxCapture(ctx, ffmpeg); err != nil {
			device.Close()
			return nil, nil, err
		}
		return device, captureXvfb(device.Xvfb()), nil
	}
	if !usesPortal() {
		if err := capture.CheckLinuxCapture(ctx, ffmpeg); err != nil {
			return nil, nil, err
		}
		device, err := input.New()
		return device, capture.Start, err
	}
	if err := capture.CheckWaylandCapture(ctx); err != nil {
		return nil, nil, err
	}
	session, err := linuxdesktop.OpenPortal(ctx)
	if err != nil {
		return nil, nil, err
	}
	go func() {
		select {
		case <-session.Done():
			cancel()
		case <-ctx.Done():
		}
	}()
	stream := func(ctx context.Context, config capture.Config, write func([]byte) error) error {
		return capture.StartWayland(ctx, config, session, write)
	}
	return input.NewPortal(ctx, session), stream, nil
}

// libxcb may choose a different Unix socket than XGB. Before forwarding
// even the first packet, ask the authenticated input server to identify
// the actual encoder. A restart invalidates the previous check.
func captureXvfb(x *linuxdesktop.Xvfb) captureFunc {
	return func(ctx context.Context, cfg capture.Config, send func([]byte) error) error {
		ctx, stop := context.WithCancel(ctx)
		defer stop()
		var current atomic.Pointer[func() bool]
		ctx = capture.WithVideoProcess(ctx, func(pid int) func() {
			release := x.BindVideo(pid)
			check := sync.OnceValue(x.VideoCheck())
			current.Store(&check)
			return func() {
				current.CompareAndSwap(&check, nil)
				release()
			}
		})
		var rejected error
		err := capture.Start(ctx, cfg, func(packet []byte) error {
			check := current.Load()
			if check == nil || !(*check)() || current.Load() != check {
				rejected = errors.New("无法通过 XRes 确认采集与键鼠使用同一台私有 Xvfb，已停止发送画面。")
				stop()
				return rejected
			}
			return send(packet)
		})
		if rejected != nil {
			return rejected
		}
		return err
	}
}
