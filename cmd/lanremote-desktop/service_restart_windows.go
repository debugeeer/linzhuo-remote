//go:build windows

package main

import (
	"errors"
	"fmt"
	"log"
	"os"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

type serviceControl interface {
	Config() (mgr.Config, error)
	Query() (svc.Status, error)
	Control(svc.Cmd) (svc.Status, error)
	Start(...string) error
}

func startServiceAndWait(s serviceControl, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for attempt := 1; ; attempt++ {
		err := s.Start()
		if err == nil || errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
			err = waitServiceState(s, svc.Running, time.Until(deadline))
		}
		if err == nil {
			return nil
		}
		// A recently stopped process may still be releasing its executable
		// or the SCM database. Do not retry permission or policy failures.
		transient := errors.Is(err, windows.ERROR_SHARING_VIOLATION) ||
			errors.Is(err, windows.ERROR_SERVICE_DATABASE_LOCKED) ||
			errors.Is(err, windows.ERROR_SERVICE_CANNOT_ACCEPT_CTRL) ||
			errors.Is(err, windows.ERROR_SERVICE_REQUEST_TIMEOUT) ||
			errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE)
		delay := time.Duration(attempt) * 500 * time.Millisecond
		if !transient || attempt >= 3 || time.Until(deadline) <= delay {
			return err
		}
		time.Sleep(delay)
	}
}

func checkAutomaticService(s serviceControl) error {
	cfg, err := s.Config()
	if err != nil {
		return fmt.Errorf("读取无人值守服务配置失败：%w", err)
	}
	if cfg.StartType != mgr.StartAutomatic {
		return errors.New("无人值守服务未设为自动启动，已保留系统设置")
	}
	return nil
}

func restoreAutomaticService(s serviceControl) error {
	if err := checkAutomaticService(s); err != nil {
		return err
	}
	if err := startServiceAndWait(s, 10*time.Second); err != nil {
		return fmt.Errorf("恢复无人值守服务失败：%w", err)
	}
	return nil
}

// An old updater can leave an automatic service in STOPPED with a nonzero
// exit code. Use only the caller's existing rights. Never elevate on launch.
func retryFailedServiceAtLaunch() error {
	scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return err
	}
	defer windows.CloseServiceHandle(scm)
	name, err := windows.UTF16PtrFromString(linzhuoServiceName)
	if err != nil {
		return err
	}
	h, err := windows.OpenService(scm, name, windows.SERVICE_QUERY_STATUS|windows.SERVICE_QUERY_CONFIG|windows.SERVICE_START)
	if err != nil {
		return err
	}
	s := &mgr.Service{Name: linzhuoServiceName, Handle: h}
	defer s.Close()
	return retryFailedService(s)
}

func retryFailedService(s serviceControl) error {
	st, err := s.Query()
	if err != nil || st.State != svc.Stopped || st.Win32ExitCode == 0 {
		return err
	}
	return restoreAutomaticService(s)
}

// Keep the original service handle throughout the update. Never recreate
// a removed service, or restart one another process had already stopped.
func replaceRunningService(s serviceControl, replace func() error) error {
	if err := checkAutomaticService(s); err != nil {
		return err
	}
	st, err := s.Query()
	if err != nil {
		return fmt.Errorf("读取无人值守服务状态失败：%w", err)
	}
	if st.State != svc.Running {
		return fmt.Errorf("无人值守服务不在运行中（状态 %d），已取消升级", st.State)
	}
	if _, err := s.Control(svc.Stop); err != nil {
		return fmt.Errorf("停止无人值守服务失败：%w", err)
	}
	if err := waitServiceState(s, svc.Stopped, 10*time.Second); err != nil {
		return fmt.Errorf("等待无人值守服务停止失败：%w", err)
	}

	// Even if the installer fails, the old binary may still be usable.
	installErr := replace()
	return errors.Join(installErr, restoreAutomaticService(s))
}

// Explicit interactive setup, after UAC. No new service, owner registration,
// driver, network changes or caller-selected source/destination are accepted.
func refreshInstalledService() (result error) {
	closeLog := initServiceLog("linzhuo.log")
	defer closeLog()
	defer func() {
		if result != nil {
			log.Printf("[service-update] 安装包同步服务失败: %v", result)
		}
	}()
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(linzhuoServiceName)
	if err != nil {
		return err
	}
	defer s.Close()
	return refreshAutomaticService(s, func() error {
		return copyFileAtomic(exe, serviceBinaryPath())
	})
}

// The old service agent and virus scanners can still hold the executable
// briefly after SCM reports STOPPED. Keep the existing service stopped only
// through a bounded retry, then restore it even if all attempts failed.
func retryServiceReplacement(replace func() error) error {
	for attempt := 1; ; attempt++ {
		err := replace()
		if attempt >= 15 || !(errors.Is(err, windows.ERROR_SHARING_VIOLATION) ||
			errors.Is(err, windows.ERROR_LOCK_VIOLATION) ||
			errors.Is(err, windows.ERROR_USER_MAPPED_FILE)) {
			return err
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func refreshAutomaticService(s serviceControl, replace func() error) error {
	if err := checkAutomaticService(s); err != nil {
		return err
	}
	st, err := s.Query()
	if err != nil {
		return err
	}
	if st.State == svc.Stopped {
		// Preserve a clean manual stop. A failed start should recover on
		// upgrade, even if the old version could not run its own updater.
		err = retryServiceReplacement(replace)
		if st.Win32ExitCode != 0 {
			err = errors.Join(err, restoreAutomaticService(s))
		}
		return err
	}
	return replaceRunningService(s, func() error { return retryServiceReplacement(replace) })
}
