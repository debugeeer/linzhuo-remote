package capture

import (
	"runtime"
	"sync"
	"testing"
)

func TestMuteLocalSpeakerPreferenceDefaultAndConcurrency(t *testing.T) {
	t.Cleanup(func() { SetMuteLocalSpeaker(true) })

	// Reset to zero state and verify default is true (auto-mute enabled).
	muteLocalSpeakerDisabled.Store(false)
	if !MuteLocalSpeakerEnabled() {
		t.Fatal("MuteLocalSpeakerEnabled() should default to true")
	}

	SetMuteLocalSpeaker(false)
	if MuteLocalSpeakerEnabled() {
		t.Fatal("MuteLocalSpeakerEnabled() should be false after SetMuteLocalSpeaker(false)")
	}

	SetMuteLocalSpeaker(true)
	if !MuteLocalSpeakerEnabled() {
		t.Fatal("MuteLocalSpeakerEnabled() should be true after SetMuteLocalSpeaker(true)")
	}

	// Concurrent readers and writers must remain race-free.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				SetMuteLocalSpeaker((id+j)%2 == 0)
				_ = MuteLocalSpeakerEnabled()
			}
		}(i)
	}
	wg.Wait()
	SetMuteLocalSpeaker(true)

	// ApplyLiveSpeakerMute must be a safe no-op when no session is active.
	ApplyLiveSpeakerMute(false)
	ApplyLiveSpeakerMute(true)

	wantSupported := runtime.GOOS == "windows" || runtime.GOOS == "darwin"
	if got := HostSpeakerMuteSupported(); got != wantSupported {
		t.Fatalf("HostSpeakerMuteSupported() = %v, want %v on %s", got, wantSupported, runtime.GOOS)
	}
}
