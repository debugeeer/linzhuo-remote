package host

import (
	"golang.org/x/sys/windows"

	"lanremote/internal/capture"
	"lanremote/internal/curtain"
)

func curtainSupported() bool { return curtain.Supported() && canLockOnDisconnect() }

func (target lockConsole) unlocked(service bool) bool {
	now, err := currentLockConsole(service)
	if err != nil || target != now {
		return false
	}
	info, ok := readSessionInfo(target.id)
	return ok && info.allowsApproval(windows.WTSGetActiveConsoleSessionId(), target.user, now.user, capture.ActiveInputDesktop())
}

func prepareCurtain(service bool, _ inputDevice) (curtainPlatform, error) {
	target, err := currentLockConsole(service)
	if err != nil {
		return curtainPlatform{}, err
	}
	return curtainPlatform{
		valid: func() bool { return target.unlocked(service) },
		lock:  target.locker(service),
		run:   curtain.Run,
	}, nil
}
