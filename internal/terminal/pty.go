package terminal

import (
	"errors"
	"os"
)

// ErrUnsupported indicates interactive PTY creation is not available on this platform.
var ErrUnsupported = errors.New("interactive remote terminal is not supported on this operating system")

// PTY represents a live interactive pseudo-terminal child shell.
type PTY interface {
	Read(p []byte) (int, error)
	Write(p []byte) (int, error)
	Resize(cols, rows uint16) error
	Wait() (int, error)
	Close() error
	Shell() string
}

// StartOptions configures an interactive shell session.
type StartOptions struct {
	Cols uint16
	Rows uint16
	Dir  string
}

func normalizeStartOptions(opts StartOptions) StartOptions {
	cols, rows := ClampSize(int(opts.Cols), int(opts.Rows))
	opts.Cols = cols
	opts.Rows = rows
	if opts.Dir != "" {
		if info, err := os.Stat(opts.Dir); err != nil || !info.IsDir() {
			opts.Dir = ""
		}
	}
	if opts.Dir == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if info, err := os.Stat(home); err == nil && info.IsDir() {
				opts.Dir = home
			}
		}
	}
	return opts
}
