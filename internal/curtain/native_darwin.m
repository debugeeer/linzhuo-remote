//go:build darwin && cgo

#import <AppKit/AppKit.h>
#import <CoreGraphics/CoreGraphics.h>
#import <IOKit/hid/IOHIDManager.h>
#import <IOKit/hid/IOHIDDevice.h>
#import <IOKit/hid/IOHIDKeys.h>
#import <IOKit/hid/IOHIDUsageTables.h>
#import <IOKit/hidsystem/IOHIDLib.h>
#include <stdatomic.h>
#include <stdbool.h>

static _Atomic uint32_t displayEpoch;

static void displayChanged(CGDirectDisplayID display, CGDisplayChangeSummaryFlags flags, void *ctx) {
    atomic_fetch_add(&displayEpoch, 1);
}

static CGDirectDisplayID singleDisplay(void) {
    CGDirectDisplayID displays[2];
    uint32_t count = 0;
    if (CGGetOnlineDisplayList(2, displays, &count) != kCGErrorSuccess || count != 1) return 0;
    CGDirectDisplayID d = displays[0];
    if (!d || d != CGMainDisplayID() || !CGDisplayIsActive(d) ||
        CGDisplayIsInMirrorSet(d) || CGDisplayIsAsleep(d)) return 0;
    return d;
}

int lzCoverSupported(void) {
    if (@available(macOS 13.0, *)) {
        // Only preflight. No remote operation should open a consent prompt.
        return IOHIDCheckAccess(kIOHIDRequestTypeListenEvent) == kIOHIDAccessTypeGranted &&
               CGPreflightScreenCaptureAccess() && singleDisplay() != 0;
    }
    return 0;
}

@interface LZExitButton : NSButton
@end
@implementation LZExitButton
- (BOOL)acceptsFirstMouse:(NSEvent *)event { return YES; }
@end

@interface LZLocalPanel : NSPanel
@end
@implementation LZLocalPanel
- (BOOL)canBecomeKeyWindow { return NO; }
- (BOOL)canBecomeMainWindow { return NO; }
@end

@interface LZLocalCover : NSObject {
@public
    _Atomic int _state;
    _Atomic bool _closed;
    _Atomic uint32_t _beat;
    uint32_t _display, _panelID, _buttonID;
@private
    IOHIDManagerRef _manager;
    CFSetRef _devices;
    LZLocalPanel *_cover, *_exit;
    NSTimer *_timer;
    NSRect _frame;
    uint32_t _epoch;
    BOOL _watching;
}
- (void)show:(NSString *)source;
- (void)close;
@end

// Only react to the fact of a device event. Do not inspect the element,
// key, coordinate or value. The remote CGEvent stream is not hardware HID.
static void activity(void *ctx, IOReturn result, void *sender, IOHIDValueRef unused) {
    LZLocalCover *owner = (__bridge LZLocalCover *)ctx;
    atomic_store(&owner->_state, -2);
}

static NSDictionary *usage(unsigned page, unsigned item) {
    return @{ @kIOHIDDeviceUsagePageKey: @(page), @kIOHIDDeviceUsageKey: @(item) };
}

static LZLocalPanel *newPanel(NSRect frame, NSInteger level) {
    LZLocalPanel *panel = [[LZLocalPanel alloc] initWithContentRect:frame
        styleMask:NSWindowStyleMaskBorderless | NSWindowStyleMaskNonactivatingPanel
        backing:NSBackingStoreBuffered defer:NO];
    panel.releasedWhenClosed = NO;
    panel.level = level;
    panel.hidesOnDeactivate = NO;
    panel.canHide = NO;
    panel.opaque = YES;
    panel.alphaValue = 1;
    panel.hasShadow = NO;
    panel.movable = NO;
    panel.animationBehavior = NSWindowAnimationBehaviorNone;
    panel.collectionBehavior = NSWindowCollectionBehaviorCanJoinAllSpaces |
        NSWindowCollectionBehaviorFullScreenAuxiliary | NSWindowCollectionBehaviorStationary |
        NSWindowCollectionBehaviorIgnoresCycle;
    panel.backgroundColor = [NSColor colorWithSRGBRed:0.043 green:0.075 blue:0.13 alpha:1];
    return panel;
}

static void label(NSView *parent, NSString *text, CGFloat y, CGFloat size, BOOL bold) {
    NSTextField *line = [NSTextField labelWithString:text];
    line.font = [NSFont systemFontOfSize:size weight:bold ? NSFontWeightSemibold : NSFontWeightRegular];
    line.textColor = bold ? NSColor.whiteColor :
        [NSColor colorWithSRGBRed:0.79 green:0.85 blue:0.94 alpha:1];
    line.alignment = NSTextAlignmentCenter;
    line.frame = NSMakeRect(12, y, NSWidth(parent.bounds)-24, size+10);
    [parent addSubview:line];
}

@implementation LZLocalCover

- (BOOL)startActivityGuard {
    if (IOHIDCheckAccess(kIOHIDRequestTypeListenEvent) != kIOHIDAccessTypeGranted) return NO;
    _manager = IOHIDManagerCreate(kCFAllocatorDefault, kIOHIDOptionsTypeNone);
    if (!_manager) return NO;
    NSArray *devices = @[usage(kHIDPage_GenericDesktop, kHIDUsage_GD_Keyboard),
        usage(kHIDPage_GenericDesktop, kHIDUsage_GD_Keypad),
        usage(kHIDPage_GenericDesktop, kHIDUsage_GD_Mouse),
        usage(kHIDPage_GenericDesktop, kHIDUsage_GD_Pointer),
        usage(0x0d, 0x05)]; // Digitizers / Touch Pad
    IOHIDManagerSetDeviceMatchingMultiple(_manager, (__bridge CFArrayRef)devices);
    IOHIDManagerRegisterInputValueCallback(_manager, activity, (__bridge void *)self);
    IOHIDManagerScheduleWithRunLoop(_manager, CFRunLoopGetMain(), kCFRunLoopCommonModes);
    // Shared only. Never take exclusive control of a device.
    if (IOHIDManagerOpen(_manager, kIOHIDOptionsTypeNone) != kIOReturnSuccess) return NO;
    _devices = IOHIDManagerCopyDevices(_manager);
    if (!_devices) return NO;
    BOOL keyboard = NO, pointer = NO;
    for (id item in (__bridge NSSet *)_devices) {
        IOHIDDeviceRef d = (__bridge IOHIDDeviceRef)item;
        keyboard |= IOHIDDeviceConformsTo(d, kHIDPage_GenericDesktop, kHIDUsage_GD_Keyboard);
        pointer |= IOHIDDeviceConformsTo(d, kHIDPage_GenericDesktop, kHIDUsage_GD_Mouse) ||
                   IOHIDDeviceConformsTo(d, kHIDPage_GenericDesktop, kHIDUsage_GD_Pointer) ||
                   IOHIDDeviceConformsTo(d, 0x0d, 0x05);
    }
    return keyboard && pointer;
}

- (void)stopRequested:(id)sender {
    atomic_store(&_state, -2);
}

- (void)environmentChanged:(NSNotification *)note {
    atomic_store(&_state, -3);
}

- (void)check {
    if (atomic_load(&_closed) || atomic_load(&_state) < 0) return;
    atomic_fetch_add(&_beat, 1);
    if (_epoch != atomic_load(&displayEpoch) || _display != singleDisplay() ||
        NSScreen.screens.count != 1 || !NSEqualRects(_frame, NSScreen.screens.firstObject.frame)) {
        atomic_store(&_state, -3);
        return;
    }
    CFSetRef devices = IOHIDManagerCopyDevices(_manager);
    BOOL unchanged = devices && CFEqual(_devices, devices);
    if (devices) CFRelease(devices);
    if (!unchanged || IOHIDCheckAccess(kIOHIDRequestTypeListenEvent) != kIOHIDAccessTypeGranted ||
        !CGPreflightScreenCaptureAccess() || NSApp.hidden ||
        !_cover.visible || !_exit.visible || !_cover.opaque || _cover.alphaValue != 1 ||
        !NSEqualRects(_cover.frame, _frame) || !NSContainsRect(_frame, _exit.frame) ||
        _panelID != _cover.windowNumber || _buttonID != _exit.windowNumber ||
        _cover.level != NSScreenSaverWindowLevel || _exit.level <= _cover.level ||
        !(_cover.occlusionState & NSWindowOcclusionStateVisible) ||
        !(_exit.occlusionState & NSWindowOcclusionStateVisible)) {
        atomic_store(&_state, -1);
        return;
    }
    int blank = 0;
    atomic_compare_exchange_strong(&_state, &blank, 1);
}

- (void)show:(NSString *)source {
    if (atomic_load(&_closed)) return;
    if (!NSApp.running || NSApp.hidden || !lzCoverSupported() || NSScreen.screens.count != 1 ||
        CGDisplayRegisterReconfigurationCallback(displayChanged, NULL) != kCGErrorSuccess) {
        atomic_store(&_state, -1);
        return;
    }
    _watching = YES;
    _epoch = atomic_load(&displayEpoch);
    _display = singleDisplay();
    NSScreen *screen = NSScreen.screens.firstObject;
    _frame = screen.frame;
    if (!_display || _display != [screen.deviceDescription[@"NSScreenNumber"] unsignedIntValue] ||
        NSWidth(_frame) < 600 || NSHeight(_frame) < 360 || ![self startActivityGuard]) {
        atomic_store(&_state, -1);
        return;
    }
    NSNotificationCenter *center = NSWorkspace.sharedWorkspace.notificationCenter;
    for (NSString *name in @[NSWorkspaceActiveSpaceDidChangeNotification,
            NSWorkspaceWillSleepNotification, NSWorkspaceScreensDidSleepNotification,
            NSWorkspaceSessionDidResignActiveNotification]) {
        [center addObserver:self selector:@selector(environmentChanged:) name:name object:nil];
    }
    _cover = newPanel(_frame, NSScreenSaverWindowLevel);
    _cover.ignoresMouseEvents = YES;
    CGFloat mid = NSHeight(_frame)/2;
    label(_cover.contentView, @"邻桌保密会话进行中", mid+62, 28, YES);
    label(_cover.contentView, [@"主控设备  " stringByAppendingString:source], mid+18, 16, NO);
    label(_cover.contentView, @"现场操作会结束会话并请求锁屏。单次最长 15 分钟。", mid-20, 15, NO);
    NSRect buttonFrame = NSMakeRect(NSMidX(_frame)-104, NSMidY(_frame)-100, 208, 48);
    _exit = newPanel(buttonFrame, NSScreenSaverWindowLevel+1);
    LZExitButton *exit = [[LZExitButton alloc] initWithFrame:_exit.contentView.bounds];
    exit.title = @"结束会话并锁屏";
    exit.font = [NSFont systemFontOfSize:16 weight:NSFontWeightSemibold];
    exit.target = self;
    exit.action = @selector(stopRequested:);
    [_exit.contentView addSubview:exit];
    if (atomic_load(&_closed) || atomic_load(&_state) < 0) return;
    [_cover orderFrontRegardless];
    [_exit orderFrontRegardless];
    [_cover display];
    [_exit display];
    if (_cover.windowNumber <= 0 || _exit.windowNumber <= 0) {
        atomic_store(&_state, -1);
        return;
    }
    _panelID = (uint32_t)_cover.windowNumber;
    _buttonID = (uint32_t)_exit.windowNumber;
    __weak LZLocalCover *weak = self;
    _timer = [NSTimer timerWithTimeInterval:0.1 repeats:YES block:^(NSTimer *timer) {
        [weak check];
    }];
    [NSRunLoop.mainRunLoop addTimer:_timer forMode:NSRunLoopCommonModes];
}

- (void)close {
    [_timer invalidate];
    [NSWorkspace.sharedWorkspace.notificationCenter removeObserver:self];
    if (_watching) CGDisplayRemoveReconfigurationCallback(displayChanged, NULL);
    if (_manager) {
        IOHIDManagerUnscheduleFromRunLoop(_manager, CFRunLoopGetMain(), kCFRunLoopCommonModes);
        IOHIDManagerClose(_manager, kIOHIDOptionsTypeNone);
        CFRelease(_manager);
    }
    if (_devices) CFRelease(_devices);
    [_exit close];
    [_cover close];
}
@end

uintptr_t lzCoverShow(const char *source) {
    @autoreleasepool {
        LZLocalCover *cover = [LZLocalCover new];
        NSString *peer = [NSString stringWithUTF8String:source];
        if (!cover || !peer) return 0;
        dispatch_async(dispatch_get_main_queue(), ^{ [cover show:peer]; });
        return (uintptr_t)CFBridgingRetain(cover);
    }
}

int lzCoverState(uintptr_t handle, uint32_t *display, uint32_t *panel, uint32_t *button, uint32_t *beat) {
    LZLocalCover *cover = (__bridge LZLocalCover *)(void *)handle;
    *beat = atomic_load(&cover->_beat);
    int state = atomic_load(&cover->_state);
    if (state == 1) {
        *display = cover->_display;
        *panel = cover->_panelID;
        *button = cover->_buttonID;
    }
    return state;
}

void lzCoverHide(uintptr_t handle) {
    @autoreleasepool {
        LZLocalCover *cover = (__bridge_transfer LZLocalCover *)(void *)handle;
        atomic_store(&cover->_closed, true);
        dispatch_async(dispatch_get_main_queue(), ^{ [cover close]; });
    }
}
