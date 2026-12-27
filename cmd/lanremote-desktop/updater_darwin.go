//go:build darwin && cgo

package main

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"log"
	"os/exec"
	"strings"
	"sync"
	"time"

	"lanremote/internal/host"
	"lanremote/internal/update"
)

const downloadPageURL = "https://lz.zj-ai.cn/"

type desktopUpdater struct {
	ctx           context.Context
	cancel        context.CancelFunc
	client        *update.Client
	host          *host.Desktop
	key           string
	quitFn        func()
	saveSessions  func()
	sessionsSaved chan bool
	mu            sync.Mutex
	downloads     sync.WaitGroup
	status        host.UpdateStatus
	release       *update.Release
	stage         *update.Stage
	autoInstall   bool
}

func newDesktopUpdater(ctx context.Context, desktopKey string, desktopHost *host.Desktop, quitFn func()) *desktopUpdater {
	ctx, cancel := context.WithCancel(ctx)
	channel := update.LoadChannel()
	updater := &desktopUpdater{
		ctx:           ctx,
		cancel:        cancel,
		host:          desktopHost,
		key:           desktopKey,
		quitFn:        quitFn,
		sessionsSaved: make(chan bool, 1),
		status:        host.UpdateStatus{State: "unconfigured", Channel: channel, CurrentVersion: update.BuildVersion},
	}
	if client, err := update.NewClientForChannel(channel); err == nil {
		updater.client = client
		updater.status = host.UpdateStatus{State: "idle", Channel: client.Channel(), CurrentVersion: client.Version()}
		go updater.schedule()
	}
	return updater
}

// UpdateStatus implements host.UpdateController.
func (u *desktopUpdater) UpdateStatus() host.UpdateStatus {
	u.mu.Lock()
	defer u.mu.Unlock()
	st := u.status
	st.AutoInstall = u.autoInstall
	return st
}

// TriggerRemoteUpdate implements host.UpdateController so LAN peers (Windows or Mac)
// can synchronize updates across all devices in one click.
func (u *desktopUpdater) TriggerRemoteUpdate(install bool) (host.UpdateStatus, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.ctx.Err() != nil {
		return host.UpdateStatus{}, errors.New("邻桌正在关闭")
	}
	if u.client == nil {
		return u.status, nil
	}
	if install {
		u.autoInstall = true
		u.status.AutoInstall = true
	}
	switch u.status.State {
	case "idle", "current", "error":
		u.checkLocked()
	case "available":
		u.startDownloadLocked(u.release)
	case "ready":
		if install {
			u.status.State, u.status.Message = "installing", ""
			go u.restart(250 * time.Millisecond)
		}
	}
	st := u.status
	st.AutoInstall = u.autoInstall
	return st, nil
}

func (u *desktopUpdater) action(action, capability string) (host.UpdateStatus, error) {
	if subtle.ConstantTimeCompare([]byte(u.key), []byte(capability)) != 1 {
		return host.UpdateStatus{}, errors.New("请在当前邻桌窗口检查更新")
	}
	// The installer must have started before the view may acknowledge.
	if action == "sessions-saved" || action == "sessions-failed" {
		u.mu.Lock()
		defer u.mu.Unlock()
		if u.status.State != "installing" || u.stage != nil {
			return host.UpdateStatus{}, errors.New("未开始更新交接")
		}
		select {
		case u.sessionsSaved <- action == "sessions-saved":
		default:
		}
		return host.UpdateStatus{}, nil
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.ctx.Err() != nil {
		return host.UpdateStatus{}, errors.New("邻桌正在关闭")
	}
	switch action {
	case "status":
	case "check":
		u.checkLocked()
	case "install":
		switch u.status.State {
		case "available":
			u.startDownloadLocked(u.release)
		case "ready":
			u.status.State, u.status.Message = "installing", ""
			go u.restart(150 * time.Millisecond)
		}
	case "auto-install":
		if u.client == nil {
			break
		}
		u.autoInstall = true
		u.status.AutoInstall = true
		switch u.status.State {
		case "idle", "current", "error":
			u.checkLocked()
		case "available":
			u.startDownloadLocked(u.release)
		case "ready":
			u.status.State, u.status.Message = "installing", ""
			go u.restart(150 * time.Millisecond)
		}
	case "channel-beta", "channel-stable":
		target := update.ChannelStable
		if action == "channel-beta" {
			target = update.ChannelBeta
		}
		if err := u.setChannelLocked(target); err != nil {
			return u.status, err
		}
	case "reveal":
		if u.stage == nil {
			return u.status, errors.New("尚未下载安装包")
		}
		if err := u.stage.Reveal(); err != nil {
			return u.status, err
		}
	case "open-downloads":
		if err := exec.Command("/usr/bin/open", downloadPageURL).Start(); err != nil {
			return u.status, fmt.Errorf("无法打开下载页面：%w", err)
		}
	default:
		return host.UpdateStatus{}, errors.New("更新操作无效")
	}
	st := u.status
	st.AutoInstall = u.autoInstall
	return st, nil
}

func (u *desktopUpdater) startDownloadLocked(release *update.Release) {
	if release == nil {
		return
	}
	u.status.State, u.status.Message = "connecting", ""
	u.status.ReceivedBytes, u.status.TotalBytes = 0, release.Size()
	u.downloads.Add(1)
	go u.download(release)
}

func (u *desktopUpdater) schedule() {
	select {
	case <-u.ctx.Done():
		return
	case <-time.After(time.Second):
	}
	ticker := time.NewTicker(6 * time.Hour)
	defer ticker.Stop()
	for {
		u.mu.Lock()
		u.checkLocked()
		u.mu.Unlock()
		select {
		case <-u.ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (u *desktopUpdater) checkLocked() {
	switch u.status.State {
	case "idle", "current", "available", "error":
		client := u.client
		if client == nil {
			return
		}
		u.status.State, u.status.Message = "checking", ""
		u.status.ReceivedBytes, u.status.TotalBytes = 0, 0
		go u.check(client)
	}
}

func (u *desktopUpdater) setChannelLocked(channel string) error {
	channel = update.NormalizeChannel(channel)
	if u.status.State == "installing" {
		return errors.New("正在安装更新，暂无法切换通道")
	}
	if err := update.SaveChannel(channel); err != nil {
		return fmt.Errorf("无法保存更新通道设置：%w", err)
	}
	u.status.Channel = channel
	if u.client != nil {
		client, err := update.NewClientForChannel(channel)
		if err != nil {
			return fmt.Errorf("无法切换更新通道：%w", err)
		}
		u.client = client
		u.release = nil
		if u.stage != nil {
			_ = u.stage.Close()
			u.stage = nil
		}
		u.autoInstall = false
		u.status.AutoInstall = false
		u.status.CanReveal = false
		u.status.Version, u.status.Notes, u.status.Message = "", "", ""
		u.status.ReceivedBytes, u.status.TotalBytes = 0, 0
		u.status.State = "idle"
		u.checkLocked()
	}
	return nil
}

// TriggerLocalUpdate checks and installs an Ed25519-signed test package from a
// LAN HTTP server when this device has opted into the Beta test channel.
func (u *desktopUpdater) TriggerLocalUpdate(baseURL string, install bool) (host.UpdateStatus, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.ctx.Err() != nil {
		return host.UpdateStatus{}, errors.New("邻桌正在关闭")
	}
	if u.status.Channel != update.ChannelBeta {
		return u.status, errors.New("本机未开启「接收测试版更新」，已拒绝局域网本地测试源")
	}
	if u.status.State == "installing" {
		return u.status, errors.New("本机正在安装更新")
	}
	manifestURL, err := update.LocalManifestURL(baseURL, false)
	if err != nil {
		return u.status, err
	}
	client, err := update.NewLocalClient(manifestURL)
	if err != nil {
		return u.status, err
	}
	u.client = client
	u.release = nil
	if u.stage != nil {
		_ = u.stage.Close()
		u.stage = nil
	}
	u.autoInstall = install
	u.status.AutoInstall = install
	u.status.CanReveal = false
	u.status.Version, u.status.Notes, u.status.Message = "", "", ""
	u.status.ReceivedBytes, u.status.TotalBytes = 0, 0
	u.status.State = "checking"
	go u.check(client)
	st := u.status
	st.AutoInstall = u.autoInstall
	return st, nil
}

// SetUpdateChannel implements host.updateChannelSetter for owner-authenticated requests.
func (u *desktopUpdater) SetUpdateChannel(channel string) (host.UpdateStatus, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if err := u.setChannelLocked(channel); err != nil {
		return u.status, err
	}
	st := u.status
	st.AutoInstall = u.autoInstall
	return st, nil
}

func (u *desktopUpdater) check(client *update.Client) {
	release, err := client.Check(u.ctx)
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.ctx.Err() != nil || u.client != client {
		return
	}
	if err != nil {
		u.autoInstall = false
		u.status.AutoInstall = false
		u.status.State, u.status.Message = "error", fmt.Sprintf("暂时无法检查更新：%v", err)
		return
	}
	u.release = release
	if release == nil {
		u.autoInstall = false
		u.status.AutoInstall = false
		u.status.State, u.status.Version, u.status.Notes = "current", "", ""
		return
	}
	u.status.Version, u.status.Notes = release.Version(), release.Notes()
	u.startDownloadLocked(release)
}

func (u *desktopUpdater) download(release *update.Release) {
	defer u.downloads.Done()
	stage, err := u.client.Stage(u.ctx, release, func(progress update.DownloadProgress) {
		u.mu.Lock()
		defer u.mu.Unlock()
		u.status.State = string(progress.Phase)
		u.status.ReceivedBytes, u.status.TotalBytes = progress.Received, progress.Total
	})
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.ctx.Err() != nil {
		if stage != nil {
			_ = stage.Close()
		}
		return
	}
	if err != nil {
		u.autoInstall = false
		u.status.AutoInstall = false
		u.status.State = "available"
		switch {
		case errors.Is(err, update.ErrDownloadStalled):
			u.status.Message = "下载长时间没有收到数据，请检查网络后重试。"
		case errors.Is(err, context.DeadlineExceeded):
			u.status.Message = "下载超时，请检查网络后重试。"
		default:
			u.status.Message = fmt.Sprintf("更新下载失败：%v", err)
		}
		return
	}
	if u.stage != nil {
		_ = u.stage.Close()
	}
	u.stage = stage
	u.status.CanReveal = true
	if u.autoInstall {
		u.status.State, u.status.Message = "installing", ""
		log.Printf("[update] macOS 新版 v%s 已下载校验完成，即将自动替换并重启", u.status.Version)
		go u.restart(250 * time.Millisecond)
		return
	}
	u.status.State = "ready"
}

func (u *desktopUpdater) restart(grace time.Duration) {
	if grace > 0 {
		select {
		case <-u.ctx.Done():
			return
		case <-time.After(grace):
		}
	}
	u.mu.Lock()
	ver := u.status.Version
	if u.ctx.Err() != nil || u.stage == nil {
		u.mu.Unlock()
		return
	}
	stage := u.stage
	var resume func()
	var relayFailed bool
	err := stage.StartAfter(func() error {
		if u.host == nil {
			return nil
		}
		var err error
		resume, err = u.prepareRestartLocked(stage, u.host.PrepareRelayForUpdate)
		relayFailed = err != nil
		return err
	})
	if err != nil {
		if u.ctx.Err() != nil || u.stage != stage {
			u.mu.Unlock()
			return
		}
		result := "preflight-failed"
		if relayFailed {
			result = "relay-not-ready"
		}
		if errors.Is(err, update.ErrMacAppReadOnly) {
			result = "read-only"
		}
		log.Printf("[update] macOS install v%s result=%s", ver, result)
		u.autoInstall = false
		u.status.AutoInstall = false
		u.status.State, u.status.Message = "ready", strings.TrimSpace(err.Error())
		if !relayFailed {
			u.status.Message += "。你也可以打开安装包位置手动替换。"
		}
		u.status.CanReveal = true
		u.mu.Unlock()
		if resume != nil {
			resume()
		}
		return
	}
	log.Printf("[update] 已启动 macOS v%s 自动更新，邻桌即将退出并重启", ver)
	u.stage = nil
	u.mu.Unlock()
	if u.host != nil {
		u.host.NotifyUpdating(ver)
		select {
		case <-u.ctx.Done():
			return
		case <-time.After(150 * time.Millisecond):
		}
	}
	// Start() succeeded. Save before the native application exits.
	if u.saveSessions != nil {
		u.saveSessions()
		select {
		case ok := <-u.sessionsSaved:
			if !ok {
				log.Printf("[update] 无法保存自动重连记录，更新后需手动重连")
			}
		case <-time.After(2 * time.Second):
			log.Printf("[update] 未收到主控会话保存回执，更新后请核对连接")
		case <-u.ctx.Done():
			return
		}
	}
	if u.quitFn != nil {
		u.quitFn()
	}
}

// Called with u.mu held. Do not block update status or application shutdown
// while macOS asks the owner to restore the system proxy. Revalidate the
// exact staged update before permitting the helper to launch.
func (u *desktopUpdater) prepareRestartLocked(stage *update.Stage, prepare func(context.Context) (func(), error)) (func(), error) {
	u.status.Message = "正在恢复网络出口设置。如 macOS 提示授权，请在本机确认。"
	u.mu.Unlock()
	resume, err := prepare(u.ctx)
	u.mu.Lock()
	if u.ctx.Err() != nil || u.stage != stage || u.status.State != "installing" {
		return nil, context.Canceled
	}
	u.status.Message = ""
	return resume, err
}

func (u *desktopUpdater) close() {
	u.mu.Lock()
	u.cancel()
	stage := u.stage
	u.stage = nil
	u.mu.Unlock()
	u.downloads.Wait()
	if stage != nil {
		_ = stage.Close()
	}
}
