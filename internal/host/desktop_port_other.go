//go:build !windows

package host

import "os"

func userConfigDir() (string, error) {
	return os.UserConfigDir()
}

func renamePreferenceFile(src, dst string) error {
	return os.Rename(src, dst)
}
