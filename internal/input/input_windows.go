package input

import (
	"errors"
	"fmt"
	"math"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows/registry"
)

const (
	winMouse          = 0
	winKeyboard       = 1
	winMove           = 0x0001
	winVirtualDesk    = 0x4000
	winAbsolute       = 0x8000
	winMoveNoCoalesce = 0x2000
	winVerticalWheel  = 0x0800
	winHorzWheel      = 0x1000
	winExtended       = 0x0001
	winKeyUp          = 0x0002
	winScanCode       = 0x0008
)

var winButtons = [3][2]uint32{
	{0x0002, 0x0004}, // left down/up
	{0x0020, 0x0040}, // middle down/up
	{0x0008, 0x0010}, // right down/up
}

type winMouseInput struct {
	x, y      int32
	mouseData uint32
	flags     uint32
	timestamp uint32
	extraInfo uintptr
}

type winKeyboardInput struct {
	virtualKey uint16
	scan       uint16
	flags      uint32
	timestamp  uint32
	extraInfo  uintptr
}

// The INPUT union is sized and aligned to its largest member, MOUSEINPUT.
type winInput struct {
	kind uint32
	data winMouseInput
}

type nativeInput struct {
	sendInput         *syscall.LazyProc
	openInputDesktop  *syscall.LazyProc
	getThreadDesktop  *syscall.LazyProc
	setThreadDesktop  *syscall.LazyProc
	closeDesktop      *syscall.LazyProc
	getCurrentThread  *syscall.LazyProc
	setLastError      *syscall.LazyProc
	sendSAS           *syscall.LazyProc
	displayBounds     DisplayBounds
	wheelX, wheelY    float64
}

func openNativeInput() (nativeInput, error) {
	u32 := syscall.NewLazyDLL("user32.dll")
	k32 := syscall.NewLazyDLL("kernel32.dll")
	sas := syscall.NewLazyDLL("sas.dll")
	sendInput := u32.NewProc("SendInput")
	if err := sendInput.Find(); err != nil {
		return nativeInput{}, fmt.Errorf("load SendInput: %w", err)
	}
	return nativeInput{
		sendInput:        sendInput,
		openInputDesktop: u32.NewProc("OpenInputDesktop"),
		getThreadDesktop: u32.NewProc("GetThreadDesktop"),
		setThreadDesktop: u32.NewProc("SetThreadDesktop"),
		closeDesktop:     u32.NewProc("CloseDesktop"),
		getCurrentThread: k32.NewProc("GetCurrentThreadId"),
		setLastError:     k32.NewProc("SetLastError"),
		sendSAS:          sas.NewProc("SendSAS"),
	}, nil
}

func (n *nativeInput) setDisplayBounds(bounds DisplayBounds) {
	n.displayBounds = bounds
}

func (n *nativeInput) move(event Event, _ int) error {
	return n.send(winInput{kind: winMouse, data: winPointerForBounds(event, n.displayBounds)})
}

func (n *nativeInput) button(event Event, position bool) error {
	packets := winButtonPacketsForBounds(event, position, n.displayBounds)
	if err := n.send(packets...); err != nil {
		return err
	}
	if event.Down {
		if err := inspectCursorTargetInputBlock(true); err != nil {
			return err
		}
	}
	return nil
}

func winButtonPackets(event Event, position bool) []winInput {
	return winButtonPacketsForBounds(event, position, DisplayBounds{})
}

func winButtonPacketsForBounds(event Event, position bool, bounds DisplayBounds) []winInput {
	flags := winButtons[event.Button]
	button := winInput{kind: winMouse, data: winMouseInput{flags: flags[1]}}
	if event.Down {
		button.data.flags = flags[0]
	}
	if !position {
		return []winInput{button}
	}
	// Deliver the final move before changing button state, even when an
	// earlier drag motion has not been delivered yet.
	move := winPointerForBounds(event, bounds)
	move.flags |= winMoveNoCoalesce
	return []winInput{{kind: winMouse, data: move}, button}
}

func winPointer(event Event) winMouseInput {
	return winPointerForBounds(event, DisplayBounds{})
}

func winPointerForBounds(event Event, bounds DisplayBounds) winMouseInput {
	if bounds.Width > 1 && bounds.Height > 1 && bounds.VirtualWidth > 1 && bounds.VirtualHeight > 1 {
		px := float64(bounds.Left) + event.X*float64(bounds.Width-1)
		py := float64(bounds.Top) + event.Y*float64(bounds.Height-1)
		nx := (px - float64(bounds.VirtualLeft)) / float64(bounds.VirtualWidth-1)
		ny := (py - float64(bounds.VirtualTop)) / float64(bounds.VirtualHeight-1)
		nx = math.Max(0, math.Min(1, nx))
		ny = math.Max(0, math.Min(1, ny))
		return winMouseInput{
			x:     int32(math.Round(nx * 65535)),
			y:     int32(math.Round(ny * 65535)),
			flags: winMove | winAbsolute | winVirtualDesk,
		}
	}
	return winMouseInput{
		x:     int32(math.Round(event.X * 65535)),
		y:     int32(math.Round(event.Y * 65535)),
		flags: winMove | winAbsolute,
	}
}

func (n *nativeInput) key(event Event, repeat bool) error {
	packet, err := winKeyPacket(event.Code, event.Down)
	if err != nil {
		return err
	}
	if err := n.send(packet); err != nil {
		return err
	}
	if event.Down && !repeat {
		if err := inspectForegroundInputBlock(true); err != nil {
			return err
		}
	}
	return nil
}

func winKeyPacket(code string, down bool) (winInput, error) {
	var keyboard winKeyboardInput
	switch code {
	case "Pause":
		keyboard.virtualKey = 0x13
	case "PrintScreen":
		keyboard.virtualKey = 0x2C
	case "NumLock":
		keyboard.virtualKey = 0x90
	case "ShiftLeft":
		// Populate explicit VK_LSHIFT + hardware scan code so Windows TSF IMEs
		// (e.g. Microsoft Pinyin, WeType) and DirectInput apps both register Shift.
		keyboard.virtualKey = 0xA0
		keyboard.scan = 0x2a
	case "ShiftRight":
		keyboard.virtualKey = 0xA1
		keyboard.scan = 0x36
	default:
		scan, supported := winScans[code]
		if !supported {
			return winInput{}, fmt.Errorf("unsupported Windows key %q", code)
		}
		keyboard.scan = scan & 0xff
		keyboard.flags = winScanCode
		if scan&0xe000 != 0 {
			keyboard.flags |= winExtended
		}
	}
	if !down {
		keyboard.flags |= winKeyUp
	}
	return winKeyboardPacket(keyboard), nil
}

func winKeyboardPacket(keyboard winKeyboardInput) winInput {
	packet := winInput{kind: winKeyboard}
	*(*winKeyboardInput)(unsafe.Pointer(&packet.data)) = keyboard
	return packet
}

func (n *nativeInput) wheel(event Event) error {
	const unitsPerPixel = 120.0 / 100.0
	var packets []winInput
	if vertical := wheelDelta(-event.DeltaY*unitsPerPixel, &n.wheelY); vertical != 0 {
		packets = append(packets, winInput{kind: winMouse, data: winMouseInput{flags: winVerticalWheel, mouseData: uint32(vertical)}})
	}
	if horizontal := wheelDelta(event.DeltaX*unitsPerPixel, &n.wheelX); horizontal != 0 {
		packets = append(packets, winInput{kind: winMouse, data: winMouseInput{flags: winHorzWheel, mouseData: uint32(horizontal)}})
	}
	return n.send(packets...)
}

func (n *nativeInput) reset() {
	n.wheelX, n.wheelY = 0, 0
}

func (n *nativeInput) sas() error {
	if err := checkServiceSASPolicy(readSoftwareSASGeneration()); err != nil {
		return err
	}
	if n.sendSAS == nil || n.sendSAS.Find() != nil {
		return errors.New("这台 Windows 无法调用发送 Ctrl+Alt+Del 的系统接口")
	}
	_, _, _ = n.sendSAS.Call(0) // FALSE = called from LocalSystem service
	return nil
}

func readSoftwareSASGeneration() (uint64, uint32, error) {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System`, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return 0, 0, err
	}
	defer key.Close()
	return key.GetIntegerValue("SoftwareSASGeneration")
}

func checkServiceSASPolicy(value uint64, valueType uint32, err error) error {
	const hint = "普通锁屏可单击远程画面显示登录界面。如果 Windows 要求 Ctrl+Alt+Del，请联系管理员确认登录策略"
	switch {
	case errors.Is(err, registry.ErrNotExist), errors.Is(err, syscall.ERROR_PATH_NOT_FOUND):
		return errors.New("Windows 未配置允许服务发送 Ctrl+Alt+Del 的策略。" + hint)
	case err != nil:
		return fmt.Errorf("无法读取 Windows 的 Ctrl+Alt+Del 策略（%v）。%s", err, hint)
	case valueType != registry.DWORD || value > 3:
		return errors.New("Windows 的 Ctrl+Alt+Del 策略值无效。" + hint)
	case value == 0 || value == 2: // None, or Ease of Access applications only.
		return errors.New("Windows 登录策略未允许服务发送 Ctrl+Alt+Del。" + hint)
	}
	return nil // Services (1), or services and Ease of Access applications (3).
}

func (n *nativeInput) send(packets ...winInput) error {
	_, err := n.sendBatch(packets)
	return err
}

func (n *nativeInput) sendBatch(packets []winInput) (int, error) {
	if len(packets) == 0 {
		return 0, nil
	}
	// When running under LocalSystem (LinzhuoService), bind the calling thread
	// to the active input desktop (e.g. Winlogon Lock Screen or UAC prompt) so
	// SendInput can unlock Windows and click UAC prompts remotely.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var origDesk, inputDesk uintptr
	if n.openInputDesktop != nil && n.setThreadDesktop != nil && n.getThreadDesktop != nil && n.getCurrentThread != nil {
		const desktopAllAccess = 0x000F01FF
		if h, _, _ := n.openInputDesktop.Call(0, 0, desktopAllAccess); h != 0 {
			tid, _, _ := n.getCurrentThread.Call()
			orig, _, _ := n.getThreadDesktop.Call(tid)
			if orig != 0 && orig != h {
				if ok, _, _ := n.setThreadDesktop.Call(h); ok != 0 {
					origDesk, inputDesk = orig, h
				} else {
					_, _, _ = n.closeDesktop.Call(h)
				}
			} else {
				_, _, _ = n.closeDesktop.Call(h)
			}
		}
	}
	if origDesk != 0 {
		defer func() {
			_, _, _ = n.setThreadDesktop.Call(origDesk)
			_, _, _ = n.closeDesktop.Call(inputDesk)
		}()
	}

	// Reset thread LastError before SendInput because UIPI-rejected SendInput calls
	// do not always update LastError on Windows 10/11, otherwise leaving stale errors
	// from earlier Win32 calls on the locked OS thread.
	if n.setLastError != nil && n.setLastError.Find() == nil {
		_, _, _ = n.setLastError.Call(0)
	}
	sent, _, err := n.sendInput.Call(uintptr(len(packets)), uintptr(unsafe.Pointer(&packets[0])), unsafe.Sizeof(packets[0]))
	if sent != uintptr(len(packets)) {
		if blockErr := inspectForegroundInputBlock(false); blockErr != nil {
			return int(sent), blockErr
		}
		if blockErr := inspectCursorTargetInputBlock(false); blockErr != nil {
			return int(sent), blockErr
		}
		if err == syscall.Errno(0) || errors.Is(err, syscall.ERROR_ACCESS_DENIED) {
			if canHitUIPIWall() {
				return int(sent), fmt.Errorf("%w: SendInput posted %d of %d events", ErrUIPIBlocked, sent, len(packets))
			}
			return int(sent), fmt.Errorf("SendInput posted %d of %d events; Windows may block input to a higher-privilege window", sent, len(packets))
		}
		return int(sent), fmt.Errorf("SendInput posted %d of %d events: %w", sent, len(packets), err)
	}
	return int(sent), nil
}

// PC set 1 scan codes. E0-prefixed keys use KEYEVENTF_EXTENDEDKEY.
var winScans = map[string]uint16{
	"Escape": 0x01, "Digit1": 0x02, "Digit2": 0x03, "Digit3": 0x04,
	"Digit4": 0x05, "Digit5": 0x06, "Digit6": 0x07, "Digit7": 0x08,
	"Digit8": 0x09, "Digit9": 0x0a, "Digit0": 0x0b, "Minus": 0x0c,
	"Equal": 0x0d, "Backspace": 0x0e, "Tab": 0x0f, "KeyQ": 0x10,
	"KeyW": 0x11, "KeyE": 0x12, "KeyR": 0x13, "KeyT": 0x14,
	"KeyY": 0x15, "KeyU": 0x16, "KeyI": 0x17, "KeyO": 0x18,
	"KeyP": 0x19, "BracketLeft": 0x1a, "BracketRight": 0x1b, "Enter": 0x1c,
	"ControlLeft": 0x1d, "KeyA": 0x1e, "KeyS": 0x1f, "KeyD": 0x20,
	"KeyF": 0x21, "KeyG": 0x22, "KeyH": 0x23, "KeyJ": 0x24,
	"KeyK": 0x25, "KeyL": 0x26, "Semicolon": 0x27, "Quote": 0x28,
	"Backquote": 0x29, "ShiftLeft": 0x2a, "Backslash": 0x2b, "KeyZ": 0x2c,
	"KeyX": 0x2d, "KeyC": 0x2e, "KeyV": 0x2f, "KeyB": 0x30,
	"KeyN": 0x31, "KeyM": 0x32, "Comma": 0x33, "Period": 0x34,
	"Slash": 0x35, "ShiftRight": 0x36, "NumpadMultiply": 0x37, "AltLeft": 0x38,
	"Space": 0x39, "CapsLock": 0x3a, "F1": 0x3b, "F2": 0x3c,
	"F3": 0x3d, "F4": 0x3e, "F5": 0x3f, "F6": 0x40,
	"F7": 0x41, "F8": 0x42, "F9": 0x43, "F10": 0x44,
	"ScrollLock": 0x46, "Numpad7": 0x47, "Numpad8": 0x48, "Numpad9": 0x49,
	"NumpadSubtract": 0x4a, "Numpad4": 0x4b, "Numpad5": 0x4c, "Numpad6": 0x4d,
	"NumpadAdd": 0x4e, "Numpad1": 0x4f, "Numpad2": 0x50, "Numpad3": 0x51,
	"Numpad0": 0x52, "NumpadDecimal": 0x53, "IntlBackslash": 0x56, "F11": 0x57,
	"F12": 0x58, "F13": 0x64, "F14": 0x65, "F15": 0x66,
	"F16": 0x67, "F17": 0x68, "F18": 0x69, "F19": 0x6a,
	"F20": 0x6b, "F21": 0x6c, "F22": 0x6d, "F23": 0x6e,
	"F24": 0x76, "IntlRo": 0x73, "IntlYen": 0x7d, "NumpadEnter": 0xe01c,
	"ControlRight": 0xe01d, "NumpadDivide": 0xe035, "AltRight": 0xe038,
	"Home": 0xe047, "ArrowUp": 0xe048, "PageUp": 0xe049, "ArrowLeft": 0xe04b,
	"ArrowRight": 0xe04d, "End": 0xe04f, "ArrowDown": 0xe050, "PageDown": 0xe051,
	"Insert": 0xe052, "Delete": 0xe053, "MetaLeft": 0xe05b, "MetaRight": 0xe05c,
	"ContextMenu": 0xe05d,
}
