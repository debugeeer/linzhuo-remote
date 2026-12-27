package main

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"lanremote/internal/diag"
	"lanremote/internal/host"
	"lanremote/internal/netinfo"
	"lanremote/internal/pairing"
)

type lanTarget struct {
	name    string
	address string
	invite  pairing.Invite
}

func runServeLAN(args []string) error {
	flags := flag.NewFlagSet("serve-lan", flag.ContinueOnError)
	keyFile := flags.String("key", "", "path to the Ed25519 private signing key")
	version := flags.String("version", "", "release version (X.Y.Z)")
	setupFile := flags.String("setup", "", "Windows setup.exe path")
	binFile := flags.String("bin", "", "Windows Linzhuo.exe path for service updates")
	macZipFile := flags.String("mac-zip", "", "macOS universal .zip path")
	arch := flags.String("arch", "amd64", "target architecture (amd64 or 386)")
	notes := flags.String("notes", "局域网本地测试更新", "release notes")
	targetFilter := flags.String("target", "", "comma-separated exact names, addresses or IPs")
	expectID := flags.String("expect-id", "", "require a single target with this device ID prefix (12 or more hexadecimal digits)")
	includeSelf := flags.Bool("include-self", false, "also trigger update on this machine")
	port := flags.Int("port", 0, "optional TCP port (default random ephemeral port)")
	hold := flags.Duration("hold", 90*time.Second, "how long to keep serving after triggering updates")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *keyFile == "" || *version == "" || (*setupFile == "" && *binFile == "" && *macZipFile == "") {
		return errors.New("usage: linzhuo-release serve-lan -key <key.pem> -version <X.Y.Z> [-setup <setup.exe>] [-bin <Linzhuo.exe>] [-mac-zip <macos.zip>] [-target <name|ip>]")
	}
	if !releaseVersion.MatchString(*version) {
		return errors.New("release versions must use X.Y.Z")
	}
	key, err := readKey(*keyFile)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	nic, ok := netinfo.Preferred(ctx)
	if !ok || !nic.Addr.IsValid() || !pairing.IsLocal(nic.Addr) {
		return errors.New("未找到可用的局域网私有 IP 地址")
	}
	listenAddr := net.JoinHostPort(nic.Addr.String(), fmt.Sprintf("%d", *port))
	ln, err := net.Listen("tcp4", listenAddr)
	if err != nil {
		return fmt.Errorf("无法监听局域网测试更新端口 %s: %w", listenAddr, err)
	}
	defer ln.Close()

	actualPort := ln.Addr().(*net.TCPAddr).Port
	baseURL := fmt.Sprintf("http://%s:%d", nic.Addr.String(), actualPort)

	manifests := make(map[string][]byte)
	downloads := make(map[string]string)

	if *setupFile != "" {
		name := filepath.Base(*setupFile)
		data, err := signBytes(key, *version, *setupFile, baseURL+"/downloads/"+name, *notes)
		if err != nil {
			return fmt.Errorf("签名安装包失败: %w", err)
		}
		manifests["/updates/windows-"+*arch+".json"] = data
		downloads["/downloads/"+name] = *setupFile
	}
	if *binFile != "" {
		name := filepath.Base(*binFile)
		data, err := signBytes(key, *version, *binFile, baseURL+"/downloads/"+name, *notes)
		if err != nil {
			return fmt.Errorf("签名服务程序失败: %w", err)
		}
		manifests["/updates/windows-"+*arch+"-service.json"] = data
		downloads["/downloads/"+name] = *binFile
	}
	if *macZipFile != "" {
		name := filepath.Base(*macZipFile)
		data, err := signBytes(key, *version, *macZipFile, baseURL+"/downloads/"+name, *notes)
		if err != nil {
			return fmt.Errorf("签名 macOS 更新包失败: %w", err)
		}
		manifests["/updates/darwin-universal.json"] = data
		downloads["/downloads/"+name] = *macZipFile
	}

	targets := collectLANTargets(*targetFilter, *includeSelf)
	if *expectID != "" {
		prefix := strings.ToLower(*expectID)
		if len(targets) != 1 || len(prefix) < 12 || !strings.HasPrefix(hex.EncodeToString(targets[0].invite.Fingerprint[:]), prefix) {
			return errors.New("未匹配到唯一指定的设备身份，已取消试升")
		}
	}
	allowed := map[netip.Addr]bool{}
	for _, t := range targets {
		if endpoint, err := netip.ParseAddrPort(t.address); err == nil {
			allowed[endpoint.Addr().Unmap()] = true
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if remote, err := netip.ParseAddrPort(r.RemoteAddr); err != nil || !pairing.IsLocal(remote.Addr().Unmap()) || ((*targetFilter != "" || *expectID != "") && !allowed[remote.Addr().Unmap()]) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if payload, ok := manifests[r.URL.Path]; ok {
			fmt.Printf("[lan-update] %s 拉取清单 %s\n", r.RemoteAddr, r.URL.Path)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(payload)
			return
		}
		if filePath, ok := downloads[r.URL.Path]; ok {
			fmt.Printf("[lan-update] %s 正在下载 %s\n", r.RemoteAddr, filepath.Base(filePath))
			http.ServeFile(w, r, filePath)
			return
		}
		http.NotFound(w, r)
	})

	server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		_ = server.Serve(ln)
	}()
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = server.Shutdown(shutCtx)
	}()

	fmt.Printf("局域网签名测试更新源已就绪: %s (v%s)\n", baseURL, *version)

	if len(targets) == 0 {
		fmt.Println("未匹配到局域网目标设备（可检查 peers.json / owner-invites.json，或去掉 -target 过滤）。")
		fmt.Printf("测试更新源将保持运行 %s（按 Ctrl+C 结束）...\n", *hold)
	} else {
		fmt.Printf("开始向 %d 台局域网设备推送测试更新 v%s：\n", len(targets), *version)
		for _, t := range targets {
			reqCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
			st, err := host.TriggerPeerLocalUpdate(reqCtx, t.invite, baseURL, true)
			cancel()
			if err != nil {
				fmt.Printf("  - %s (%s): 跳过/失败 -> %v\n", t.name, t.address, err)
			} else {
				fmt.Printf("  - %s (%s): 已受理 (当前 v%s, state=%s, channel=%s)\n", t.name, t.address, st.CurrentVersion, st.State, st.Channel)
			}
		}
		fmt.Printf("保持局域网供包 %s 等待测试机拉取完成（按 Ctrl+C 提前退出）...\n", *hold)
	}

	select {
	case <-ctx.Done():
	case <-time.After(*hold):
	}
	fmt.Println("局域网测试更新源已关闭。")
	return nil
}

func signBytes(key ed25519.PrivateKey, version, artifact, address, notes string) ([]byte, error) {
	file, err := os.Open(artifact)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	hash := sha256.New()
	size, err := io.Copy(hash, file)
	if err != nil {
		return nil, err
	}
	if size == 0 {
		return nil, errors.New("refusing to sign an empty executable")
	}
	data, err := json.Marshal(manifest{Version: version, URL: address, SHA256: hex.EncodeToString(hash.Sum(nil)), Size: size, Notes: notes})
	if err != nil {
		return nil, err
	}
	signed, err := json.Marshal(envelope{Manifest: data, Signature: ed25519.Sign(key, data)})
	if err != nil {
		return nil, err
	}
	return append(signed, '\n'), nil
}

func collectLANTargets(filter string, includeSelf bool) []lanTarget {
	var needles []string
	for _, part := range strings.Split(filter, ",") {
		if s := strings.ToLower(strings.TrimSpace(part)); s != "" {
			needles = append(needles, s)
		}
	}
	matchesFilter := func(name, addr string) bool {
		if len(needles) == 0 {
			return true
		}
		ln, la := strings.ToLower(name), strings.ToLower(addr)
		for _, n := range needles {
			ip, _, _ := net.SplitHostPort(la)
			if la == n || ip == n || (ln == n && !strings.Contains(n, ":") && net.ParseIP(n) == nil) {
				return true
			}
		}
		return false
	}

	seen := make(map[string]int)
	var out []lanTarget

	// 1. Load owner-paired invites first (carries owner Bearer token, required for LinzhuoService).
	if includeSelf {
		if name, addr, inv, ok := host.LocalServiceInvite(); ok {
			fp := hex.EncodeToString(inv.Fingerprint[:])
			if _, exists := seen[fp]; !exists {
				seen[fp] = len(out)
				out = append(out, lanTarget{name: name, address: addr, invite: inv})
			}
		}
	}
	if cfgDir, err := os.UserConfigDir(); err == nil {
		if raw, err := os.ReadFile(filepath.Join(cfgDir, "Linzhuo", "owner-invites.json")); err == nil {
			var list []string
			if json.Unmarshal(raw, &list) == nil {
				for _, item := range list {
					inv, err := pairing.Parse(item)
					if err != nil {
						continue
					}
					fp := hex.EncodeToString(inv.Fingerprint[:])
					if _, exists := seen[fp]; exists {
						continue
					}
					seen[fp] = len(out)
					out = append(out, lanTarget{name: inv.Authority(), address: inv.Authority(), invite: inv})
				}
			}
		}
	}

	// 2. Merge live discovered peers from service or local peers.json.
	for _, snapPath := range []string{diag.ServicePeersSnapshotPath(), diag.PeersSnapshotPath()} {
		if snapPath == "" {
			continue
		}
		if raw, err := os.ReadFile(snapPath); err == nil {
			var snap diag.PeersSnapshot
			if json.Unmarshal(raw, &snap) == nil && time.Since(snap.UpdatedAt) <= 2*time.Minute && time.Since(snap.UpdatedAt) >= -10*time.Second {
				candidates := snap.Peers
				if includeSelf && snap.Self.Address != "" {
					candidates = append([]diag.PeerInfo{snap.Self}, candidates...)
				}
				for _, p := range candidates {
					fp := p.Fingerprint
					if fp == "" {
						fp = p.ID
					}
					if fp == "" || p.Address == "" {
						continue
					}
					if idx, exists := seen[fp]; exists {
						out[idx].name = p.Name
						if updated, err := out[idx].invite.WithEndpoint(p.Address); err == nil {
							out[idx].invite = updated
							out[idx].address = p.Address
						}
						continue
					}
					inv, err := diag.PeerInvite(p.Address, fp)
					if err != nil {
						continue
					}
					seen[fp] = len(out)
					out = append(out, lanTarget{name: p.Name, address: p.Address, invite: inv})
				}
				break
			}
		}
	}

	var filtered []lanTarget
	for _, t := range out {
		if matchesFilter(t.name, t.address) {
			filtered = append(filtered, t)
		}
	}
	return filtered
}
