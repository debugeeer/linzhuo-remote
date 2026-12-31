#ifndef LINZHUO_KVM_HOOK_DARWIN_H
#define LINZHUO_KVM_HOOK_DARWIN_H

#include <stdint.h>

typedef struct LinzhuoKVMTapState LinzhuoKVMTapState;

enum {
	LINZHUO_KVM_EV_MOUSE_MOVE    = 1,
	LINZHUO_KVM_EV_MOUSE_DOWN    = 2,
	LINZHUO_KVM_EV_MOUSE_UP      = 3,
	LINZHUO_KVM_EV_SCROLL        = 4,
	LINZHUO_KVM_EV_KEY_DOWN      = 5,
	LINZHUO_KVM_EV_KEY_UP        = 6,
	LINZHUO_KVM_EV_FLAGS_CHANGED = 7
};

int linzhuoKVMAXIsTrusted(void);
uint64_t linzhuoKVMCurrentModifierFlags(void);

LinzhuoKVMTapState *linzhuoKVMTapCreate(uint64_t handleID);
void linzhuoKVMTapRun(LinzhuoKVMTapState *st);
void linzhuoKVMTapStop(LinzhuoKVMTapState *st);
void linzhuoKVMTapDestroy(LinzhuoKVMTapState *st);

void linzhuoKVMEnterRemote(double anchorX, double anchorY);
void linzhuoKVMLeaveRemote(void);
void linzhuoKVMWarpAndRelease(double x, double y);

#endif
