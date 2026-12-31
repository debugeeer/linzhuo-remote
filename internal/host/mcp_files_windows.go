//go:build windows

package host

import (
	"errors"
	"os"
	"strings"

	"golang.org/x/sys/windows"

	"lanremote/internal/capture"
	"lanremote/internal/transfer"
)

func activeConsoleUserKnownFolder(folderID *windows.KNOWNFOLDERID) (string, error) {
	sid := windows.WTSGetActiveConsoleSessionId()
	if sid == 0 || sid == ^uint32(0) {
		return "", errors.New("no active interactive console session")
	}
	var tok windows.Token
	if err := windows.WTSQueryUserToken(sid, &tok); err != nil {
		return "", err
	}
	defer tok.Close()
	dir, err := tok.KnownFolderPath(folderID, windows.KF_FLAG_DONT_VERIFY)
	if err != nil {
		return "", err
	}
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "", errors.New("empty known folder path")
	}
	return dir, nil
}

func platformMCPDownloadsDir(serviceMode bool) (string, error) {
	if serviceMode || capture.IsRunningAsSystem() {
		if dir, err := activeConsoleUserKnownFolder(windows.FOLDERID_Downloads); err == nil && dir != "" {
			return dir, nil
		}
	}
	return transfer.Downloads()
}

func platformMCPHomeDir(serviceMode bool) (string, error) {
	if serviceMode || capture.IsRunningAsSystem() {
		if dir, err := activeConsoleUserKnownFolder(windows.FOLDERID_Profile); err == nil && dir != "" {
			return dir, nil
		}
	}
	return os.UserHomeDir()
}
