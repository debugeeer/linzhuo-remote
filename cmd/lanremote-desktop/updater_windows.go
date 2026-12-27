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

	webview "github.com/jchv/go-webview2"

	"lanremote/internal/host"
	"lanremote/internal/update"
)

const downloadPageURL = "https://lz.zj-ai.cn/"

type desktopUpdater struct {
	ctx            context.Context
	cancel         context.CancelFunc
	client         *update.Client
	host           *host.Desktop
	window         webview.WebView
	base           string
	key            string
	mu             sync.Mutex
	downloads      sync.WaitGroup
	status         host.UpdateStatus
	release        *update.Release
	stage          *update.Stage
	autoInstall    bool
	prepareID      string
	prepared       chan bool
	resuming       bool
	installedCheck time.Time
	installed      string
}

func bindUpdate(ctx context.Context, window webview.WebView, launchURL string, desktopHost *host.Desktop) (func(), *desktopUpdater, error) {
	base, key, ok := strings.Cut(launchURL, "#desktop=")
	if !ok || key == "" {
		return nil, nil, errors.New("无法初始化邻桌更新")
	}
	ctx, cancel := context.WithCancel(ctx)
	channel := update.LoadChannel()
	updater := &desktopUpdater{
		ctx: ctx, cancel: cancel, host: desktopHost, window: window,
		base:   strings.TrimSuffix(base, "/"),
		key:    key,
		status: host.UpdateStatus{State: "unconfigured", Channel: channel, CurrentVersion: update.BuildVersion},
	}
	if client, err := update.NewClientForChannel(channel); err == nil {
		updater.client = client
		updater.status = host.UpdateStatus{State: "idle", Channel: client.Channel(), CurrentVersion: client.Version()}
	}
	if err := window.Bind("linzhuoPrepared", updater.acknowledgeRestart); err != nil {
		cancel()
		return nil, nil, err
	}
	if err := window.Bind("linzhuoUpdate", updater.action); err != nil {
		cancel()
		return nil, nil, err
	}
	if updater.client != nil {
		go updater.schedule()
	}
	return updater.close, updater, nil
}

// UpdateStatus implements host.UpdateController.
func (u *desktopUpdater) UpdateStatus() host.UpdateStatus {
	u.mu.Lock()
	st := u.status
	st.AutoInstall = u.autoInstall
	u.mu.Unlock()
	st.DesktopVersion = st.CurrentVersion
	if u.host != nil {
		st.ServiceInstalled, st.ServiceVersion = u.host.LocalServiceVersion()
	}
	return st
}

// TriggerRemoteUpdate implements host.UpdateController, allowing another
// trusted LAN Linzhuo device to ask this PC to check, download, verify, and
// (when install is true) silently install an officially signed update and
// auto-restart even while a remote session is active.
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
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.ctx.Err() != nil {
		return host.UpdateStatus{}, errors.New("邻桌正在关闭")
	}
	switch action {
	case "status":
		if time.Since(u.installedCheck) > 10*time.Second {
			_, u.installed = newerDesktop()
			u.installedCheck = time.Now()
		}
	case "reopen-installed":
		if u.status.State == "installing" || u.installed == "" {
			return u.status, errors.New("请刷新版本后重试")
		}
		_, ver := newerDesktop()
		if ver == "" || ver != u.installed {
			return u.status, errors.New("已安装版本已变化，请重试")
		}
		switch u.status.State {
		case "checking", "connecting", "downloading", "verifying":
			return u.status, errors.New("请等待当前操作结束")
		}
		u.status.State = "installing"
		go u.handoff(0, ver)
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
		if err := exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", downloadPageURL).Start(); err != nil {
			return u.status, fmt.Errorf("无法打开下载页面：%w", err)
		}
	default:
		return host.UpdateStatus{}, errors.New("更新操作无效")
	}
	st := u.status
	st.InstalledVersion = u.installed
	st.AutoInstall = u.autoInstall
	return st, nil
}

func (u *desktopUpdater) startDownloadLocked(release *update.Release) {
	if release == nil || u.client == nil {
		return
	}
	client := u.client
	u.status.State, u.status.Message = "connecting", ""
	u.status.ReceivedBytes, u.status.TotalBytes = 0, release.Size()
	u.downloads.Add(1)
	go u.download(client, release)
}

func (u *desktopUpdater) schedule() {
	// Even an offline LAN should reach the app without waiting for the release server.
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
	if u.host != nil {
		go func(ch string) {
			reqCtx, cancel := context.WithTimeout(u.ctx, 5*time.Second)
			defer cancel()
			if err := u.host.SyncLocalServiceChannel(reqCtx, ch); err != nil {
				log.Printf("[update] 同步本地无人值守服务通道失败: %v", err)
			}
		}(channel)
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
	// Automatically download and verify the signed installer in the background
	// so it is immediately ready for one-click or synchronized silent installation.
	u.startDownloadLocked(release)
}

func (u *desktopUpdater) download(client *update.Client, release *update.Release) {
	defer u.downloads.Done()
	stage, err := client.Stage(u.ctx, release, func(progress update.DownloadProgress) {
		u.mu.Lock()
		defer u.mu.Unlock()
		if u.client != client {
			return
		}
		u.status.State = string(progress.Phase)
		u.status.ReceivedBytes, u.status.TotalBytes = progress.Received, progress.Total
	})
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.ctx.Err() != nil || u.client != client {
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
		log.Printf("[update] 新版 v%s 已下载校验完成，即将静默安装并自动重启", u.status.Version)
		go u.restart(250 * time.Millisecond)
		return
	}
	u.status.State = "ready"
}

func (u *desktopUpdater) restart(grace time.Duration) { u.handoff(grace, "") }

func (u *desktopUpdater) handoff(grace time.Duration, installed string) {
	if grace > 0 {
		select {
		case <-u.ctx.Done():
			return
		case <-time.After(grace):
		}
	}
	u.mu.Lock()
	if u.ctx.Err() != nil || (installed == "" && u.stage == nil) {
		u.mu.Unlock()
		return
	}
	ver := u.status.Version
	if installed != "" {
		ver = installed
	}
	u.mu.Unlock()
	ready := u.prepareRestart()
	u.mu.Lock()
	if u.ctx.Err() != nil {
		u.mu.Unlock()
		return
	}
	var err error
	switch {
	case !ready:
		err = errors.New("未收到会话保存确认，已取消重启，请稍后重试")
	case installed != "":
		err = launchReplacement(installed)
	case u.stage == nil:
		err = errors.New("更新包已失效，请重新检查")
	default:
		err = u.stage.Start()
	}
	if err != nil {
		u.autoInstall, u.status.AutoInstall = false, false
		u.status.State, u.status.Message = "error", err.Error()
		if u.stage != nil {
			u.status.State, u.status.CanReveal = "ready", true
		}
		u.installedCheck = time.Time{}
		u.mu.Unlock()
		return
	}
	if installed == "" {
		u.stage = nil
	}
	u.mu.Unlock()
	log.Printf("[update] 已交接 v%s，等待新版启动核验", ver)
	if u.host != nil {
		u.host.NotifyUpdating(ver)
	}
	select {
	case <-u.ctx.Done():
		return
	case <-time.After(200 * time.Millisecond):
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.ctx.Err() == nil {
		u.window.Dispatch(func() { quitApp(uintptr(u.window.Window())) })
	}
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
