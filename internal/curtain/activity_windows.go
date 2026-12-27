package curtain

import "unsafe"

// Windows emits WM_INPUT on activity. The sole response to that notification
// is to interrupt the session. Do not inspect input payloads or suppress the
// ordinary input path. Registrations are per-process, so never take them over.
var (
	registered = u.NewProc("GetRegisteredRawInputDevices")
	register   = u.NewProc("RegisterRawInputDevices")
)

type activityRegistration struct {
	Page, Usage uint16
	Flags       uint32
	Window      uintptr
}

func registrations() ([]activityRegistration, bool) {
	var list [16]activityRegistration
	count := uint32(len(list))
	n, _, _ := registered.Call(uintptr(unsafe.Pointer(&list[0])), uintptr(unsafe.Pointer(&count)), unsafe.Sizeof(list[0]))
	if n > uintptr(len(list)) {
		return nil, false
	}
	return list[:n], true
}

func watchActivity(h uintptr) bool {
	list, ok := registrations()
	if !ok || len(list) != 0 {
		return false
	}
	const sink = 0x100 // RIDEV_INPUTSINK, no RIDEV_NOLEGACY
	devices := [2]activityRegistration{{1, 2, sink, h}, {1, 6, sink, h}}
	result, _, _ := register.Call(uintptr(unsafe.Pointer(&devices[0])), 2, unsafe.Sizeof(devices[0]))
	if result == 0 || !activityRegistered(h) {
		stopActivity(h)
		return false
	}
	return true
}

func activityRegistered(h uintptr) bool {
	list, ok := registrations()
	return ok && coversActivity(list, h)
}

func coversActivity(list []activityRegistration, h uintptr) bool {
	mouse, keyboard := false, false
	for _, d := range list {
		if d.Window == h && d.Page == 1 && d.Flags == 0x100 {
			mouse = mouse || d.Usage == 2
			keyboard = keyboard || d.Usage == 6
		}
	}
	return h != 0 && mouse && keyboard
}

func stopActivity(h uintptr) bool {
	list, ok := registrations()
	if !ok {
		return false
	}
	for _, d := range list {
		if d.Window == h && d.Page == 1 && (d.Usage == 2 || d.Usage == 6) {
			remove := activityRegistration{Page: 1, Usage: d.Usage, Flags: 1} // RIDEV_REMOVE
			if result, _, _ := register.Call(uintptr(unsafe.Pointer(&remove)), 1, unsafe.Sizeof(remove)); result == 0 {
				ok = false
			}
		}
	}
	return ok
}
