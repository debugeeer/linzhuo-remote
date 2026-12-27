package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"lanremote/internal/diag"
	"lanremote/internal/host"
	"lanremote/internal/pairing"
)

// Include the launch before an update. Its detached helper can fail after
// the previous process exits. Only report fixed event labels and versions.
var macUpdateEvent = regexp.MustCompile(`=== Linzhuo ([0-9]+\.[0-9]+\.[0-9]+) macOS 启动|=== Linzhuo macOS 退出|\[update\] (?:macOS 新版 v([0-9]+\.[0-9]+\.[0-9]+) 已下载校验完成|已启动 macOS v([0-9]+\.[0-9]+\.[0-9]+) 自动更新|macOS install v([0-9]+\.[0-9]+\.[0-9]+) result=(pending|replacing|authorizing|exit-timeout|replace-failed|authorization-failed|opening|open-failed|confirmed|version-mismatch|read-only|preflight-failed)\b)`)

func macUpdateHistory(lines []string) []string {
	var history []string
	for _, line := range lines {
		parts := macUpdateEvent.FindStringSubmatch(line)
		if len(parts) == 0 {
			continue
		}
		label := "quit"
		switch {
		case parts[1] != "":
			label = "started " + parts[1]
		case parts[2] != "":
			label = "verified " + parts[2]
		case parts[3] != "":
			label = "installer-started " + parts[3]
		case parts[4] != "":
			label = parts[5] + " " + parts[4]
		}
		stamp, _, _ := strings.Cut(strings.TrimPrefix(line, "time="), " ")
		if at, err := time.Parse(time.RFC3339Nano, stamp); err == nil {
			label = at.Format(time.RFC3339) + " " + label
		}
		history = append(history, label)
	}
	return history[max(0, len(history)-8):]
}

// Restrict the trial receipt to fixed event labels for this particular
// process lifetime. Never copy device names, paths, input or display data.
var curtainTrialEvent = regexp.MustCompile(`\[curtain-test\] (ready screens=(?:[1-9]|[12][0-9]|3[0-2])|interrupted reason=(?:activity|hotkey|display|other)|removed result=(?:completed|interrupted|cancelled)|failed reason=(?:affinity|opacity|hotkey|activity|visibility|desktop|layout|cleanup|other)|skipped reason=(?:marker|duplicate|service|owner|desktop|cancelled))\b`)

// Count only fixed diagnostic events in the current process. Do not expose
// device names, audio samples or arbitrary error text from the logs.
var mediaEvents = []struct{ match, label string }{
	{"[mic] 已转发首个主控端语音包", "micReceived"},
	{"[mic] 已开启远端语音输入", "micEnabled"},
	{"[mic] 启动远端语音输入失败", "micFailed"},
	{"[mic] 检测到啸叫回声", "micFeedback"},
	{"[audio] 系统声音采集停止", "soundStopped"},
	{"mic-start sent", "micRequested"},
	{"openSourceMic failed", "micOpenFailed"},
	{"replaceTrack failed", "micTrackFailed"},
	{"mic-error reason=", "micError"},
	{"audio-error:", "soundError"},
	{"audio session ready background=true", "backgroundAudioReady"},
	{"audio session ready background=false", "foregroundAudioReady"},
	{"remote audio packets received", "soundReceived"},
}

// Read only. Never print tokens or raw log lines. Use pinned identities from
// fresh local discovery and the existing owner capability only for this PC.
func inspectLAN(args []string) error {
	flags := flag.NewFlagSet("inspect-lan", flag.ContinueOnError)
	witness := flags.String("seen-id", "", "report whether the node currently sees this device ID prefix")
	filter := flags.String("target", "", "exact address or name")
	self := flags.Bool("include-self", false, "also query this machine's service")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *witness != "" {
		if _, err := hex.DecodeString(*witness); err != nil || len(*witness) < 12 || len(*witness) > 64 {
			return errors.New("invalid device id prefix")
		}
	}
	if flags.NArg() != 0 {
		return errors.New("invalid inspect-lan arguments")
	}
	seen := map[string]bool{}
	inspect := func(name, addr string, inv pairing.Invite, local bool) error {
		if *filter != "" && addr != *filter && !strings.EqualFold(name, *filter) {
			return nil
		}
		id := hex.EncodeToString(inv.Fingerprint[:])
		if seen[id] {
			return nil
		}
		seen[id] = true
		row := map[string]any{"device": name, "address": addr, "id": id[:12], "local": local}
		ctx, cancel := context.WithTimeout(context.Background(), 14*time.Second)
		defer cancel()
		st, err := host.FetchPeerUpdate(ctx, inv, http.MethodGet, false)
		if err != nil {
			row["updateError"] = diag.Sanitize(err.Error())
		} else {
			row["state"], row["current"], row["channel"] = st.State, st.CurrentVersion, st.Channel
			row["runtimeDesktop"], row["runtimeService"] = st.DesktopVersion, st.ServiceVersion
			row["hostState"] = st.HostState
			if st.State == "error" || st.Message != "" {
				row["message"] = diag.Sanitize(st.Message)
			}
			if st.Version != "" {
				row["target"] = st.Version
			}
		}
		logs, err := diag.FetchPeerLogs(ctx, inv, "summary", 350)
		if err != nil {
			row["logsError"] = diag.Sanitize(err.Error())
		} else {
			row["os"], row["arch"], row["version"], row["service"], row["host"], row["activePeer"], row["uptimeSec"], row["logLines"] = logs.OS, logs.Arch, logs.Version, logs.ServiceMode, logs.State, logs.ActivePeer, logs.UptimeSec, len(logs.Lines)
			if logs.Console != nil {
				row["console"], row["imageVersion"], row["receipt"] = logs.Console.State, logs.Console.ImageVersion, logs.Console.RelayAdvertised
				row["relayState"], row["relayCheck"], row["relayRead"] = logs.Console.RelayState, logs.Console.RelayVerification, logs.Console.RelayStatusRead
			}
			row["build"] = logs.BuildID
			if logs.Paste != nil {
				row["paste"] = logs.Paste
			}
			if logs.MicRenderFrames > 0 {
				row["micRenderFrames"], row["micRenderAgeMs"] = logs.MicRenderFrames, logs.MicRenderAgeMS
			}
			switch logs.CurtainCheck {
			case "supported", "lock-unavailable", "unavailable":
				row["curtainCheck"], row["curtainOptIn"] = logs.CurtainCheck, logs.CurtainOptIn
			}
			if logs.OS == "darwin" {
				row["appHistory"] = macUpdateHistory(logs.Lines)
				if logs.Relay != nil {
					relay := logs.Relay.Safe()
					row["relayState"], row["relayCheck"] = relay.State, relay.Verification
					if relay.Change != "" {
						row["relayChange"] = relay.Change
					}
				}
			}
			if *witness != "" {
				row["seenByPeer"] = false
				for _, p := range logs.Peers {
					if strings.HasPrefix(p.Fingerprint, strings.ToLower(*witness)) || strings.HasPrefix(p.ID, strings.ToLower(*witness)) {
						row["seenByPeer"] = true
						break
					}
				}
			}
			var install, curtainTest []string
			now, _ := time.Parse(time.RFC3339, logs.Now)
			ready := 0
			media := make(map[string]int)
			for _, line := range logs.Lines {
				stamp, _, _ := strings.Cut(strings.TrimPrefix(line, "time="), " ")
				at, err := time.Parse(time.RFC3339Nano, stamp)
				if err != nil || at.Before(now.Add(-time.Duration(logs.UptimeSec+1)*time.Second)) || at.After(now.Add(2*time.Second)) {
					continue
				}
				for _, event := range mediaEvents {
					if strings.Contains(line, event.match) {
						media[event.label]++
						break
					}
				}
				if event := curtainTrialEvent.FindStringSubmatch(line); len(event) == 2 {
					curtainTest = append(curtainTest, event[1])
				}
				if strings.Contains(line, "first frame and control ready") {
					ready++
				}
				if _, msg, ok := strings.Cut(line, "[install] "); ok {
					if strings.HasPrefix(msg, "before desktop handoff:") || strings.HasPrefix(msg, "已在机主普通会话") || strings.HasPrefix(msg, "机主桌面未启动") || strings.HasPrefix(msg, "无法登记") || strings.HasPrefix(msg, "保留当前桌面") || strings.HasPrefix(msg, "旧版仍在运行") {
						install = append(install, diag.Sanitize(strings.TrimSuffix(msg, "\"")))
					}
				}
				if strings.Contains(line, "[viewer-rx]") && now.Sub(at) < 20*time.Second {
					for _, field := range strings.Fields(line) {
						if raw, ok := strings.CutPrefix(field, "fps="); ok {
							if fps, err := strconv.Atoi(raw); err == nil && fps >= 0 {
								row["recentViewerFPS"] = fps
							}
						}
					}
				}
			}
			if len(curtainTest) != 0 {
				row["curtainTest"] = curtainTest[max(0, len(curtainTest)-5):]
			}
			if len(media) > 0 {
				row["media"] = media
			}
			if ready > 0 {
				row["reconnectReceipts"] = ready
			}
			if len(install) > 0 {
				row["installEvents"] = install[max(0, len(install)-4):]
			}
		}
		return json.NewEncoder(os.Stdout).Encode(row)
	}
	if *self {
		if name, addr, inv, ok := host.LocalServiceInvite(); ok {
			if err := inspect(name, addr, inv, true); err != nil {
				return err
			}
		} else {
			fmt.Fprintln(os.Stderr, "本机服务未授权或回执已过期")
		}
	}
	for _, path := range []string{diag.ServicePeersSnapshotPath(), diag.PeersSnapshotPath()} {
		s, err := diag.ReadPeersSnapshot(path)
		if err != nil || time.Since(s.UpdatedAt) > 2*time.Minute || time.Since(s.UpdatedAt) < -10*time.Second {
			continue
		}
		for _, peer := range s.Peers {
			inv, err := diag.PeerInvite(peer.Address, peer.Fingerprint)
			if err != nil {
				continue
			}
			if err = inspect(peer.Name, peer.Address, inv, false); err != nil {
				return err
			}
		}
	}
	if len(seen) == 0 {
		return errors.New("没有匹配的近期设备回执")
	}
	return nil
}
