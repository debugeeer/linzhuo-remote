package capture

import "sync/atomic"

var muteLocalSpeakerDisabled atomic.Bool

// SetMuteLocalSpeaker controls whether the host automatically mutes its local
// physical speaker while streaming system audio to a remote viewer.
// Defaults to true to prevent echo when multiple computers share a room.
func SetMuteLocalSpeaker(enabled bool) {
	muteLocalSpeakerDisabled.Store(!enabled)
}

// MuteLocalSpeakerEnabled reports whether automatic muting of the host's local
// physical speaker during remote sessions is enabled (default true).
func MuteLocalSpeakerEnabled() bool {
	return !muteLocalSpeakerDisabled.Load()
}
