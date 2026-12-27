//go:build !windows

package capture

import (
	"context"
	"io"
	"os/exec"
)

func configureFFmpegProcess(_ *exec.Cmd) {}

func attachFFmpegProcess(_ *exec.Cmd) {}

func BoostAppPriority() {}

func IsRunningAsSystem() bool { return false }

func ActiveInputDesktop() string { return "" }

func beginLowLatencyTimer() func() { return func() {} }

type videoProcessKey struct{}

// WithVideoProcess ties the lifetime of the actual video encoder to the
// originating desktop. Audio encoders and unrelated hosts do not share it.
func WithVideoProcess(ctx context.Context, bind func(int) func()) context.Context {
	return context.WithValue(ctx, videoProcessKey{}, bind)
}

func startFFmpegProcess(ctx context.Context, bin string, args []string, _ string, stderr io.Writer) (func() error, error) {
	cmd := ffmpegCommand(ctx, bin, args...)
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	if bind, ok := ctx.Value(videoProcessKey{}).(func(int) func()); ok {
		release := bind(cmd.Process.Pid)
		return func() error {
			defer release()
			return cmd.Wait()
		}, nil
	}
	return cmd.Wait, nil
}
