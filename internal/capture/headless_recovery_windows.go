package capture

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync/atomic"
	"time"
)

// Only the installed service agent initializes this. Hold the display gate
// from before a session chooses its output until its VDD lease is released.
// The background worker never changes a connected user's display.
type headlessAgent struct {
	ctx        context.Context
	gate       chan struct{}
	directory  string
	retryAfter time.Time // protected by gate
}

var serviceHeadless atomic.Pointer[headlessAgent]

func StartHeadlessRecovery(ctx context.Context, directory string) {
	if !SupportsHeadlessRecovery() || !IsRunningAsSystem() || directory == "" {
		return
	}
	a := &headlessAgent{ctx: ctx, directory: directory, gate: make(chan struct{}, 1)}
	serviceHeadless.Store(a)
	log.Printf("[headless] 开机无屏自动恢复 enabled=%t", HeadlessRecoveryEnabled())
	go a.worker()
}

func (a *headlessAgent) enabled() bool {
	return a.ctx.Err() == nil && HeadlessRecoveryEnabled() && IsRunningAsSystem()
}
func (a *headlessAgent) tryHold() bool {
	select {
	case a.gate <- struct{}{}:
		return true
	default:
		return false
	}
}
func (a *headlessAgent) release() { <-a.gate }
func (a *headlessAgent) worker() {
	// Allow display enumeration at startup. A connection arriving earlier
	// can run the same checks during session setup. Never hold up discovery.
	for _, delay := range []time.Duration{18 * time.Second, 30 * time.Second, 90 * time.Second, 3 * time.Minute, 8 * time.Minute} {
		select {
		case <-a.ctx.Done():
			return
		case <-time.After(delay):
		}
		if !a.enabled() {
			// The interactive installer can still be awaiting local consent.
			continue
		}
		if !a.tryHold() {
			continue
		}
		eligible := noAttachedMonitors()
		a.release()
		if !eligible {
			log.Print("[headless] 已有显示设备或控制台不适用，跳过开机恢复")
			continue
		}
		if ok, _ := VDDStatus(); !ok {
			if err := a.installMissing(); err != nil {
				log.Printf("[headless] 虚拟屏准备未完成，保留现有桌面采集: %v", err)
				if errors.Is(err, ErrVDDBootInstallAttempted) {
					return
				}
				continue
			}
		}
		if !a.tryHold() {
			continue
		}
		lease, handled, err := a.prepare(DisplayModeSpec{Width: 2560, Height: 1440, Hz: 60})
		// The connection owns the final lease and chooses the client's size.
		lease.Close()
		a.release()
		if err == nil {
			if !handled {
				continue
			}
			log.Print("[headless] 开机虚拟屏自检通过，按需挂载")
			return
		}
		log.Printf("[headless] 本轮未恢复，保留远控回退: %v", err)
	}
}

func (a *headlessAgent) installMissing() error {
	if !headlessActionAvailable("install-vdd") {
		return ErrVDDBootInstallAttempted
	}
	ctx, cancel := context.WithTimeout(a.ctx, 90*time.Second)
	defer cancel()
	// Downloading cannot block a new session. Serialize only the final
	// installation, after verification and another local consent check.
	held := false
	defer func() {
		if held {
			a.release()
		}
	}()
	err := InstallMissingVDDAtBoot(ctx, a.directory, func(action string) (bool, error) {
		if !a.tryHold() {
			return false, errors.New("已有远控会话，暂缓安装")
		}
		held = true
		if !a.enabled() || !noAttachedMonitors() {
			return false, errors.New("配置或显示状态已变化")
		}
		return claimHeadlessBootAction(action)
	})
	if err == nil {
		log.Print("[headless] 虚拟显示驱动已就绪")
	}
	return err
}

// BeginHeadlessSession returns a lease, a session cleanup callback, and
// whether this path already handled display selection. All other platforms,
// regular interactive hosts and nonparticipating PCs use normal selection.
func BeginHeadlessSession(ctx context.Context, target DisplayModeSpec) (*VirtualDisplayLease, func(), bool) {
	noop := func() {}
	a := serviceHeadless.Load()
	if a == nil || a.ctx.Err() != nil {
		return nil, noop, false
	}
	select {
	case <-ctx.Done():
		return nil, noop, false
	case <-a.ctx.Done():
		return nil, noop, false
	case a.gate <- struct{}{}:
	}
	if !a.enabled() || ctx.Err() != nil {
		return nil, a.release, false
	}
	lease, handled, err := a.prepare(target)
	if err != nil {
		log.Printf("[headless] 连接时使用回退采集: %v", err)
	}
	return lease, a.release, handled
}

func (a *headlessAgent) prepare(target DisplayModeSpec) (*VirtualDisplayLease, bool, error) {
	if !a.enabled() || !noAttachedMonitors() {
		return nil, false, nil
	}
	if ok, _ := VDDStatus(); !ok {
		return nil, true, errors.New("虚拟显示驱动尚未就绪")
	}
	hw, err := headlessAdapters()
	if err != nil || hw.vdd == "" {
		return nil, true, errors.New("未能唯一识别显示设备或驱动版本")
	}
	outputs := EnumerateDXGIOutputs()
	if len(outputs) > 1 {
		return nil, false, nil
	}
	if len(outputs) == 1 {
		o := outputs[0]
		if o.Software || !o.Attached || o.DeviceName == "" || !noMonitorChild(o.DeviceName) {
			return nil, false, nil
		}
		if hw.affected && o.VendorID != 0x10de {
			return nil, false, nil
		}
	}
	if time.Now().Before(a.retryAfter) {
		return nil, true, errors.New("处于恢复冷却期")
	}
	// Once an ADD has been submitted, finish cleanup even if the viewer
	// disconnects. Cancellation of the service still stops the operation.
	lease, err := repairHeadless(a.ctx, hw, target, windowsRecoveryOps(a))
	if err != nil {
		a.retryAfter = time.Now().Add(25 * time.Second)
	}
	return lease, true, err
}

type recoveryOps struct {
	canRecover func() bool
	eligible   func() bool
	idle       func(context.Context) error
	attach     func(context.Context, DisplayModeSpec) (*VirtualDisplayLease, error)
	live       func() bool
	close      func(*VirtualDisplayLease)
	restart    func(context.Context, headlessHardware, string) error
	settle     func(context.Context) error
}

func windowsRecoveryOps(a *headlessAgent) recoveryOps {
	return recoveryOps{
		canRecover: func() bool { return headlessActionAvailable("recover-vdd") },
		eligible:   func() bool { return a.enabled() && noAttachedMonitors() },
		idle: func(ctx context.Context) error {
			probe, cancel := context.WithTimeout(ctx, 8*time.Second)
			defer cancel()
			return checkNVIDIAIdle(probe)
		},
		attach: AttachVirtualDisplay,
		live: func() bool {
			dev := findLiveVDDDeviceName()
			if dev == "" {
				return false
			}
			for _, o := range EnumerateDXGIOutputs() {
				if o.Attached && o.DeviceName == dev && o.Width >= 640 && o.Height >= 480 {
					return true
				}
			}
			return false
		},
		close: func(l *VirtualDisplayLease) {
			l.Close()
			// The child monitor can briefly outlive the driver's REMOVE.
			select {
			case <-a.ctx.Done():
			case <-time.After(400 * time.Millisecond):
			}
		},
		restart: restartHeadlessDevice,
		settle: func(ctx context.Context) error {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(2200 * time.Millisecond):
			}
			for i := 0; i < 15; i++ {
				hw, err := headlessAdapters()
				ok, _ := VDDStatus()
				if err == nil && hw.affected && hw.vdd != "" && ok {
					return nil
				}
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(300 * time.Millisecond):
				}
			}
			return errors.New("显示适配器重枚举未完成")
		},
	}
}

func repairHeadless(ctx context.Context, hw headlessHardware, target DisplayModeSpec, op recoveryOps) (*VirtualDisplayLease, error) {
	// Probe first. An exact version match alone never authorizes a reset.
	// On 616.56 an unsuccessful ADD can remove the simulated desktop. Skip
	// the probe itself if there is no safe opportunity to recover it.
	affected := hw.affected && hw.gpu != "" && hw.vdd != ""
	if affected {
		if !op.canRecover() {
			return nil, errors.New("本次开机已尝试恢复虚拟适配器或无法核验记录，跳过重复挂载")
		}
		if err := op.idle(ctx); err != nil {
			return nil, err
		}
	}
	if ctx.Err() != nil || !op.eligible() {
		return nil, errors.New("已取消或显示状态变化")
	}
	lease, err := op.attach(ctx, target)
	if err != nil {
		return nil, err
	}
	if lease == nil {
		return nil, errors.New("虚拟屏未返回租约")
	}
	if op.live() {
		return lease, nil
	}
	failure := lease.topologyError
	op.close(lease)
	if !affected {
		return nil, fmt.Errorf("未激活虚拟显示输出，CCD=%d", failure)
	}
	if ctx.Err() != nil || !op.eligible() {
		return nil, errors.New("显示环境变化，取消重置")
	}
	// Only this specific 616.56 + ERROR_GEN_FAILURE has been validated.
	// If a new GPU task arrived during ADD, keep the physical GPU untouched.
	restore := func(cause error) (*VirtualDisplayLease, error) {
		if ctx.Err() == nil && op.eligible() && !op.live() {
			if e := op.restart(ctx, hw, "recover-vdd"); e != nil {
				log.Printf("[headless] 未重置空闲虚拟适配器: %v", e)
			} else {
				_ = op.settle(ctx)
			}
		}
		return nil, cause
	}
	if failure != 31 {
		return restore(fmt.Errorf("虚拟屏启用失败，CCD=%d，跳过显卡重置", failure))
	}
	if err = op.idle(ctx); err != nil {
		return restore(err)
	}
	if !op.eligible() || ctx.Err() != nil {
		return nil, errors.New("控制台已变化")
	}
	log.Print("[headless] NVIDIA 616.56 无屏，CCD=31，空闲检查通过")
	if err = op.restart(ctx, hw, "reset-nvidia"); err != nil {
		return restore(err)
	}
	if err = op.settle(ctx); err != nil {
		return nil, err
	}
	if !op.eligible() || ctx.Err() != nil {
		return nil, errors.New("显卡重枚举后显示状态已变化")
	}
	lease, err = op.attach(ctx, target)
	if err != nil {
		return restore(err)
	}
	if lease == nil || !op.live() {
		if lease != nil {
			op.close(lease)
		}
		return restore(errors.New("重枚举后仍未激活虚拟屏"))
	}
	log.Printf("[headless] 已恢复虚拟显示输出 %dx%d@%dHz", lease.Width, lease.Height, lease.Hz)
	return lease, nil
}
