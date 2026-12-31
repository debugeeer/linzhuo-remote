//go:build windows

package capture

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"github.com/go-ole/go-ole"
	"github.com/moutend/go-wca/pkg/wca"
)

// audioRoutingState records every change made for a remote session so it can
// be undone at disconnect, or on the next start if Linzhuo was killed.
type audioRoutingState struct {
	OwnerPID       int    `json:"ownerPid,omitempty"`
	PrevConsole    string `json:"prevConsole,omitempty"`
	PrevMultimedia string `json:"prevMultimedia,omitempty"`
	PrevComm       string `json:"prevComm,omitempty"`
	SinkID         string `json:"sinkId,omitempty"`
	MutedID        string `json:"mutedId,omitempty"`
	SpeakerID      string `json:"speakerId,omitempty"`
	WasMuted       bool   `json:"wasMuted,omitempty"`
}

// HostSpeakerMuteSupported reports whether this OS supports muting the host's
// local physical speaker while streaming system audio to a remote viewer.
func HostSpeakerMuteSupported() bool { return true }

var (
	routingMu          sync.Mutex
	activeRoutingState *audioRoutingState
	sessionAudioCount  int
)

// SessionAudioActive reports whether a remote session currently owns audio routing.
func SessionAudioActive() bool {
	routingMu.Lock()
	defer routingMu.Unlock()
	return sessionAudioCount > 0
}

func routingStatePath() string {
	cache, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(cache, "Linzhuo", "audio-routing.json")
}

func onCOMThread(fn func(*wca.IMMDeviceEnumerator)) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		if err := coInitMultithreaded(); err != nil {
			return
		}
		defer ole.CoUninitialize()
		var enumerator *wca.IMMDeviceEnumerator
		if err := wca.CoCreateInstance(wca.CLSID_MMDeviceEnumerator, 0, 1, wca.IID_IMMDeviceEnumerator, &enumerator); err != nil {
			return
		}
		defer enumerator.Release()
		fn(enumerator)
	}()
	<-done
}

// PrepareSessionAudio routes host audio the way dedicated remote desktop tools
// do while a controller is connected:
//   - system sound plays into a real speaker that is muted locally, and is
//     loopback-captured and sent to the controller's speakers;
//   - the virtual cable is reserved for the controller's microphone, so host
//     playback never mixes into the remote voice input (no echo or howling).
//
// The returned function restores the previous default device and mute state.
func PrepareSessionAudio() func() {
	routingMu.Lock()
	defer routingMu.Unlock()
	if sessionAudioCount == 0 {
		restorePendingLocked()
		var state audioRoutingState
		onCOMThread(func(en *wca.IMMDeviceEnumerator) {
			state = applySessionRouting(en)
		})
		stateCopy := state
		activeRoutingState = &stateCopy
	}
	sessionAudioCount++
	var once sync.Once
	return func() {
		once.Do(func() {
			routingMu.Lock()
			defer routingMu.Unlock()
			if sessionAudioCount > 0 {
				sessionAudioCount--
			}
			if sessionAudioCount > 0 {
				return
			}
			statePtr := activeRoutingState
			activeRoutingState = nil
			if statePtr != nil && (statePtr.SinkID != "" || statePtr.MutedID != "") {
				state := *statePtr
				onCOMThread(func(en *wca.IMMDeviceEnumerator) { undoRouting(en, state) })
				if path := routingStatePath(); path != "" {
					_ = os.Remove(path)
				}
			}
		})
	}
}

// EnsurePlaybackOffCable re-applies session playback routing if Windows or
// another application switched the default playback device back to the virtual
// mic cable during an active session.
func EnsurePlaybackOffCable() bool {
	routingMu.Lock()
	defer routingMu.Unlock()
	moved := false
	onCOMThread(func(en *wca.IMMDeviceEnumerator) {
		renders := listEndpoints(en, wca.ERender)
		info, ok := matchVirtualMicPair(renders, listEndpoints(en, wca.ECapture))
		if !ok || !cableIsDefaultPlayback(en, info) {
			return
		}
		sink := pickSessionSink(renders, info.RenderID)
		if sink == "" {
			return
		}
		prevConsole := defaultEndpointID(en, wca.ERender, wca.EConsole)
		prevMultimedia := defaultEndpointID(en, wca.ERender, wca.EMultimedia)
		prevComm := defaultEndpointID(en, wca.ERender, wca.ECommunications)
		if err := setDefaultEndpointRoles(sink, wca.EConsole, wca.EMultimedia, wca.ECommunications); err != nil {
			slog.Warn("could not move system sound back off the virtual mic cable", "err", err)
			return
		}
		moved = true
		if activeRoutingState != nil {
			if activeRoutingState.SinkID == "" {
				activeRoutingState.OwnerPID = os.Getpid()
				activeRoutingState.PrevConsole = prevConsole
				activeRoutingState.PrevMultimedia = prevMultimedia
				activeRoutingState.PrevComm = prevComm
			}
			activeRoutingState.SinkID = sink
			activeRoutingState.SpeakerID = sink
			activeRoutingState.WasMuted = endpointMuted(en, sink)
			if MuteLocalSpeakerEnabled() && !activeRoutingState.WasMuted {
				if setEndpointMute(en, sink, true) == nil {
					activeRoutingState.MutedID = sink
				}
			}
			saveRoutingState(*activeRoutingState)
		}
		slog.Info("session audio: moved system sound back off the virtual mic cable", "sink", endpointName(renders, sink))
	})
	return moved
}

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	if pid == os.Getpid() {
		return true
	}
	const queryLimitedInfo = 0x1000
	h, err := syscall.OpenProcess(queryLimitedInfo, false, uint32(pid))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	var code uint32
	if err := syscall.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	const stillActive = 259
	return code == stillActive
}

// RestorePendingAudioRouting undoes routing left behind by a crashed session.
func RestorePendingAudioRouting() {
	routingMu.Lock()
	defer routingMu.Unlock()
	restorePendingLocked()
}

func restorePendingLocked() {
	path := routingStatePath()
	if path == "" {
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var state audioRoutingState
	if json.Unmarshal(data, &state) == nil {
		// Never undo routing that belongs to another live Linzhuo process.
		if state.OwnerPID != 0 && state.OwnerPID != os.Getpid() && processAlive(state.OwnerPID) {
			return
		}
		onCOMThread(func(en *wca.IMMDeviceEnumerator) { undoRouting(en, state) })
		slog.Info("restored audio routing from an interrupted session")
	}
	_ = os.Remove(path)
}

func saveRoutingState(state audioRoutingState) {
	path := routingStatePath()
	if path == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	if data, err := json.Marshal(state); err == nil {
		_ = os.WriteFile(path, data, 0o600)
	}
}

// ApplyLiveSpeakerMute immediately mutes or unmutes the host's local physical
// speaker when a remote session is currently active, while preserving virtual
// cable separation and ensuring original state is restored on disconnect.
func ApplyLiveSpeakerMute(mute bool) {
	routingMu.Lock()
	defer routingMu.Unlock()
	if sessionAudioCount == 0 || activeRoutingState == nil {
		return
	}
	onCOMThread(func(en *wca.IMMDeviceEnumerator) {
		if !mute {
			if activeRoutingState.MutedID == "" {
				return
			}
			if err := setEndpointMute(en, activeRoutingState.MutedID, false); err == nil {
				slog.Info("session audio: host speaker unmuted live by host setting")
			}
			activeRoutingState.MutedID = ""
			if activeRoutingState.SinkID != "" {
				saveRoutingState(*activeRoutingState)
			} else if path := routingStatePath(); path != "" {
				_ = os.Remove(path)
			}
			return
		}
		if activeRoutingState.MutedID != "" {
			return
		}
		renders := listEndpoints(en, wca.ERender)
		target := activeRoutingState.SpeakerID
		if target == "" {
			target = activeRoutingState.SinkID
		}
		if target == "" {
			defID := defaultEndpointID(en, wca.ERender, wca.EConsole)
			if info, ok := matchVirtualMicPair(renders, listEndpoints(en, wca.ECapture)); ok && strings.EqualFold(defID, info.RenderID) {
				target = pickSessionSink(renders, info.RenderID)
			} else {
				target = defID
			}
		}
		if target == "" || endpointMuted(en, target) {
			return
		}
		activeRoutingState.OwnerPID = os.Getpid()
		activeRoutingState.SpeakerID = target
		activeRoutingState.MutedID = target
		saveRoutingState(*activeRoutingState)
		if err := setEndpointMute(en, target, true); err != nil {
			activeRoutingState.MutedID = ""
			if activeRoutingState.SinkID != "" {
				saveRoutingState(*activeRoutingState)
			} else if path := routingStatePath(); path != "" {
				_ = os.Remove(path)
			}
			return
		}
		slog.Info("session audio: host speaker muted live by host setting", "speaker", endpointName(renders, target))
	})
}

func applySessionRouting(en *wca.IMMDeviceEnumerator) audioRoutingState {
	state := audioRoutingState{
		OwnerPID:       os.Getpid(),
		PrevConsole:    defaultEndpointID(en, wca.ERender, wca.EConsole),
		PrevMultimedia: defaultEndpointID(en, wca.ERender, wca.EMultimedia),
		PrevComm:       defaultEndpointID(en, wca.ERender, wca.ECommunications),
	}
	renders := listEndpoints(en, wca.ERender)
	sink := state.PrevConsole
	if info, ok := matchVirtualMicPair(renders, listEndpoints(en, wca.ECapture)); ok && cableIsDefaultPlayback(en, info) {
		if alt := pickSessionSink(renders, info.RenderID); alt != "" {
			sink = alt
			state.SinkID = alt
		} else {
			sink = ""
		}
	}
	state.SpeakerID = sink
	if sink != "" {
		state.WasMuted = endpointMuted(en, sink)
		if MuteLocalSpeakerEnabled() && !state.WasMuted {
			state.MutedID = sink
		}
	}
	if state.SinkID == "" && state.MutedID == "" {
		return state
	}
	// Persist the plan before touching anything so a crash can still restore.
	saveRoutingState(state)
	if state.SinkID != "" {
		if err := setDefaultEndpointRoles(state.SinkID, wca.EConsole, wca.EMultimedia, wca.ECommunications); err != nil {
			slog.Warn("could not move system sound off the virtual mic cable", "err", err)
			state.SinkID = ""
		} else {
			slog.Info("session audio: system sound moved off the virtual mic cable", "sink", endpointName(renders, state.SinkID))
		}
	}
	if state.MutedID != "" {
		if err := setEndpointMute(en, state.MutedID, true); err != nil {
			state.MutedID = ""
		} else {
			slog.Info("session audio: host speaker muted locally while sound streams to the controller", "speaker", endpointName(renders, state.MutedID))
		}
	}
	saveRoutingState(state)
	return state
}

func undoRouting(en *wca.IMMDeviceEnumerator, state audioRoutingState) {
	if state.MutedID != "" {
		_ = setEndpointMute(en, state.MutedID, false)
	}
	if state.SinkID == "" {
		return
	}
	// Only put defaults back if the user did not pick something else meanwhile.
	restore := func(prev string, role uint32) {
		if prev != "" && strings.EqualFold(defaultEndpointID(en, wca.ERender, role), state.SinkID) {
			_ = setDefaultEndpointRoles(prev, role)
		}
	}
	restore(state.PrevConsole, wca.EConsole)
	restore(state.PrevMultimedia, wca.EMultimedia)
	restore(state.PrevComm, wca.ECommunications)
}

// pickSessionSink chooses a playback device for host system sound while the
// virtual cable carries the controller's voice: prefer real hardware, then
// other virtual speakers, never another virtual cable.
func pickSessionSink(renders []wasapiEndpointDesc, cableRenderID string) string {
	best, bestScore := "", 0
	for _, ep := range renders {
		if strings.EqualFold(ep.id, cableRenderID) {
			continue
		}
		name := strings.ToLower(ep.name)
		if strings.Contains(name, "vb-audio") || strings.Contains(name, "virtual audio cable") || strings.Contains(name, "cable") {
			continue
		}
		score := 3
		if strings.Contains(name, "virtual") || strings.Contains(name, "虚拟") {
			score = 1
		}
		if score > bestScore {
			best, bestScore = ep.id, score
		}
	}
	return best
}

func endpointName(list []wasapiEndpointDesc, id string) string {
	for _, ep := range list {
		if strings.EqualFold(ep.id, id) {
			return ep.name
		}
	}
	return id
}

func endpointVolume(en *wca.IMMDeviceEnumerator, id string) (*wca.IAudioEndpointVolume, func()) {
	dev, err := getDeviceByID(en, wca.ERender, id)
	if err != nil {
		return nil, func() {}
	}
	var vol *wca.IAudioEndpointVolume
	if err := dev.Activate(wca.IID_IAudioEndpointVolume, 1, nil, &vol); err != nil || vol == nil {
		dev.Release()
		return nil, func() {}
	}
	return vol, func() { vol.Release(); dev.Release() }
}

func endpointMuted(en *wca.IMMDeviceEnumerator, id string) bool {
	vol, release := endpointVolume(en, id)
	defer release()
	if vol == nil {
		return false
	}
	// go-wca's GetMute writes a 4-byte Windows BOOL through a 1-byte Go bool
	// and corrupts the stack, so call the vtable directly with an int32.
	var muted int32
	hr, _, _ := syscall.SyscallN(vol.VTable().GetMute, uintptr(unsafe.Pointer(vol)), uintptr(unsafe.Pointer(&muted)))
	return int32(hr) >= 0 && muted != 0
}

func setEndpointMute(en *wca.IMMDeviceEnumerator, id string, mute bool) error {
	vol, release := endpointVolume(en, id)
	defer release()
	if vol == nil {
		return os.ErrNotExist
	}
	return vol.SetMute(mute, nil)
}
