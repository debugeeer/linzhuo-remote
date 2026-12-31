//go:build darwin && cgo

package capture

import (
	"context"
	"errors"
	"log"
	"time"
)

// AttachExtendedDisplay creates a driverless macOS CGVirtualDisplay even when a
// physical monitor is present, locates its display index in ListDisplays by
// matching CGDirectDisplayID, and returns the lease and display index.
func AttachExtendedDisplay(ctx context.Context, target DisplayModeSpec) (*VirtualDisplayLease, int, error) {
	lease, err := darwinVDDManager.AttachExtended(ctx, target)
	if err != nil {
		return nil, -1, err
	}
	idx := waitForDisplayIndexByID(
		ctx,
		lease.DisplayID,
		ListDisplays,
		extendedDisplayWaitTimeout,
		80*time.Millisecond,
	)
	if ctx.Err() != nil {
		lease.Close()
		return nil, -1, ctx.Err()
	}
	if idx < 0 {
		lease.Close()
		return nil, -1, errors.New("macOS 扩展虚拟显示器未出现在显示列表中，已自动回退为镜像模式")
	}
	log.Printf("[vdd-macos-extend] 已挂载无线扩展副屏 (display=%d, displayID=%d, %dx%d@%dHz)",
		idx, lease.DisplayID, lease.Width, lease.Height, lease.Hz)
	return lease, idx, nil
}
