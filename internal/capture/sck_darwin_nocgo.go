//go:build darwin && !cgo

package capture

import (
	"context"
	"errors"
	"os"
)

func sckVideoSupported() bool         { return false }
func DarwinCurtainCaptureReady() bool { return false }
func cgdsVideoSupported() bool        { return false }
func preferCGDisplayStream() bool     { return false }
func sckAudioSupported() bool         { return false }

type sckAudioStream struct {
	reader *os.File
}

func openSCKAudio() (*sckAudioStream, error) {
	return nil, errors.New("ScreenCaptureKit audio requires CGO-enabled macOS build")
}

func (*sckAudioStream) Close() {}

func streamSCKVideo(context.Context, Config, encoderSettings, func([]byte) error) (bool, error) {
	return false, errors.New("ScreenCaptureKit video requires CGO-enabled macOS build")
}

func streamCGDSVideo(context.Context, Config, encoderSettings, func([]byte) error) (bool, error) {
	return false, errors.New("CGDisplayStream video requires CGO-enabled macOS build")
}
