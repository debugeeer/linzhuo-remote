//go:build darwin

package capture

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
)

type macAudioRoutingState struct {
	PrevOutputID  uint32  `json:"prevOutputId,omitempty"`
	MutedOutputID uint32  `json:"mutedOutputId,omitempty"`
	WasMuted      bool    `json:"wasMuted,omitempty"`
	UsedVolume    bool    `json:"usedVolume,omitempty"`
	PrevVolume    float32 `json:"prevVolume,omitempty"`
}

var (
	macRoutingMu       sync.Mutex
	macRoutingRefs     int
	macSessionActive   atomic.Bool
	macSavedRouting    *macAudioRoutingState
)

func macAudioRoutingStatePath() string {
	cache, err := os.UserCacheDir()
	if err != nil || cache == "" {
		return ""
	}
	return filepath.Join(cache, "Linzhuo", "audio-routing.json")
}

func saveMacAudioRoutingState(st macAudioRoutingState) {
	p := macAudioRoutingStatePath()
	if p == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(p), 0o700)
	if data, err := json.Marshal(st); err == nil {
		_ = os.WriteFile(p, data, 0o600)
	}
}

func clearMacAudioRoutingState() {
	if p := macAudioRoutingStatePath(); p != "" {
		_ = os.Remove(p)
	}
}

func pickNonCableMacOutput(excludeID uint32) uint32 {
	for _, d := range caListDevices() {
		if d.OutputChannels < 2 || d.ID == excludeID {
			continue
		}
		if _, p := isMacVirtualCableDevice(d); p != 0 {
			continue
		}
		return d.ID
	}
	return 0
}

// SessionAudioActive reports whether a remote session currently manages macOS audio routing.
func SessionAudioActive() bool {
	return macSessionActive.Load()
}

// HostSpeakerMuteSupported reports whether this OS supports muting the host's
// local physical speaker while streaming system audio to a remote viewer.
func HostSpeakerMuteSupported() bool { return true }

func muteMacDefaultOutput(state *macAudioRoutingState) {
	if !AudioAvailable() {
		return
	}
	outID := caGetDefaultOutputDevice()
	if outID == 0 {
		return
	}
	if muted, supported := caGetOutputMute(outID); supported {
		state.MutedOutputID = outID
		state.WasMuted = muted
		if !muted {
			if caSetOutputMute(outID, true) {
				slog.Info("macOS local speaker muted for remote session", "deviceID", outID)
			} else {
				state.MutedOutputID = 0
			}
		}
	} else if vol, ok := caGetOutputVolume(outID); ok && vol > 0.001 {
		state.MutedOutputID = outID
		state.UsedVolume = true
		state.PrevVolume = vol
		if caSetOutputVolume(outID, 0.0) {
			slog.Info("macOS local speaker volume zeroed for remote session", "deviceID", outID)
		} else {
			state.MutedOutputID = 0
		}
	}
}

// ApplyLiveSpeakerMute immediately mutes or unmutes the local Mac speaker
// during an active remote session without disturbing virtual cable routing.
func ApplyLiveSpeakerMute(mute bool) {
	macRoutingMu.Lock()
	defer macRoutingMu.Unlock()
	if macRoutingRefs == 0 || macSavedRouting == nil {
		return
	}
	if !mute {
		if macSavedRouting.MutedOutputID == 0 {
			return
		}
		if macSavedRouting.UsedVolume {
			caSetOutputVolume(macSavedRouting.MutedOutputID, macSavedRouting.PrevVolume)
		} else if !macSavedRouting.WasMuted {
			caSetOutputMute(macSavedRouting.MutedOutputID, false)
		}
		macSavedRouting.MutedOutputID = 0
		macSavedRouting.WasMuted = false
		macSavedRouting.UsedVolume = false
		macSavedRouting.PrevVolume = 0
		if macSavedRouting.PrevOutputID != 0 {
			saveMacAudioRoutingState(*macSavedRouting)
		} else {
			clearMacAudioRoutingState()
		}
		slog.Info("macOS local speaker unmuted live by host setting")
		return
	}
	if macSavedRouting.MutedOutputID != 0 {
		return
	}
	muteMacDefaultOutput(macSavedRouting)
	if macSavedRouting.MutedOutputID != 0 || macSavedRouting.PrevOutputID != 0 {
		saveMacAudioRoutingState(*macSavedRouting)
	}
}

// EnsurePlaybackOffCable moves macOS default output off a virtual loopback cable
// onto a physical speaker/headphone output when available so system audio never
// feeds back into the virtual microphone.
func EnsurePlaybackOffCable() bool {
	info, ok, isDefaultOut, hasOther := probeMacVirtualMic()
	if !ok || !isDefaultOut || !hasOther {
		return false
	}
	if alt := pickNonCableMacOutput(info.deviceID); alt != 0 {
		return caSetDefaultOutputDevice(alt)
	}
	return false
}

// PrepareSessionAudio mutes local Mac speakers during an active remote session
// (ScreenCaptureKit still captures full-volume system audio before hardware mute)
// and restores the exact prior state on disconnect.
func PrepareSessionAudio() func() {
	macRoutingMu.Lock()
	macRoutingRefs++
	if macRoutingRefs == 1 {
		macSessionActive.Store(true)
		state := macAudioRoutingState{}

		// Never leave default output pointing at the virtual mic cable.
		if info, ok, isDefaultOut, hasOther := probeMacVirtualMic(); ok && isDefaultOut && hasOther {
			if alt := pickNonCableMacOutput(info.deviceID); alt != 0 {
				if caSetDefaultOutputDevice(alt) {
					state.PrevOutputID = info.deviceID
				}
			}
		}

		// Mute local speakers only when ScreenCaptureKit system audio is active
		// and the host auto-mute preference is enabled.
		if MuteLocalSpeakerEnabled() {
			muteMacDefaultOutput(&state)
		}

		macSavedRouting = &state
		if state.MutedOutputID != 0 || state.PrevOutputID != 0 {
			saveMacAudioRoutingState(state)
		}
	}
	macRoutingMu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			macRoutingMu.Lock()
			defer macRoutingMu.Unlock()
			if macRoutingRefs > 0 {
				macRoutingRefs--
			}
			if macRoutingRefs > 0 {
				return
			}
			macSessionActive.Store(false)
			if macSavedRouting != nil {
				restoreMacAudioState(*macSavedRouting)
				macSavedRouting = nil
			}
			clearMacAudioRoutingState()
		})
	}
}

func restoreMacAudioState(st macAudioRoutingState) {
	if st.MutedOutputID != 0 {
		if st.UsedVolume {
			caSetOutputVolume(st.MutedOutputID, st.PrevVolume)
		} else if !st.WasMuted {
			caSetOutputMute(st.MutedOutputID, false)
		}
	}
	if st.PrevOutputID != 0 {
		caSetDefaultOutputDevice(st.PrevOutputID)
	}
}

// RestorePendingAudioRouting restores speaker mute left behind if a previous session crashed.
func RestorePendingAudioRouting() {
	p := macAudioRoutingStatePath()
	if p == "" {
		return
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return
	}
	var st macAudioRoutingState
	if json.Unmarshal(data, &st) == nil {
		restoreMacAudioState(st)
	}
	_ = os.Remove(p)
}
