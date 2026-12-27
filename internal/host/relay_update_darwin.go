package host

import (
	"context"
	"errors"
)

// PrepareRelayForUpdate runs while the current desktop and LAN endpoints
// are still available. Stop restores only our lease and leaves the saved
// reconnect grant intact. The returned callback is for launch failure only.
func (d *Desktop) PrepareRelayForUpdate(ctx context.Context) (func(), error) {
	r := &d.relay
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if r.closed {
		return nil, errors.New("邻桌正在关闭")
	}
	if r.client == nil {
		return nil, nil
	}
	if !r.enabled.Load() {
		return nil, errors.New("网络出口正在准备更新")
	}
	if err := r.client.Stop(); err != nil {
		r.updateNotice()
		return nil, errors.New("系统代理恢复未完成，已暂停安装。请在本机检查网络出口和系统授权后重试")
	}
	r.enabled.Store(false)
	r.updateNotice()
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if !r.closed {
			r.enabled.Store(true)
		}
	}, nil
}
