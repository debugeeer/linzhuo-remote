//go:build darwin && cgo

package host

import (
	"context"
	"errors"

	"lanremote/internal/capture"
	"lanremote/internal/curtain"
)

func curtainSupported() bool {
	return canLockOnDisconnect() && curtain.Supported()
}

func prepareCurtain(service bool, _ inputDevice) (curtainPlatform, error) {
	if service || !curtainSupported() {
		return curtainPlatform{}, errors.New("现场遮挡需要单屏、允许输入监控及可锁定的本机桌面")
	}
	valid, lock, err := bindMacLockConsole()
	if err != nil {
		return curtainPlatform{}, err
	}
	stream := capture.ActiveSCKCurtainTarget()
	if stream == nil {
		return curtainPlatform{}, errors.New("当前采集方式无法排除现场遮挡窗口")
	}
	return curtainPlatform{
		valid: func() bool { return valid() && stream.Valid() },
		lock:  lock,
		run: func(ctx context.Context, source string, ready func(int), interrupt func(string)) error {
			return curtain.Run(ctx, source, stream.ExcludeCurtain, ready, interrupt)
		},
	}, nil
}
