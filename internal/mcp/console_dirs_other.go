//go:build !windows

package mcp

import (
	"os"

	"lanremote/internal/transfer"
)

func platformUserDownloadsDir() (string, error) {
	return transfer.Downloads()
}

func platformUserHomeDir() (string, error) {
	return os.UserHomeDir()
}
