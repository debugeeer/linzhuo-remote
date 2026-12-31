package host

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"lanremote/internal/capture"
	"lanremote/internal/signaling"
)

const audioRoutingPrefFile = "audio-routing-pref.json"

// AudioMuteStatus reports the host's local speaker auto-mute setting and
// whether the current operating system supports automatic speaker muting.
type AudioMuteStatus struct {
	MuteLocalSpeaker bool `json:"muteLocalSpeaker"`
	Supported        bool `json:"supported"`
}

type audioMutePrefDisk struct {
	MuteLocalSpeaker *bool `json:"muteLocalSpeaker"`
}

type audioMutePrefRecord struct {
	MuteLocalSpeaker bool `json:"muteLocalSpeaker"`
}

// LoadAudioMutePref reads audio-routing-pref.json from Linzhuo's config
// directory. Missing, empty, or malformed files safely default to true.
func LoadAudioMutePref() bool {
	path, err := desktopPreferencePath(audioRoutingPrefFile)
	if err != nil {
		return true
	}
	return readAudioMutePrefFile(path)
}

func readAudioMutePrefFile(path string) bool {
	if path == "" {
		return true
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return true
	}
	var disk audioMutePrefDisk
	if json.Unmarshal(data, &disk) != nil || disk.MuteLocalSpeaker == nil {
		return true
	}
	return *disk.MuteLocalSpeaker
}

// SaveAudioMutePref persists muteLocalSpeaker to audio-routing-pref.json (mode
// 0600) in its own dedicated file so access.json schema stays untouched.
func SaveAudioMutePref(mute bool) error {
	path, err := desktopPreferencePath(audioRoutingPrefFile)
	if err != nil {
		return err
	}
	return writeAudioMutePrefFile(path, mute)
}

func writeAudioMutePrefFile(path string, mute bool) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(audioMutePrefRecord{MuteLocalSpeaker: mute})
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, ".audio-routing-pref-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	_ = tmp.Chmod(0o600)
	_, writeErr := tmp.Write(data)
	closeErr := tmp.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	if err := renamePreferenceFile(tmpName, path); err != nil {
		return err
	}
	_ = os.Chmod(path, 0o600)
	return nil
}

// InitAudioMutePref loads the persisted speaker auto-mute preference and
// initializes capture's atomic routing flag before any session connects.
func InitAudioMutePref() bool {
	enabled := LoadAudioMutePref()
	capture.SetMuteLocalSpeaker(enabled)
	return enabled
}

// AudioMutePref returns the active host speaker auto-mute preference. When
// running as the GUI alongside a Windows unattended service, it prefers the
// live service's value and falls back to the local config file.
func (d *Desktop) AudioMutePref(ctx context.Context) AudioMuteStatus {
	_, running := d.serviceState()
	if running && !d.isServiceMode() {
		if status, ok := d.forwardServiceAudioMute(ctx, nil); ok {
			return status
		}
	}
	return AudioMuteStatus{
		MuteLocalSpeaker: LoadAudioMutePref(),
		Supported:        capture.HostSpeakerMuteSupported(),
	}
}

// SetAudioMutePref persists the speaker auto-mute setting, updates capture's
// atomic state, applies live mute/unmute to any active session, and forwards
// the update to a running Windows unattended service when applicable.
func (d *Desktop) SetAudioMutePref(ctx context.Context, mute bool) (AudioMuteStatus, error) {
	if err := SaveAudioMutePref(mute); err != nil {
		return AudioMuteStatus{}, errors.New("无法保存本机扬声器静音设置")
	}
	capture.SetMuteLocalSpeaker(mute)
	capture.ApplyLiveSpeakerMute(mute)

	_, running := d.serviceState()
	if running && !d.isServiceMode() {
		if status, ok := d.forwardServiceAudioMute(ctx, &mute); ok {
			return status, nil
		}
	}
	return AudioMuteStatus{
		MuteLocalSpeaker: mute,
		Supported:        capture.HostSpeakerMuteSupported(),
	}, nil
}

func (d *Desktop) forwardServiceAudioMute(ctx context.Context, next *bool) (AudioMuteStatus, bool) {
	_, _, inv, ok := LocalServiceInvite()
	if !ok {
		return AudioMuteStatus{}, false
	}
	method := http.MethodGet
	var body []byte
	if next != nil {
		method = http.MethodPost
		body, _ = json.Marshal(audioMutePrefRecord{MuteLocalSpeaker: *next})
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://"+inv.Authority()+"/local-audio-mute", bytes.NewReader(body))
	if err != nil {
		return AudioMuteStatus{}, false
	}
	req.Header.Set("Authorization", "Bearer "+inv.Token)
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{
		Timeout: 4 * time.Second,
		Transport: &http.Transport{
			DialContext:       inv.DialContext,
			TLSClientConfig:   inv.TLSConfig(),
			DisableKeepAlives: true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		if next != nil {
			log.Printf("[audio] 同步扬声器静音设置到无人值守服务失败: %v", err)
		}
		return AudioMuteStatus{}, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return AudioMuteStatus{}, false
	}
	var status AudioMuteStatus
	if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&status) != nil {
		return AudioMuteStatus{}, false
	}
	return status, true
}

func (h *host) localServiceAudioMute(w http.ResponseWriter, r *http.Request) {
	source, ok := localRequester(w, r)
	if !ok {
		return
	}
	local := requestLocalAddress(r).Addr().Unmap()
	if !h.options.serviceMode || !local.IsValid() || source.Unmap() != local || !tokenEqual(bearer(r), h.invite.Token) ||
		r.Header.Get("Forwarded") != "" || r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("X-Real-IP") != "" {
		signaling.Error(w, http.StatusForbidden, "仅限本机登记机主管理扬声器静音设置")
		return
	}
	if r.Method == http.MethodPost {
		var req audioMutePrefDisk
		r.Body = http.MaxBytesReader(w, r.Body, 1024)
		if signaling.ReadJSON(w, r, &req) != nil || req.MuteLocalSpeaker == nil {
			signaling.Error(w, http.StatusBadRequest, "扬声器静音参数无效")
			return
		}
		if err := SaveAudioMutePref(*req.MuteLocalSpeaker); err != nil {
			signaling.Error(w, http.StatusConflict, "无法保存扬声器静音设置")
			return
		}
		capture.SetMuteLocalSpeaker(*req.MuteLocalSpeaker)
		capture.ApplyLiveSpeakerMute(*req.MuteLocalSpeaker)
	}
	signaling.JSON(w, http.StatusOK, AudioMuteStatus{
		MuteLocalSpeaker: capture.MuteLocalSpeakerEnabled(),
		Supported:        capture.HostSpeakerMuteSupported(),
	})
}
