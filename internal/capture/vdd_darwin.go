//go:build darwin && cgo

package capture

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework CoreGraphics -framework Foundation

#import <CoreGraphics/CoreGraphics.h>
#import <Foundation/Foundation.h>
#import <objc/runtime.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>

typedef struct {
    uint32_t width;
    uint32_t height;
    double refreshRate;
} LinzhuoVDDMode;

// Clean-room protocol declarations used strictly for type-safe messaging after
// dynamic NSClassFromString lookup, avoiding private headers or link-time symbols.
@protocol LinzhuoCGVirtualDisplayModeProto <NSObject>
- (instancetype)initWithWidth:(unsigned int)width height:(unsigned int)height refreshRate:(double)refreshRate;
@end

@protocol LinzhuoCGVirtualDisplaySettingsProto <NSObject>
@property (nonatomic) unsigned int hiDPI;
@property (nonatomic) unsigned int rotation;
@property (nonatomic, copy) NSArray *modes;
@end

@protocol LinzhuoCGVirtualDisplayDescriptorProto <NSObject>
@property (nonatomic, strong) dispatch_queue_t queue;
@property (nonatomic, strong) NSString *name;
@property (nonatomic) unsigned int maxPixelsWide;
@property (nonatomic) unsigned int maxPixelsHigh;
@property (nonatomic) CGSize sizeInMillimeters;
@property (nonatomic) unsigned int vendorID;
@property (nonatomic) unsigned int productID;
@property (nonatomic) unsigned int serialNum;
@property (nonatomic) unsigned int serialNumber;
@property (nonatomic) CGPoint redPrimary;
@property (nonatomic) CGPoint greenPrimary;
@property (nonatomic) CGPoint bluePrimary;
@property (nonatomic) CGPoint whitePoint;
@property (nonatomic, copy) void (^terminationHandler)(id, id);
@end

@protocol LinzhuoCGVirtualDisplayProto <NSObject>
@property (nonatomic, readonly) CGDirectDisplayID displayID;
- (instancetype)initWithDescriptor:(id)descriptor;
- (BOOL)applySettings:(id)settings;
@end

@interface LinzhuoVirtualDisplayHolder : NSObject
@property (nonatomic, strong) id<LinzhuoCGVirtualDisplayProto> display;
@property (nonatomic, strong) dispatch_queue_t queue;
@end

@implementation LinzhuoVirtualDisplayHolder
@end

static int linzhuoMacVDDSupported(void) {
    if (@available(macOS 12.0, *)) {
        @autoreleasepool {
            Class descCls = NSClassFromString(@"CGVirtualDisplayDescriptor");
            Class settingsCls = NSClassFromString(@"CGVirtualDisplaySettings");
            Class modeCls = NSClassFromString(@"CGVirtualDisplayMode");
            Class dispCls = NSClassFromString(@"CGVirtualDisplay");
            if (descCls != Nil &&
                settingsCls != Nil &&
                modeCls != Nil &&
                dispCls != Nil &&
                [modeCls instancesRespondToSelector:@selector(initWithWidth:height:refreshRate:)] &&
                [dispCls instancesRespondToSelector:@selector(initWithDescriptor:)] &&
                [dispCls instancesRespondToSelector:@selector(applySettings:)]) {
                return 1;
            }
        }
    }
    return 0;
}

static int linzhuoMacListActiveDisplays(uint32_t *outIDs, int maxCount, int *outCount) {
    if (outCount == NULL) {
        return -1;
    }
    *outCount = 0;
    uint32_t total = 0;
    CGError err = CGGetActiveDisplayList(0, NULL, &total);
    if (err != kCGErrorSuccess) {
        return (int)err;
    }
    if (total == 0) {
        return 0;
    }
    if (outIDs == NULL || maxCount <= 0) {
        *outCount = (int)total;
        return 0;
    }
    uint32_t cap = (uint32_t)maxCount;
    if (total < cap) {
        cap = total;
    }
    CGDirectDisplayID *buf = (CGDirectDisplayID *)calloc((size_t)cap, sizeof(CGDirectDisplayID));
    if (buf == NULL) {
        return -1;
    }
    uint32_t got = 0;
    err = CGGetActiveDisplayList(cap, buf, &got);
    if (err != kCGErrorSuccess) {
        free(buf);
        return (int)err;
    }
    int n = 0;
    for (uint32_t i = 0; i < got && n < maxCount; i++) {
        if (buf[i] != kCGNullDirectDisplay) {
            outIDs[n++] = (uint32_t)buf[i];
        }
    }
    free(buf);
    *outCount = n;
    return 0;
}

static uintptr_t linzhuoMacVDDCreate(
    const char *name,
    uint32_t maxPixelsWide,
    uint32_t maxPixelsHigh,
    double mmWidth,
    double mmHeight,
    uint32_t vendorID,
    uint32_t productID,
    uint32_t serialNum,
    int hiDPI,
    const LinzhuoVDDMode *modes,
    int modeCount,
    uint32_t *outDisplayID,
    char **errOut
) {
    if (outDisplayID != NULL) {
        *outDisplayID = 0;
    }
    if (errOut != NULL) {
        *errOut = NULL;
    }
    if (!linzhuoMacVDDSupported()) {
        if (errOut != NULL) {
            *errOut = strdup("当前 macOS 不支持 CGVirtualDisplay 内置虚拟显示器");
        }
        return 0;
    }
    if (modes == NULL || modeCount <= 0) {
        if (errOut != NULL) {
            *errOut = strdup("macOS 虚拟显示器模式列表为空");
        }
        return 0;
    }

    uintptr_t result = 0;
    @autoreleasepool {
        @try {
            Class descCls = NSClassFromString(@"CGVirtualDisplayDescriptor");
            Class settingsCls = NSClassFromString(@"CGVirtualDisplaySettings");
            Class modeCls = NSClassFromString(@"CGVirtualDisplayMode");
            Class dispCls = NSClassFromString(@"CGVirtualDisplay");

            dispatch_queue_t queue = dispatch_queue_create("cn.zj-ai.linzhuo.vdd", DISPATCH_QUEUE_SERIAL);
            id<LinzhuoCGVirtualDisplayDescriptorProto> desc =
                (id<LinzhuoCGVirtualDisplayDescriptorProto>)[[descCls alloc] init];
            if (!desc) {
                if (errOut != NULL) {
                    *errOut = strdup("无法初始化 CGVirtualDisplayDescriptor");
                }
                return 0;
            }

            NSString *displayName = (name != NULL && name[0] != '\0')
                ? [NSString stringWithUTF8String:name]
                : nil;
            if (!displayName) {
                displayName = @"Linzhuo Virtual Display";
            }

            if ([desc respondsToSelector:@selector(setQueue:)]) {
                desc.queue = queue;
            }
            if ([desc respondsToSelector:@selector(setName:)]) {
                desc.name = displayName;
            }
            if ([desc respondsToSelector:@selector(setMaxPixelsWide:)]) {
                desc.maxPixelsWide = maxPixelsWide;
            }
            if ([desc respondsToSelector:@selector(setMaxPixelsHigh:)]) {
                desc.maxPixelsHigh = maxPixelsHigh;
            }
            if ([desc respondsToSelector:@selector(setSizeInMillimeters:)]) {
                desc.sizeInMillimeters = CGSizeMake(mmWidth, mmHeight);
            }
            if ([desc respondsToSelector:@selector(setVendorID:)]) {
                desc.vendorID = vendorID;
            }
            if ([desc respondsToSelector:@selector(setProductID:)]) {
                desc.productID = productID;
            }
            if ([desc respondsToSelector:@selector(setSerialNumber:)]) {
                desc.serialNumber = serialNum;
            } else if ([desc respondsToSelector:@selector(setSerialNum:)]) {
                desc.serialNum = serialNum;
            }
            // Standard sRGB / Rec.709 CIE 1931 xy primaries and D65 white point.
            if ([desc respondsToSelector:@selector(setRedPrimary:)]) {
                desc.redPrimary = CGPointMake(0.6400, 0.3300);
            }
            if ([desc respondsToSelector:@selector(setGreenPrimary:)]) {
                desc.greenPrimary = CGPointMake(0.3000, 0.6000);
            }
            if ([desc respondsToSelector:@selector(setBluePrimary:)]) {
                desc.bluePrimary = CGPointMake(0.1500, 0.0600);
            }
            if ([desc respondsToSelector:@selector(setWhitePoint:)]) {
                desc.whitePoint = CGPointMake(0.3127, 0.3290);
            }
            if ([desc respondsToSelector:@selector(setTerminationHandler:)]) {
                desc.terminationHandler = ^(id terminatedDisplay, id err) {
                    (void)terminatedDisplay;
                    (void)err;
                };
            }

            id<LinzhuoCGVirtualDisplayProto> disp =
                [(id<LinzhuoCGVirtualDisplayProto>)[dispCls alloc] initWithDescriptor:desc];
            if (!disp) {
                if (errOut != NULL) {
                    *errOut = strdup("WindowServer 拒绝创建 CGVirtualDisplay 实例");
                }
                return 0;
            }

            NSMutableArray *modeArray = [NSMutableArray arrayWithCapacity:(NSUInteger)modeCount];
            for (int i = 0; i < modeCount; i++) {
                id<LinzhuoCGVirtualDisplayModeProto> mode =
                    [(id<LinzhuoCGVirtualDisplayModeProto>)[modeCls alloc]
                        initWithWidth:(unsigned int)modes[i].width
                               height:(unsigned int)modes[i].height
                          refreshRate:modes[i].refreshRate];
                if (mode) {
                    [modeArray addObject:mode];
                }
            }
            if (modeArray.count == 0) {
                disp = nil;
                if (errOut != NULL) {
                    *errOut = strdup("无法构建任何有效的 CGVirtualDisplayMode");
                }
                return 0;
            }

            id<LinzhuoCGVirtualDisplaySettingsProto> settings =
                (id<LinzhuoCGVirtualDisplaySettingsProto>)[[settingsCls alloc] init];
            if (!settings) {
                disp = nil;
                if (errOut != NULL) {
                    *errOut = strdup("无法初始化 CGVirtualDisplaySettings");
                }
                return 0;
            }
            if ([settings respondsToSelector:@selector(setHiDPI:)]) {
                settings.hiDPI = hiDPI ? 1u : 0u;
            }
            if ([settings respondsToSelector:@selector(setRotation:)]) {
                settings.rotation = 0u;
            }
            if ([settings respondsToSelector:@selector(setModes:)]) {
                settings.modes = modeArray;
            }

            if (![disp applySettings:settings]) {
                disp = nil;
                if (errOut != NULL) {
                    *errOut = strdup("CGVirtualDisplay applySettings 返回失败");
                }
                return 0;
            }

            CGDirectDisplayID did = kCGNullDirectDisplay;
            if ([disp respondsToSelector:@selector(displayID)]) {
                did = disp.displayID;
            }
            if (did == kCGNullDirectDisplay) {
                disp = nil;
                if (errOut != NULL) {
                    *errOut = strdup("CGVirtualDisplay 未分配有效的 CGDirectDisplayID");
                }
                return 0;
            }

            LinzhuoVirtualDisplayHolder *holder = [[LinzhuoVirtualDisplayHolder alloc] init];
            holder.queue = queue;
            holder.display = disp;
            if (outDisplayID != NULL) {
                *outDisplayID = (uint32_t)did;
            }
            result = (uintptr_t)CFBridgingRetain(holder);
        } @catch (NSException *ex) {
            if (errOut != NULL) {
                const char *reason = ex.reason ? [ex.reason UTF8String] : "Objective-C exception";
                *errOut = strdup(reason ? reason : "Objective-C exception");
            }
            result = 0;
        }
    }
    return result;
}

static void linzhuoMacVDDDestroy(uintptr_t handle) {
    if (handle == 0) {
        return;
    }
    @autoreleasepool {
        LinzhuoVirtualDisplayHolder *holder = (__bridge_transfer LinzhuoVirtualDisplayHolder *)(void *)handle;
        holder.display = nil;
        holder.queue = nil;
    }
}
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"log"
	"unsafe"
)

// VirtualDisplayLease represents an active on-demand macOS CGVirtualDisplay lease.
// Always call Close or Release when the session ends.
type VirtualDisplayLease = darwinVirtualDisplayLease

const darwinVDDStatusDetail = "macOS CGVirtualDisplay (内置免驱)"

type cgoDarwinVirtualDisplayDriver struct{}

func (d *cgoDarwinVirtualDisplayDriver) Supported() (bool, string) {
	if C.linzhuoMacVDDSupported() != 0 {
		return true, darwinVDDStatusDetail
	}
	return false, ""
}

func (d *cgoDarwinVirtualDisplayDriver) ListDisplayIDs() ([]uint32, error) {
	var ids [32]C.uint32_t
	var count C.int
	rc := C.linzhuoMacListActiveDisplays(&ids[0], C.int(len(ids)), &count)
	if rc != 0 {
		return nil, fmt.Errorf("CGGetActiveDisplayList 返回错误码 %d", int(rc))
	}
	if count <= 0 {
		return nil, nil
	}
	n := int(count)
	if n > len(ids) {
		n = len(ids)
	}
	out := make([]uint32, n)
	for i := 0; i < n; i++ {
		out[i] = uint32(ids[i])
	}
	return out, nil
}

func (d *cgoDarwinVirtualDisplayDriver) Create(plan darwinVirtualDisplayPlan) (darwinVirtualDisplayHandle, error) {
	if len(plan.Modes) == 0 {
		return darwinVirtualDisplayHandle{}, errors.New("macOS 虚拟显示器模式列表为空")
	}
	cModes := make([]C.LinzhuoVDDMode, len(plan.Modes))
	for i, m := range plan.Modes {
		cModes[i] = C.LinzhuoVDDMode{
			width:       C.uint32_t(m.Width),
			height:      C.uint32_t(m.Height),
			refreshRate: C.double(m.Hz),
		}
	}
	cName := C.CString(darwinVDDDisplayName)
	defer C.free(unsafe.Pointer(cName))

	var hiDPIFlag C.int
	if plan.HiDPI {
		hiDPIFlag = 1
	}
	var outID C.uint32_t
	var cErr *C.char
	handle := uintptr(C.linzhuoMacVDDCreate(
		cName,
		C.uint32_t(plan.MaxPixelsWide),
		C.uint32_t(plan.MaxPixelsHigh),
		C.double(plan.SizeMMWidth),
		C.double(plan.SizeMMHeight),
		C.uint32_t(darwinVDDVendorID),
		C.uint32_t(darwinVDDProductID),
		C.uint32_t(darwinVDDSerialNum),
		hiDPIFlag,
		&cModes[0],
		C.int(len(cModes)),
		&outID,
		&cErr,
	))
	if cErr != nil {
		defer C.free(unsafe.Pointer(cErr))
	}
	if handle == 0 {
		if cErr != nil {
			return darwinVirtualDisplayHandle{}, errors.New(C.GoString(cErr))
		}
		return darwinVirtualDisplayHandle{}, errors.New("创建 macOS CGVirtualDisplay 失败")
	}
	return darwinVirtualDisplayHandle{
		Handle:    handle,
		DisplayID: uint32(outID),
	}, nil
}

func (d *cgoDarwinVirtualDisplayDriver) Destroy(handle uintptr) error {
	if handle != 0 {
		C.linzhuoMacVDDDestroy(C.uintptr_t(handle))
	}
	return nil
}

func (d *cgoDarwinVirtualDisplayDriver) WaitForDisplay(ctx context.Context, displayID uint32) (uint32, error) {
	return waitForDarwinDisplayID(ctx, d.ListDisplayIDs, displayID, darwinVDDWaitTimeout, darwinVDDPollInterval)
}

var darwinVDDManager = func() *darwinVirtualDisplayManager {
	mgr := newDarwinVirtualDisplayManager(&cgoDarwinVirtualDisplayDriver{})
	mgr.onEvent = func(event string, displayID uint32, plan darwinVirtualDisplayPlan, refCount int) {
		switch event {
		case "create":
			log.Printf("[vdd-macos] 已创建内置免驱虚拟显示器 displayID=%d 逻辑=%dx%d 像素=%dx%d@%dHz scale=%dx 物理=%.0fx%.0fmm (refs=%d)",
				displayID, plan.LogicalWidth, plan.LogicalHeight, plan.PixelWidth, plan.PixelHeight, plan.Hz,
				plan.Scale, plan.SizeMMWidth, plan.SizeMMHeight, refCount)
		case "reuse":
			log.Printf("[vdd-macos] 已复用活跃内置虚拟显示器 displayID=%d %dx%d@%dHz (refs=%d)",
				displayID, plan.PixelWidth, plan.PixelHeight, plan.Hz, refCount)
		case "release-keep":
			log.Printf("[vdd-macos] 已释放一个虚拟显示器租约，仍有活跃会话保留 displayID=%d (refs=%d)", displayID, refCount)
		case "destroy":
			log.Printf("[vdd-macos] 最后一个会话已结束，已销毁内置虚拟显示器 displayID=%d", displayID)
		case "create-extended":
			log.Printf("[vdd-macos] 已创建扩展虚拟副屏 displayID=%d 逻辑=%dx%d 像素=%dx%d@%dHz scale=%dx (activeExt=%d)",
				displayID, plan.LogicalWidth, plan.LogicalHeight, plan.PixelWidth, plan.PixelHeight, plan.Hz, plan.Scale, refCount)
		case "destroy-extended":
			log.Printf("[vdd-macos] 已卸载扩展虚拟副屏 displayID=%d (remainingExt=%d)", displayID, refCount)
		}
	}
	return mgr
}()

// BeginHeadlessSession is a Windows LocalSystem service recovery hook; macOS
// handles headless virtual displays on demand via EnsureVirtualDisplay.
func BeginHeadlessSession(context.Context, DisplayModeSpec) (*VirtualDisplayLease, func(), bool) {
	return nil, func() {}, false
}

// VDDStatus reports whether driverless CGVirtualDisplay is available on this Mac.
func VDDStatus() (bool, string) {
	return darwinVDDManager.Status()
}

// NeedsVirtualDisplay reports whether the Mac currently has zero physical
// active displays (either completely headless or only showing our managed
// virtual display).
func NeedsVirtualDisplay() bool {
	return darwinVDDManager.NeedsVirtualDisplay()
}

// HasOnlyParsecVirtualDisplay is specific to Windows Parsec VDD; always false on macOS.
func HasOnlyParsecVirtualDisplay() bool { return false }

// InstallVDD is a no-op on macOS 12+ because CGVirtualDisplay is built in and driverless.
func InstallVDD(context.Context) error {
	if ok, _ := VDDStatus(); ok {
		return nil
	}
	return errDarwinVirtualDisplayUnsupported
}

func DownloadVerifiedVDD(context.Context, string) error {
	return errors.New("macOS 内置免驱虚拟显示器无需下载第三方驱动")
}

func InstallVDDElevated(context.Context, string) error {
	return errors.New("macOS 内置免驱虚拟显示器无需安装第三方驱动")
}

func ConfigureVDDResolutions() error { return nil }

// EnsureVirtualDisplay creates or reuses a driverless CGVirtualDisplay when the
// Mac is headless (0 physical displays). Returns (nil, nil) when a physical
// display is already connected or CGVirtualDisplay is unavailable.
func EnsureVirtualDisplay(ctx context.Context, target DisplayModeSpec) (*VirtualDisplayLease, error) {
	return darwinVDDManager.Ensure(ctx, target)
}

// AttachVirtualDisplay explicitly attaches a driverless CGVirtualDisplay on a
// headless Mac, returning an error if unsupported or a physical monitor exists.
func AttachVirtualDisplay(ctx context.Context, target DisplayModeSpec) (*VirtualDisplayLease, error) {
	return darwinVDDManager.Attach(ctx, target)
}

// ResetAndAttachVirtualDisplay destroys any existing managed CGVirtualDisplay
// on a headless Mac and creates a fresh one.
func ResetAndAttachVirtualDisplay(ctx context.Context, target DisplayModeSpec) (*VirtualDisplayLease, error) {
	return darwinVDDManager.ResetAndAttach(ctx, target)
}
