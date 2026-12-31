//go:build !windows && !darwin

package capture

import (
	"context"
	"errors"
)

// AttachExtendedDisplay reports that extended virtual displays are unsupported
// on this platform so callers fall back cleanly to screen mirroring.
func AttachExtendedDisplay(context.Context, DisplayModeSpec) (*VirtualDisplayLease, int, error) {
	return nil, -1, errors.New("当前系统暂不支持无线扩展虚拟副屏，已自动回退为镜像模式")
}
