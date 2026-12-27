//go:build darwin && cgo

package host

/*
#cgo LDFLAGS: -framework CoreGraphics -framework CoreFoundation -framework Security
#include <CoreFoundation/CoreFoundation.h>
#include <CoreGraphics/CGSession.h>
#include <Security/AuthSession.h>
#include <dlfcn.h>
#include <pthread.h>
#include <stdint.h>
#include <unistd.h>

// macOS does not expose a public per-session lock command. Only offer this
// feature on systems with the native login framework and locking enabled.
// No shell commands, simulated shortcuts or changes to screen saver settings.
static pthread_once_t lz_login_once = PTHREAD_ONCE_INIT;
static int32_t (*lz_lock_now)(void);
static Boolean (*lz_lock_enabled)(void);

static void lz_load_login(void) {
    void *login = dlopen("/System/Library/PrivateFrameworks/login.framework/Versions/A/login", RTLD_LOCAL | RTLD_LAZY);
    if (!login) return;
    lz_lock_now = (int32_t (*)(void))dlsym(login, "SACLockScreenImmediate");
    lz_lock_enabled = (Boolean (*)(void))dlsym(login, "SACScreenLockEnabled");
}

static int lz_lock_capable(void) {
    if (getuid() == 0 || getuid() != geteuid()) return 0;
    pthread_once(&lz_login_once, lz_load_login);
    return lz_lock_now && lz_lock_enabled && lz_lock_enabled();
}

// Return -1 for an unknown/inactive login, 0 when unlocked, and 1 only
// for an affirmative lock marker from this process's console session.
static int lz_console_state(uint32_t *out) {
    SecuritySessionId session = 0;
    SessionAttributeBits attributes = 0;
    if (SessionGetInfo(callerSecuritySession, &session, &attributes) != 0 ||
        !session || !(attributes & sessionHasGraphicAccess) || (attributes & sessionIsRemote)) return -1;
    CFDictionaryRef dict = CGSessionCopyCurrentDictionary();
    if (!dict) return -1;
    int state = -1;
    CFNumberRef uid = (CFNumberRef)CFDictionaryGetValue(dict, kCGSessionUserIDKey);
    int64_t owner = -1;
    if (uid && CFGetTypeID(uid) == CFNumberGetTypeID() &&
        CFNumberGetValue(uid, kCFNumberSInt64Type, &owner) &&
        owner > 0 && owner == getuid() && owner == geteuid() &&
        CFDictionaryGetValue(dict, kCGSessionOnConsoleKey) == kCFBooleanTrue &&
        CFDictionaryGetValue(dict, kCGSessionLoginDoneKey) == kCFBooleanTrue) {
        CFTypeRef locked = CFDictionaryGetValue(dict, CFSTR("CGSSessionScreenIsLocked"));
        if (!locked || locked == kCFBooleanFalse) state = 0;
        if (locked == kCFBooleanTrue) state = 1;
        *out = session;
    }
    CFRelease(dict);
    return state;
}

static int lz_lock_console(uint32_t expected) {
    uint32_t actual = 0;
    if (!lz_lock_capable()) return 0;
    int state = lz_console_state(&actual);
    if (actual != expected || state < 0) return 0;
    return state == 1 || lz_lock_now() == 0;
}
*/
import "C"

import (
	"errors"
	"time"
)

func canLockOnDisconnect() bool {
	return C.lz_lock_capable() != 0
}

func bindMacLockConsole() (func() bool, func() error, error) {
	var expected C.uint32_t
	if !canLockOnDisconnect() || C.lz_console_state(&expected) != 0 {
		return nil, nil, errors.New("无法确认当前 Mac 登录用户、桌面或系统锁屏能力")
	}
	valid := func() bool {
		var now C.uint32_t
		return canLockOnDisconnect() && C.lz_console_state(&now) == 0 && now == expected
	}
	lock := func() error {
		if C.lz_lock_console(expected) == 0 {
			return errors.New("原登录会话已切换或系统拒绝锁屏")
		}
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			var current C.uint32_t
			state := C.lz_console_state(&current)
			if current != expected || state < 0 {
				break
			}
			if state == 1 {
				return nil
			}
			time.Sleep(75 * time.Millisecond)
		}
		return errors.New("macOS 未确认原桌面已锁定")
	}
	return valid, lock, nil
}

func bindDisconnectLock(service bool) (func() error, error) {
	if service {
		return nil, errors.New("Mac 锁屏仅支持普通用户的本地桌面")
	}
	_, lock, err := bindMacLockConsole()
	return lock, err
}
