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
	"strings"
	"time"

	"lanremote/internal/diag"
	"lanremote/internal/host"
	"lanremote/internal/pairing"
)

// Read only. Never print tokens or raw log lines. Use pinned identities from
// fresh local discovery and the existing owner capability only for this PC.
func inspectLAN(args []string) error {
	flags := flag.NewFlagSet("inspect-lan", flag.ContinueOnError)
	filter := flags.String("target", "", "exact address or name")
	self := flags.Bool("include-self", false, "also query this machine's service")
	if err := flags.Parse(args); err != nil {
		return err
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
			var install []string
			for _, line := range logs.Lines {
				if _, msg, ok := strings.Cut(line, "[install] "); ok {
					if strings.HasPrefix(msg, "before desktop handoff:") || strings.HasPrefix(msg, "已在机主普通会话") || strings.HasPrefix(msg, "机主桌面未启动") || strings.HasPrefix(msg, "无法登记") || strings.HasPrefix(msg, "保留当前桌面") || strings.HasPrefix(msg, "旧版仍在运行") {
						install = append(install, diag.Sanitize(msg))
					}
				}
				if strings.Contains(line, "[viewer-rx]") && strings.Contains(line, "fps=") {
					row["videoReceived"] = true
				}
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
