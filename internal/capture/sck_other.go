//go:build !darwin

package capture

import (
	"context"
	"errors"
)

func sckVideoSupported() bool         { return false }
func DarwinCurtainCaptureReady() bool { return false }
func cgdsVideoSupported() bool        { return false }
func preferCGDisplayStream() bool     { return false }

func streamSCKVideo(context.Context, Config, encoderSettings, func([]byte) error) (bool, error) {
	return false, errors.New("ScreenCaptureKit is only available on macOS")
}

func streamCGDSVideo(context.Context, Config, encoderSettings, func([]byte) error) (bool, error) {
	return false, errors.New("CGDisplayStream is only available on macOS")
}
