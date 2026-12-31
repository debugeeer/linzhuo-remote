package capture

import (
	"context"
	"math"
	"strconv"
	"strings"
	"time"
)

const (
	extendedDisplayWaitTimeout  = 3 * time.Second
	extendedDisplayPollInterval = 120 * time.Millisecond
)

// NormalizeExtendedDisplayTarget clamps a requested extended virtual screen
// resolution to safe even dimensions while preserving aspect ratio when
// scaling into the supported [1280x720 .. 3840x2160] envelope.
func NormalizeExtendedDisplayTarget(target DisplayModeSpec) DisplayModeSpec {
	hz := target.Hz
	if hz <= 0 {
		hz = 60
	} else if hz < 30 {
		hz = 30
	} else if hz > 120 {
		hz = 120
	}
	if target.Width < 640 || target.Height < 480 {
		return DisplayModeSpec{Width: 1920, Height: 1080, Hz: hz}
	}
	w := float64(target.Width)
	h := float64(target.Height)
	if w > 3840 || h > 2160 {
		scale := math.Min(3840.0/w, 2160.0/h)
		w *= scale
		h *= scale
	} else if w < 1280 || h < 720 {
		scale := math.Max(1280.0/w, 720.0/h)
		w *= scale
		h *= scale
	}
	return DisplayModeSpec{
		Width:  clampEven(int(math.Round(w)), 1280, 3840),
		Height: clampEven(int(math.Round(h)), 720, 2160),
		Hz:     hz,
	}
}

func displayIndexOf(d DisplayInfo, fallback int) int {
	if id, err := strconv.Atoi(strings.TrimSpace(d.ID)); err == nil && id >= 0 {
		return id
	}
	return fallback
}

// findNewDisplayIndex identifies a newly attached display by comparing an after
// snapshot of ListDisplays against a before snapshot taken prior to hotplug.
// Returns -1 if no newly added display is present.
func findNewDisplayIndex(before, after []DisplayInfo) int {
	if len(after) == 0 {
		return -1
	}
	beforeNames := make(map[string]bool, len(before))
	beforeIDs := make(map[uint32]bool, len(before))
	for _, d := range before {
		if name := strings.ToLower(strings.TrimSpace(d.DeviceName)); name != "" {
			beforeNames[name] = true
		}
		if d.DisplayID != 0 {
			beforeIDs[d.DisplayID] = true
		}
	}

	candidatePrimary := -1
	candidateSecondary := -1
	for i, d := range after {
		isNew := false
		if name := strings.ToLower(strings.TrimSpace(d.DeviceName)); name != "" {
			isNew = !beforeNames[name]
		} else if d.DisplayID != 0 {
			isNew = !beforeIDs[d.DisplayID]
		}
		if !isNew {
			continue
		}
		idx := displayIndexOf(d, i)
		if !d.Primary {
			candidateSecondary = idx
		} else if candidatePrimary < 0 {
			candidatePrimary = idx
		}
	}
	if candidateSecondary >= 0 {
		return candidateSecondary
	}
	if candidatePrimary >= 0 {
		return candidatePrimary
	}
	if len(after) > len(before) {
		last := len(after) - 1
		return displayIndexOf(after[last], last)
	}
	return -1
}

// findDisplayIndexByID locates the display index matching a CoreGraphics
// displayID inside a ListDisplays snapshot, or -1 if absent.
func findDisplayIndexByID(displays []DisplayInfo, displayID uint32) int {
	if displayID == 0 {
		return -1
	}
	for i, d := range displays {
		if d.DisplayID == displayID {
			return displayIndexOf(d, i)
		}
	}
	return -1
}

func waitForNewDisplayIndex(
	ctx context.Context,
	before []DisplayInfo,
	listFn func() []DisplayInfo,
	timeout, interval time.Duration,
	onNudge func(),
) int {
	if listFn == nil {
		return -1
	}
	if timeout <= 0 {
		timeout = extendedDisplayWaitTimeout
	}
	if interval <= 0 {
		interval = extendedDisplayPollInterval
	}
	start := time.Now()
	deadline := start.Add(timeout)
	nudged := false
	for {
		if ctx.Err() != nil {
			return -1
		}
		after := listFn()
		if idx := findNewDisplayIndex(before, after); idx >= 0 {
			return idx
		}
		if !nudged && onNudge != nil && time.Since(start) >= 900*time.Millisecond {
			nudged = true
			onNudge()
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return -1
		}
		sleep := interval
		if remaining < sleep {
			sleep = remaining
		}
		timer := time.NewTimer(sleep)
		select {
		case <-ctx.Done():
			timer.Stop()
			return -1
		case <-timer.C:
		}
	}
}

func waitForDisplayIndexByID(
	ctx context.Context,
	displayID uint32,
	listFn func() []DisplayInfo,
	timeout, interval time.Duration,
) int {
	if listFn == nil || displayID == 0 {
		return -1
	}
	if timeout <= 0 {
		timeout = extendedDisplayWaitTimeout
	}
	if interval <= 0 {
		interval = extendedDisplayPollInterval
	}
	deadline := time.Now().Add(timeout)
	for {
		if ctx.Err() != nil {
			return -1
		}
		if idx := findDisplayIndexByID(listFn(), displayID); idx >= 0 {
			return idx
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return -1
		}
		sleep := interval
		if remaining < sleep {
			sleep = remaining
		}
		timer := time.NewTimer(sleep)
		select {
		case <-ctx.Done():
			timer.Stop()
			return -1
		case <-timer.C:
		}
	}
}
