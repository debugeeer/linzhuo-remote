//go:build windows

package host

import (
	"errors"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"

	"lanremote/internal/diag"
)

// Overridden only in Windows unit tests to test console vs fallback resolution.
var (
	activeConsoleRoamingDirFunc = activeConsoleUserRoamingAppData
	programDataDirFunc          = windowsProgramDataDir
)

func overrideWindowsServiceHubTrustDirs(consoleFn func() (string, error), programDataFn func() string) (restore func(), supported bool) {
	prevConsole := activeConsoleRoamingDirFunc
	prevPD := programDataDirFunc
	activeConsoleRoamingDirFunc = consoleFn
	programDataDirFunc = programDataFn
	return func() {
		activeConsoleRoamingDirFunc = prevConsole
		programDataDirFunc = prevPD
	}, true
}

func activeConsoleUserRoamingAppData() (string, error) {
	sid := windows.WTSGetActiveConsoleSessionId()
	if sid == 0 || sid == ^uint32(0) {
		return "", errors.New("no active interactive console session")
	}
	var tok windows.Token
	if err := windows.WTSQueryUserToken(sid, &tok); err != nil {
		return "", err
	}
	defer tok.Close()
	dir, err := tok.KnownFolderPath(windows.FOLDERID_RoamingAppData, 0)
	if err != nil {
		return "", err
	}
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "", errors.New("empty roaming AppData path for active console user")
	}
	return dir, nil
}

func windowsProgramDataDir() string {
	if pd, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0); err == nil && strings.TrimSpace(pd) != "" {
		return filepath.Join(strings.TrimSpace(pd), "Linzhuo")
	}
	return diag.ServiceDataDir()
}

func platformHubTrustPaths(serviceMode bool) (writePath string, cleanupPaths []string, err error) {
	if !serviceMode {
		dir, dirErr := userConfigDir()
		if dirErr != nil || strings.TrimSpace(dir) == "" {
			return "", nil, errors.New("无法定位当前用户的 Roaming AppData 目录")
		}
		p := filepath.Join(strings.TrimSpace(dir), "Linzhuo", hubTrustFileName)
		return p, []string{p}, nil
	}

	pdDir := strings.TrimSpace(programDataDirFunc())
	pdPath := ""
	if pdDir != "" {
		pdPath = filepath.Join(pdDir, hubTrustFileName)
	}

	if roamingDir, consoleErr := activeConsoleRoamingDirFunc(); consoleErr == nil && strings.TrimSpace(roamingDir) != "" {
		userPath := filepath.Join(strings.TrimSpace(roamingDir), "Linzhuo", hubTrustFileName)
		paths := []string{userPath}
		if pdPath != "" && !strings.EqualFold(pdPath, userPath) {
			paths = append(paths, pdPath)
		}
		return userPath, paths, nil
	}

	// Graceful fallback when no interactive console user is signed in.
	if pdPath != "" {
		return pdPath, []string{pdPath}, nil
	}
	return "", nil, errors.New("无法定位无人值守服务的 AI 枢纽配置目录")
}
