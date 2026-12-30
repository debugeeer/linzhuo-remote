//go:build !windows

package host

import (
	"os"

	"lanremote/internal/transfer"
)

func platformMCPDownloadsDir(_ bool) (string, error) {
	return transfer.Downloads()
}

func platformMCPHomeDir(_ bool) (string, error) {
	return os.UserHomeDir()
}
