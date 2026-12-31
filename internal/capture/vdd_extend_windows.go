//go:build windows

package capture

import (
	"context"
	"errors"
	"log"
	"strconv"
	"strings"
	"time"
)

// AttachExtendedDisplay plugs in an additional Parsec virtual monitor even when
// a physical display is already attached, waits briefly for Windows to add the
// screen to the extended desktop, and returns both the keepalive lease and the
// newly discovered display index.
func AttachExtendedDisplay(ctx context.Context, target DisplayModeSpec) (*VirtualDisplayLease, int, error) {
	if ok, _ := VDDStatus(); !ok {
		return nil, -1, errors.New("未检测到虚拟显示器驱动（Parsec VDD），请在「设置 → 被控」安装虚拟显示器驱动后再开启无线扩展副屏")
	}
	norm := NormalizeExtendedDisplayTarget(target)
	before := ListDisplays()

	lease, err := AttachVirtualDisplay(ctx, norm)
	if err != nil {
		return nil, -1, err
	}

	idx := waitForNewDisplayIndex(
		ctx,
		before,
		ListDisplays,
		extendedDisplayWaitTimeout,
		extendedDisplayPollInterval,
		func() {
			activateExtendDisplayTopology()
		},
	)
	if ctx.Err() != nil {
		lease.Close()
		return nil, -1, ctx.Err()
	}
	if idx < 0 {
		if len(before) == 0 {
			// Headless fallback: keep the attached virtual monitor alive even if
			// DXGI has not yet enumerated an index so GDI capture can still run.
			return lease, -1, nil
		}
		lease.Close()
		return nil, -1, errors.New("Windows 未将虚拟显示器加入扩展桌面，已自动回退为镜像模式")
	}

	// Ensure the newly discovered virtual monitor matches the requested resolution
	// if another Parsec monitor already existed when AttachVirtualDisplay ran.
	after := ListDisplays()
	for _, d := range after {
		if d.ID != strconv.Itoa(idx) || d.DeviceName == "" {
			continue
		}
		desc := strings.ToLower(deviceStringForName(d.DeviceName))
		if strings.Contains(desc, "parsec") && (d.Width != norm.Width || d.Height != norm.Height) {
			if applied, applyErr := applyBestDisplayMode(d.DeviceName, norm); applyErr == nil {
				lease.Width, lease.Height, lease.Hz = applied.Width, applied.Height, applied.Hz
				select {
				case <-ctx.Done():
					lease.Close()
					return nil, -1, ctx.Err()
				case <-time.After(200 * time.Millisecond):
				}
			}
		} else if lease.Width == 0 || lease.Height == 0 {
			lease.Width, lease.Height, lease.Hz = d.Width, d.Height, d.Hz
		}
		break
	}
	log.Printf("[vdd-extend] 已挂载无线扩展副屏 (display=%d, %dx%d@%dHz, before=%d, after=%d)",
		idx, lease.Width, lease.Height, lease.Hz, len(before), len(after))
	return lease, idx, nil
}

// activateExtendDisplayTopology nudges Windows CCD to extend onto a newly
// plugged virtual display without switching away from the physical primary screen.
func activateExtendDisplayTopology() {
	if setDisplayConfigFn.Find() != nil {
		return
	}
	const (
		sdcTopologyExtend = 0x00000004
		sdcApply          = 0x00000080
	)
	withActiveInputDesktop(func() {
		ret, _, _ := setDisplayConfigFn.Call(0, 0, 0, 0, sdcTopologyExtend|sdcApply)
		if ret == 0 {
			log.Printf("[vdd-extend] 已触发 Windows CCD 扩展桌面拓扑")
		} else {
			log.Printf("[vdd-extend] Windows CCD 扩展拓扑返回 status=%d", int32(ret))
		}
	})
}
