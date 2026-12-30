package capture

import (
	"fmt"
	"strconv"
	"strings"
)

// DXGIOutputInfo describes one active desktop output exposed by a DXGI adapter.
type DXGIOutputInfo struct {
	AdapterIndex int
	OutputIndex  int
	AdapterName  string
	DeviceName   string
	VendorID     uint32
	Software     bool
	Attached     bool
	Left         int
	Top          int
	Right        int
	Bottom       int
	Width        int // Physical pixel width from EnumDisplaySettingsW (or rect fallback)
	Height       int // Physical pixel height from EnumDisplaySettingsW (or rect fallback)
}

// DXGIAdapterInfo describes one DXGI adapter and its enumerated outputs.
type DXGIAdapterInfo struct {
	Index    int
	Name     string
	VendorID uint32
	Software bool
	Outputs  []DXGIOutputInfo
}

// OrderDXGIOutputs returns attached DXGI outputs in Linzhuo's deterministic
// display order (primary hardware first, then remaining hardware, then primary
// software, then other software). Index 0 corresponds to display "0".
func OrderDXGIOutputs(outputs []DXGIOutputInfo) []DXGIOutputInfo {
	var attached []DXGIOutputInfo
	for _, o := range outputs {
		if o.Attached {
			attached = append(attached, o)
		}
	}
	if len(attached) == 0 {
		return nil
	}
	ordered := make([]DXGIOutputInfo, 0, len(attached))
	rank := func(o DXGIOutputInfo) int {
		primary := o.Left == 0 && o.Top == 0
		switch {
		case !o.Software && primary:
			return 0
		case !o.Software:
			return 1
		case primary:
			return 2
		default:
			return 3
		}
	}
	for r := 0; r <= 3; r++ {
		for _, o := range attached {
			if rank(o) == r {
				ordered = append(ordered, o)
			}
		}
	}
	return ordered
}

// selectDXGIOutput orders attached DXGI outputs (primary hardware display first,
// then remaining hardware displays, then software displays) and picks the entry
// matching displayIndex ("0" = primary).
func selectDXGIOutput(outputs []DXGIOutputInfo, display string) (DXGIOutputInfo, bool) {
	ordered := OrderDXGIOutputs(outputs)
	if len(ordered) == 0 {
		return DXGIOutputInfo{}, false
	}

	idx := 0
	if n, err := strconv.Atoi(strings.TrimSpace(display)); err == nil && n >= 0 {
		idx = n
	}
	if idx >= len(ordered) {
		idx = 0
	}
	return ordered[idx], true
}

// dxgiVendorFromID converts a PCI vendor ID to Linzhuo's GPU vendor key.
func dxgiVendorFromID(vendorID uint32, name string, software bool) string {
	if software {
		return "software"
	}
	switch vendorID {
	case 0x10DE:
		return "nvidia"
	case 0x1002, 0x1022:
		return "amd"
	case 0x8086:
		return "intel"
	case 0x1414:
		return "software"
	default:
		return classifyGPUVendor(name)
	}
}

func classifyGPUVendor(name string) string {
	low := strings.ToLower(name)
	switch {
	case strings.Contains(low, "nvidia"), strings.Contains(low, "geforce"), strings.Contains(low, "quadro"), strings.Contains(low, "rtx"):
		return "nvidia"
	case strings.Contains(low, "amd"), strings.Contains(low, "radeon"):
		return "amd"
	case strings.Contains(low, "intel"):
		return "intel"
	case strings.Contains(low, "microsoft basic"), strings.Contains(low, "microsoft remote display"), strings.Contains(low, "rdpdd"), strings.Contains(low, "llvmpipe"):
		return "software"
	default:
		return ""
	}
}

// formatDXGISummary returns a compact single-line summary of DXGI outputs (or
// adapter count when zero outputs are attached) for diagnostics logs.
func formatDXGISummary(adapters []DXGIAdapterInfo) string {
	if len(adapters) == 0 {
		return ""
	}
	var outs []string
	for _, a := range adapters {
		for _, o := range a.Outputs {
			if !o.Attached {
				continue
			}
			w, h := o.Width, o.Height
			if w <= 0 || h <= 0 {
				w = o.Right - o.Left
				h = o.Bottom - o.Top
			}
			tag := fmt.Sprintf("a%d:o%d(%s,%dx%d,%s)", o.AdapterIndex, o.OutputIndex, o.DeviceName, w, h, a.Name)
			if o.Software {
				tag += "[sw]"
			}
			outs = append(outs, tag)
		}
	}
	if len(outs) > 0 {
		return "[" + strings.Join(outs, "; ") + "]"
	}
	var names []string
	for _, a := range adapters {
		if a.Name != "" {
			names = append(names, fmt.Sprintf("a%d:%s", a.Index, a.Name))
		}
	}
	if len(names) == 0 {
		return fmt.Sprintf("none(adapters=%d)", len(adapters))
	}
	return fmt.Sprintf("none(%s)", strings.Join(names, "; "))
}
