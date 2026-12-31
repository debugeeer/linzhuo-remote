package host

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"lanremote/internal/capture"
)

func isolateAudioPrefProfile(t *testing.T) {
	t.Helper()
	root := t.TempDir()
	for _, name := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "APPDATA", "LOCALAPPDATA", "ProgramData"} {
		t.Setenv(name, filepath.Join(root, name))
	}
	t.Cleanup(func() { capture.SetMuteLocalSpeaker(true) })
}

func TestAudioMutePrefPersistenceAndAccessIsolation(t *testing.T) {
	isolateAudioPrefProfile(t)

	// Absent file defaults cleanly to true.
	if !LoadAudioMutePref() {
		t.Fatal("LoadAudioMutePref() should default to true when file is absent")
	}
	if !InitAudioMutePref() || !capture.MuteLocalSpeakerEnabled() {
		t.Fatal("InitAudioMutePref() should initialize capture speaker mute to true by default")
	}

	// Saving false persists audio-routing-pref.json without touching access.json.
	if err := SaveAudioMutePref(false); err != nil {
		t.Fatalf("SaveAudioMutePref(false): %v", err)
	}
	if LoadAudioMutePref() {
		t.Fatal("LoadAudioMutePref() = true after SaveAudioMutePref(false)")
	}
	if InitAudioMutePref() || capture.MuteLocalSpeakerEnabled() {
		t.Fatal("InitAudioMutePref() should load persisted false value into capture")
	}

	prefPath, err := desktopPreferencePath(audioRoutingPrefFile)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(prefPath)
	if err != nil {
		t.Fatalf("expected %s to exist: %v", prefPath, err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("invalid JSON in %s: %v", prefPath, err)
	}
	if got, ok := parsed["muteLocalSpeaker"].(bool); !ok || got {
		t.Fatalf("unexpected JSON content in %s: %s", prefPath, string(raw))
	}
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(prefPath); err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("audio-routing-pref.json mode = %v (err=%v), want 0600", info.Mode().Perm(), err)
		}
	}

	// Confirm access.json was never touched and access policy parser remains valid.
	accessPath, err := desktopPreferencePath("access.json")
	if err == nil {
		if _, statErr := os.Stat(accessPath); !os.IsNotExist(statErr) {
			t.Fatalf("SaveAudioMutePref must never create or touch access.json (statErr=%v)", statErr)
		}
	}
	ps := newPolicyStore(false)
	if ps.read().Invalid {
		t.Fatal("access policy store must stay valid alongside audio-routing-pref.json")
	}

	// Malformed or empty JSON files safely fall back to true.
	for _, bad := range []string{"", "{}", "not-json", `{"muteLocalSpeaker":null}`} {
		if err := os.WriteFile(prefPath, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if !LoadAudioMutePref() {
			t.Fatalf("LoadAudioMutePref() for %q = false, want default true", bad)
		}
	}

	// Desktop startup loads persisted preference and SetAudioMutePref updates both disk and capture.
	if err := SaveAudioMutePref(false); err != nil {
		t.Fatal(err)
	}
	capture.SetMuteLocalSpeaker(true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d := NewDesktop(ctx)
	defer d.Close()
	if capture.MuteLocalSpeakerEnabled() {
		t.Fatal("NewDesktop must load persisted muteLocalSpeaker=false on startup")
	}
	st := d.AudioMutePref(ctx)
	if st.MuteLocalSpeaker {
		t.Fatalf("Desktop.AudioMutePref = %+v, want MuteLocalSpeaker=false", st)
	}

	updated, err := d.SetAudioMutePref(ctx, true)
	if err != nil {
		t.Fatalf("SetAudioMutePref(true): %v", err)
	}
	if !updated.MuteLocalSpeaker || !capture.MuteLocalSpeakerEnabled() || !LoadAudioMutePref() {
		t.Fatalf("SetAudioMutePref(true) did not persist/apply: %+v", updated)
	}
}
