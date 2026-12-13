package capture

import (
	"strconv"
	"strings"
)

// classifyMacHardware maps macOS CPU architecture, brand string, and physical
// core count to a VideoToolbox H.264 performance tier used by auto quality
// selection:
//   - "apple": Apple Silicon (M1/M2/M3/M4 dedicated Media Engine)
//   - "macos-mid": 4+ core 8th-gen (Coffee Lake, 2018+) or newer Intel Mac / Xeon W
//     (sustains 2560x1600@60fps; 4K Retina exceeds 60fps budget)
//   - "macos-low": older (<= 7th-gen, including 2016/2017 4-core Skylake/Kaby Lake)
//     or <= 2-core / Core m Intel Mac (stays at smooth 1080p60)
//   - "macos": unknown fallback when hardware sysctl info is unavailable
func classifyMacHardware(arch, cpuBrand string, physicalCPUs int) string {
	low := strings.ToLower(strings.TrimSpace(cpuBrand))
	if arch == "arm64" || strings.Contains(low, "apple") {
		return "apple"
	}
	if low == "" && physicalCPUs <= 0 {
		return "macos"
	}
	// Dual-core and ultra-low-power Core m Macs stay at 1080p for steady 60fps.
	if (physicalCPUs > 0 && physicalCPUs <= 2) || isIntelCoreM(low) {
		return "macos-low"
	}
	// Workstation Xeon Macs: 2017 iMac Pro / 2019 Mac Pro (Xeon W) easily drive
	// 2.5K60, while 2013 Mac Pro (Xeon E5 v2, Ivy Bridge, no QuickSync) stays 1080p.
	if strings.Contains(low, "xeon") {
		if strings.Contains(low, "w-") || strings.Contains(low, " w ") {
			return "macos-mid"
		}
		return "macos-low"
	}
	if gen := parseIntelCoreGen(low); gen > 0 {
		if gen >= 8 && (physicalCPUs == 0 || physicalCPUs >= 4) {
			return "macos-mid"
		}
		return "macos-low"
	}
	if physicalCPUs >= 6 {
		return "macos-mid"
	}
	return "macos-low"
}

func isIntelCoreM(lowerBrand string) bool {
	return strings.Contains(lowerBrand, "core(tm) m") ||
		strings.Contains(lowerBrand, " m3-") ||
		strings.Contains(lowerBrand, " m5-") ||
		strings.Contains(lowerBrand, " m7-")
}

// parseIntelCoreGen extracts the Intel Core generation (e.g. 6 from "i7-6700HQ",
// 10 from "i5-1038NG7" or "i9-10910"). Returns 0 when not recognized.
func parseIntelCoreGen(lowerBrand string) int {
	for _, prefix := range []string{"i9-", "i7-", "i5-", "i3-"} {
		idx := strings.Index(lowerBrand, prefix)
		if idx < 0 {
			continue
		}
		rest := lowerBrand[idx+len(prefix):]
		end := 0
		for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
			end++
		}
		digits := rest[:end]
		switch len(digits) {
		case 3:
			return 1
		case 4:
			// 10th-gen Ice Lake mobile Mac SKUs (e.g. i5-1030NG7, i5-1038NG7,
			// i7-1068NG7, i3-1000NG4) use four digits starting with "10".
			if strings.HasPrefix(digits, "10") {
				return 10
			}
			if gen, err := strconv.Atoi(digits[:1]); err == nil {
				return gen
			}
		case 5:
			if gen, err := strconv.Atoi(digits[:2]); err == nil {
				return gen
			}
		}
	}
	return 0
}
