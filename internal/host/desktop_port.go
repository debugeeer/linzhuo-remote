package host

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func desktopPreferencePath(name string) (string, error) {
	dir, err := userConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "Linzhuo", name), nil
}

func loadDesktopPort() uint16 {
	path, err := desktopPreferencePath("listen-port")
	if err != nil {
		return DefaultPort
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return DefaultPort
	}
	port, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 16)
	if err != nil || port == 0 {
		return DefaultPort
	}
	return uint16(port)
}

func saveDesktopPort(port uint16) error {
	return saveDesktopPreference("listen-port", strconv.Itoa(int(port))+"\n")
}

func saveDesktopPreference(name, value string) error {
	path, err := desktopPreferencePath(name)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+name+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(value)
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return renamePreferenceFile(tmp.Name(), path)
}

func loadShareOnLaunch() bool {
	path, err := desktopPreferencePath("share-on-launch")
	if err != nil {
		return false
	}
	data, err := os.ReadFile(path)
	return err == nil && strings.TrimSpace(string(data)) == "true"
}

func loadDarwinHostPaused() bool {
	path, err := desktopPreferencePath("darwin-host-paused")
	if err != nil {
		return false
	}
	data, err := os.ReadFile(path)
	return err == nil && strings.TrimSpace(string(data)) == "true"
}

func saveDarwinHostPaused(paused bool) {
	_ = saveDesktopPreference("darwin-host-paused", strconv.FormatBool(paused)+"\n")
}

func loadWindowsHostPaused() bool {
	path, err := desktopPreferencePath("windows-host-paused")
	if err != nil {
		return false
	}
	data, err := os.ReadFile(path)
	return err == nil && strings.TrimSpace(string(data)) == "true"
}

func saveWindowsHostPaused(paused bool) error {
	return saveDesktopPreference("windows-host-paused", strconv.FormatBool(paused)+"\n")
}
