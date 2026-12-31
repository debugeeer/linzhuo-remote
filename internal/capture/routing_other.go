//go:build !windows && !darwin

package capture

// PrepareSessionAudio is a no-op outside Windows.
func PrepareSessionAudio() func() { return func() {} }

// RestorePendingAudioRouting is a no-op outside Windows.
func RestorePendingAudioRouting() {}

// EnsurePlaybackOffCable is a no-op outside Windows.
func EnsurePlaybackOffCable() bool { return false }

// SessionAudioActive is always false outside Windows and macOS.
func SessionAudioActive() bool { return false }

// ApplyLiveSpeakerMute is a no-op outside Windows and macOS.
func ApplyLiveSpeakerMute(bool) {}

// HostSpeakerMuteSupported reports whether local speaker auto-mute is supported.
func HostSpeakerMuteSupported() bool { return false }
