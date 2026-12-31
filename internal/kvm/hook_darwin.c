//go:build darwin && cgo

#include <ApplicationServices/ApplicationServices.h>
#include <CoreGraphics/CoreGraphics.h>
#include <CoreFoundation/CoreFoundation.h>
#include <math.h>
#include <pthread.h>
#include <stdatomic.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdlib.h>
#include <unistd.h>

#include "hook_darwin.h"
#include "_cgo_export.h"

struct LinzhuoKVMTapState {
	pthread_mutex_t mu;
	CFMachPortRef tap;
	CFRunLoopSourceRef source;
	CFRunLoopRef runLoop;
	_Atomic int stopped;
	uint64_t handleID;
	pid_t selfPID;
};

int linzhuoKVMAXIsTrusted(void) {
	return AXIsProcessTrusted() ? 1 : 0;
}

uint64_t linzhuoKVMCurrentModifierFlags(void) {
	return (uint64_t)CGEventSourceFlagsState(kCGEventSourceStateCombinedSessionState);
}

void linzhuoKVMEnterRemote(double anchorX, double anchorY) {
	CGWarpMouseCursorPosition(CGPointMake(anchorX, anchorY));
	CGAssociateMouseAndMouseCursorPosition(false);
}

void linzhuoKVMLeaveRemote(void) {
	CGAssociateMouseAndMouseCursorPosition(true);
}

void linzhuoKVMWarpAndRelease(double x, double y) {
	CGWarpMouseCursorPosition(CGPointMake(x, y));
	CGAssociateMouseAndMouseCursorPosition(true);
}

static CGEventRef linzhuoKVMEventTapCallback(
	CGEventTapProxy proxy,
	CGEventType type,
	CGEventRef event,
	void *userInfo
) {
	(void)proxy;
	LinzhuoKVMTapState *st = (LinzhuoKVMTapState *)userInfo;
	if (!st) {
		return event;
	}

	if (type == kCGEventTapDisabledByTimeout || type == kCGEventTapDisabledByUserInput) {
		if (!atomic_load(&st->stopped) && st->tap != NULL) {
			CGEventTapEnable(st->tap, true);
		}
		return event;
	}

	if (atomic_load(&st->stopped) || !event) {
		return event;
	}

	// Never feed back synthetic events injected by our own process (e.g. when
	// receiving remote input via internal/input).
	int64_t srcPID = CGEventGetIntegerValueField(event, kCGEventSourceUnixProcessID);
	if (srcPID != 0 && (pid_t)srcPID == st->selfPID) {
		return event;
	}

	int32_t kind = 0;
	int64_t a = 0, b = 0, c = 0, d = 0, e = 0;

	switch (type) {
	case kCGEventMouseMoved:
	case kCGEventLeftMouseDragged:
	case kCGEventRightMouseDragged:
	case kCGEventOtherMouseDragged: {
		CGPoint loc = CGEventGetLocation(event);
		kind = LINZHUO_KVM_EV_MOUSE_MOVE;
		a = (int64_t)floor(loc.x);
		b = (int64_t)floor(loc.y);
		c = CGEventGetIntegerValueField(event, kCGMouseEventDeltaX);
		d = CGEventGetIntegerValueField(event, kCGMouseEventDeltaY);
		break;
	}
	case kCGEventLeftMouseDown:
		kind = LINZHUO_KVM_EV_MOUSE_DOWN;
		a = 0;
		break;
	case kCGEventLeftMouseUp:
		kind = LINZHUO_KVM_EV_MOUSE_UP;
		a = 0;
		break;
	case kCGEventRightMouseDown:
		kind = LINZHUO_KVM_EV_MOUSE_DOWN;
		a = 1;
		break;
	case kCGEventRightMouseUp:
		kind = LINZHUO_KVM_EV_MOUSE_UP;
		a = 1;
		break;
	case kCGEventOtherMouseDown:
		kind = LINZHUO_KVM_EV_MOUSE_DOWN;
		a = CGEventGetIntegerValueField(event, kCGMouseEventButtonNumber);
		break;
	case kCGEventOtherMouseUp:
		kind = LINZHUO_KVM_EV_MOUSE_UP;
		a = CGEventGetIntegerValueField(event, kCGMouseEventButtonNumber);
		break;
	case kCGEventScrollWheel:
		kind = LINZHUO_KVM_EV_SCROLL;
		a = CGEventGetIntegerValueField(event, kCGScrollWheelEventPointDeltaAxis2);
		b = CGEventGetIntegerValueField(event, kCGScrollWheelEventPointDeltaAxis1);
		c = CGEventGetIntegerValueField(event, kCGScrollWheelEventDeltaAxis2);
		d = CGEventGetIntegerValueField(event, kCGScrollWheelEventDeltaAxis1);
		e = CGEventGetIntegerValueField(event, kCGScrollWheelEventIsContinuous);
		break;
	case kCGEventKeyDown:
		kind = LINZHUO_KVM_EV_KEY_DOWN;
		a = CGEventGetIntegerValueField(event, kCGKeyboardEventKeycode);
		b = (int64_t)(uint64_t)CGEventGetFlags(event);
		break;
	case kCGEventKeyUp:
		kind = LINZHUO_KVM_EV_KEY_UP;
		a = CGEventGetIntegerValueField(event, kCGKeyboardEventKeycode);
		b = (int64_t)(uint64_t)CGEventGetFlags(event);
		break;
	case kCGEventFlagsChanged:
		kind = LINZHUO_KVM_EV_FLAGS_CHANGED;
		a = CGEventGetIntegerValueField(event, kCGKeyboardEventKeycode);
		b = (int64_t)(uint64_t)CGEventGetFlags(event);
		break;
	default:
		return event;
	}

	if (linzhuoKVMGoHandleEvent(st->handleID, kind, a, b, c, d, e) != 0) {
		return NULL;
	}
	return event;
}

LinzhuoKVMTapState *linzhuoKVMTapCreate(uint64_t handleID) {
	LinzhuoKVMTapState *st = (LinzhuoKVMTapState *)calloc(1, sizeof(LinzhuoKVMTapState));
	if (!st) {
		return NULL;
	}
	if (pthread_mutex_init(&st->mu, NULL) != 0) {
		free(st);
		return NULL;
	}
	atomic_init(&st->stopped, 0);
	st->handleID = handleID;
	st->selfPID = getpid();

	CGEventMask mask =
		CGEventMaskBit(kCGEventMouseMoved) |
		CGEventMaskBit(kCGEventLeftMouseDragged) |
		CGEventMaskBit(kCGEventRightMouseDragged) |
		CGEventMaskBit(kCGEventOtherMouseDragged) |
		CGEventMaskBit(kCGEventLeftMouseDown) |
		CGEventMaskBit(kCGEventLeftMouseUp) |
		CGEventMaskBit(kCGEventRightMouseDown) |
		CGEventMaskBit(kCGEventRightMouseUp) |
		CGEventMaskBit(kCGEventOtherMouseDown) |
		CGEventMaskBit(kCGEventOtherMouseUp) |
		CGEventMaskBit(kCGEventScrollWheel) |
		CGEventMaskBit(kCGEventKeyDown) |
		CGEventMaskBit(kCGEventKeyUp) |
		CGEventMaskBit(kCGEventFlagsChanged);

	CFMachPortRef tap = CGEventTapCreate(
		kCGSessionEventTap,
		kCGHeadInsertEventTap,
		kCGEventTapOptionDefault,
		mask,
		linzhuoKVMEventTapCallback,
		(void *)st
	);
	if (!tap) {
		pthread_mutex_destroy(&st->mu);
		free(st);
		return NULL;
	}

	CFRunLoopSourceRef source = CFMachPortCreateRunLoopSource(kCFAllocatorDefault, tap, 0);
	if (!source) {
		CGEventTapEnable(tap, false);
		CFMachPortInvalidate(tap);
		CFRelease(tap);
		pthread_mutex_destroy(&st->mu);
		free(st);
		return NULL;
	}

	CFRunLoopRef rl = CFRunLoopGetCurrent();
	CFRetain(rl);

	st->tap = tap;
	st->source = source;
	st->runLoop = rl;

	CFRunLoopAddSource(rl, source, kCFRunLoopCommonModes);
	CGEventTapEnable(tap, true);
	return st;
}

void linzhuoKVMTapRun(LinzhuoKVMTapState *st) {
	if (!st) {
		return;
	}

	while (!atomic_load(&st->stopped)) {
		CFRunLoopRunInMode(kCFRunLoopDefaultMode, 0.25, false);
	}

	// Always restore cursor association before tearing down the tap.
	CGAssociateMouseAndMouseCursorPosition(true);

	pthread_mutex_lock(&st->mu);
	atomic_store(&st->stopped, 1);
	CFMachPortRef tap = st->tap;
	CFRunLoopSourceRef source = st->source;
	CFRunLoopRef rl = st->runLoop;
	st->tap = NULL;
	st->source = NULL;
	st->runLoop = NULL;
	pthread_mutex_unlock(&st->mu);

	if (tap) {
		CGEventTapEnable(tap, false);
	}
	if (rl && source) {
		CFRunLoopRemoveSource(rl, source, kCFRunLoopCommonModes);
	}
	if (source) {
		CFRelease(source);
	}
	if (tap) {
		CFMachPortInvalidate(tap);
		CFRelease(tap);
	}
	if (rl) {
		CFRelease(rl);
	}
}

void linzhuoKVMTapStop(LinzhuoKVMTapState *st) {
	if (!st) {
		return;
	}
	atomic_store(&st->stopped, 1);
	CGAssociateMouseAndMouseCursorPosition(true);

	pthread_mutex_lock(&st->mu);
	CFMachPortRef tap = st->tap;
	CFRunLoopRef rl = st->runLoop;
	if (tap) {
		CFRetain(tap);
	}
	if (rl) {
		CFRetain(rl);
	}
	pthread_mutex_unlock(&st->mu);

	if (tap) {
		CGEventTapEnable(tap, false);
		CFRelease(tap);
	}
	if (rl) {
		CFRunLoopStop(rl);
		CFRunLoopWakeUp(rl);
		CFRelease(rl);
	}
}

void linzhuoKVMTapDestroy(LinzhuoKVMTapState *st) {
	if (!st) {
		return;
	}
	pthread_mutex_destroy(&st->mu);
	free(st);
}
