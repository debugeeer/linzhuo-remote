package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"log/slog"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"lanremote/internal/diag"
	"lanremote/internal/discovery"
	"lanremote/internal/host"
	"lanremote/internal/netinfo"
	"lanremote/internal/pairing"
	"lanremote/internal/update"
	"lanremote/internal/viewer"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		usage()
		return nil
	}
	switch args[0] {
	case "host":
		flags := flag.NewFlagSet("host", flag.ContinueOnError)
		listen := flags.String("listen", "", "私有 IPv4 或 IPv6 与端口。地址明确时自动选择，默认端口 48731")
		scope := flags.String("scope", string(pairing.ScopePrivate), "被控网络范围：private（默认，含私有局域网与组网）、lan（仅直连局域网）或 custom（自定义网段）")
		allowCIDRs := flags.String("allow-cidr", "", "自定义允许连接的私有/组网 CIDR 网段（逗号分隔，仅 --scope=custom 时使用）")
		ffmpeg := flags.String("ffmpeg", "ffmpeg", "FFmpeg 可执行文件路径")
		encoder := flags.String("encoder", "auto", "视频编码器，默认优先探测硬件编码")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 {
			return errors.New("host 收到了额外参数，请运行 linzhuo host --help")
		}
		var cidrs []netip.Prefix
		netScope := pairing.NetworkScope(strings.TrimSpace(*scope))
		if netScope == pairing.ScopeCustom {
			var err error
			cidrs, err = pairing.ParseCIDRs(*allowCIDRs)
			if err != nil {
				return err
			}
			if len(cidrs) == 0 {
				return errors.New("--scope=custom 需要通过 --allow-cidr 指定至少一个私有/组网 CIDR 网段")
			}
		}
		address, err := hostAddress(*listen)
		if err != nil {
			return err
		}
		sink := diag.CaptureWriter(os.Stderr)
		slog.SetDefault(slog.New(slog.NewTextHandler(sink, &slog.HandlerOptions{Level: slog.LevelInfo})))
		return host.Serve(ctx, host.Options{
			Listen:         address,
			MultiInterface: *listen == "",
			NetworkScope:   netScope,
			AllowedCIDRs:   cidrs,
			FFmpeg:         *ffmpeg,
			Encoder:        *encoder,
		}, os.Stdout, log.New(sink, "", log.LstdFlags))
	case "view":
		flags := flag.NewFlagSet("view", flag.ContinueOnError)
		port := flags.Uint("port", 0, "本机主控页面端口，默认自动选择")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if *port > 65535 || flags.NArg() != 0 {
			return errors.New("主控端参数无效，请运行 linzhuo view --help")
		}
		return viewer.Serve(ctx, uint16(*port), os.Stdout)
	case "logs":
		return runLogs(ctx, args[1:])
	case "mcp":
		return runMCP(ctx, args[1:])
	case "help", "--help", "-h":
		usage()
		return nil
	default:
		return errors.New("未知命令，请运行 linzhuo --help")
	}
}

func usage() {
	fmt.Print("邻桌 Linzhuo · 局域网远控\n\n  linzhuo host   在被控电脑上开启配对\n  linzhuo view   在主控电脑上打开本机操作入口\n  linzhuo logs   拉取局域网内本机与所有已发现设备的诊断日志\n  linzhuo mcp    启动本地零依赖 Go MCP 服务器（供 AI Agent 在人工监督下控制已授权局域网设备）\n\n运行 linzhuo <子命令> --help 查看选项。\n")
}

func runLogs(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("logs", flag.ContinueOnError)
	deviceFilter := flags.String("device", "", "仅拉取名称或 IP 匹配该关键词的设备，留空则拉取全部")
	mode := flags.String("mode", "summary", "日志模式：summary（关键事件+最近状态）或 raw（原始尾部）")
	lines := flags.Int("lines", diag.DefaultLines, "每台设备最多返回的日志行数（1-2000）")
	asJSON := flags.Bool("json", false, "以 JSON 格式输出")
	saveDir := flags.String("save", "", "可选：将汇总及各设备日志保存到指定目录")
	peerURL := flags.String("peer", "", "可选：手动指定一台设备的 lanremote:// 配对链接")
	scanDur := flags.Duration("scan", 3*time.Second, "本机未运行桌面端时，主动扫描局域网广播的时长")
	if err := flags.Parse(args); err != nil {
		return err
	}

	normMode := diag.NormalizeMode(*mode)
	normLines := diag.NormalizeLimit(*lines)
	filter := strings.ToLower(strings.TrimSpace(*deviceFilter))
	matches := func(name, addr string) bool {
		if filter == "" {
			return true
		}
		return strings.Contains(strings.ToLower(name), filter) || strings.Contains(strings.ToLower(addr), filter)
	}

	type fetchTarget struct {
		name   string
		local  bool
		invite pairing.Invite
	}
	seen := make(map[string]bool)
	var targets []fetchTarget
	addPeer := func(name, address, fp string, local bool) {
		inv, err := diag.PeerInvite(address, fp)
		if err != nil {
			return
		}
		key := inv.Address.String()
		if seen[key] {
			return
		}
		seen[key] = true
		if matches(name, key) {
			targets = append(targets, fetchTarget{name: name, local: local, invite: inv})
		}
	}

	// 1. Prefer the live peer snapshot written by a running Linzhuo desktop app
	//    (avoids UDP port 48732 contention on Windows).
	haveSnapshot := false
	for _, snapPath := range []string{diag.ServicePeersSnapshotPath(), diag.PeersSnapshotPath()} {
		if snapPath == "" {
			continue
		}
		if snap, err := diag.ReadPeersSnapshot(snapPath); err == nil && time.Since(snap.UpdatedAt) < 2*time.Minute {
			haveSnapshot = true
			if snap.Self.Address != "" && snap.Self.Fingerprint != "" {
				addPeer(snap.Self.Name, snap.Self.Address, snap.Self.Fingerprint, true)
			}
			for _, p := range snap.Peers {
				addPeer(p.Name, p.Address, p.Fingerprint, false)
			}
			break
		}
	}

	// 2. If no desktop snapshot was available, scan UDP discovery directly.
	if !haveSnapshot {
		if peers, err := discovery.Scan(ctx, *scanDur); err == nil {
			for _, p := range peers {
				addPeer(p.Name, p.Address, p.Fingerprint, false)
			}
		}
	}

	// 3. Optional explicit peer invite URL (works across subnets).
	if strings.TrimSpace(*peerURL) != "" {
		inv, err := pairing.Parse(strings.TrimSpace(*peerURL))
		if err != nil {
			return fmt.Errorf("--peer 配对链接无效：%w", err)
		}
		key := inv.Address.String()
		if seen[key] {
			for i := range targets {
				if targets[i].invite.Address == inv.Address {
					targets[i].invite = inv
				}
			}
		} else {
			seen[key] = true
			targets = append(targets, fetchTarget{name: inv.Address.Addr().String(), invite: inv})
		}
	}

	reports := make([]diag.NodeReport, len(targets))
	var wg sync.WaitGroup
	for i, target := range targets {
		wg.Add(1)
		go func(idx int, t fetchTarget) {
			defer wg.Done()
			reqCtx, cancel := context.WithTimeout(ctx, 7*time.Second)
			defer cancel()
			rep, err := diag.FetchPeerLogs(reqCtx, t.invite, normMode, normLines)
			if err != nil {
				reports[idx] = diag.NodeReport{
					Device:  t.name,
					Address: t.invite.Address.String(),
					Mode:    normMode,
					Now:     time.Now().Format(time.RFC3339),
					Local:   t.local,
					Error:   err.Error(),
				}
				return
			}
			rep.Local = t.local
			reports[idx] = rep
		}(i, target)
	}
	wg.Wait()

	// Transitive 1-hop discovery: fetch any additional peers reported by the
	// reachable nodes that weren't in our local discovery table yet.
	var extra []fetchTarget
	for _, r := range reports {
		for _, p := range r.Peers {
			inv, err := diag.PeerInvite(p.Address, p.Fingerprint)
			if err != nil {
				continue
			}
			key := inv.Address.String()
			if seen[key] {
				continue
			}
			seen[key] = true
			if matches(p.Name, key) {
				extra = append(extra, fetchTarget{name: p.Name, invite: inv})
			}
		}
	}
	if len(extra) > 0 {
		extraReports := make([]diag.NodeReport, len(extra))
		var wg2 sync.WaitGroup
		for i, target := range extra {
			wg2.Add(1)
			go func(idx int, t fetchTarget) {
				defer wg2.Done()
				reqCtx, cancel := context.WithTimeout(ctx, 7*time.Second)
				defer cancel()
				rep, err := diag.FetchPeerLogs(reqCtx, t.invite, normMode, normLines)
				if err != nil {
					extraReports[idx] = diag.NodeReport{
						Device:  t.name,
						Address: t.invite.Address.String(),
						Mode:    normMode,
						Now:     time.Now().Format(time.RFC3339),
						Error:   err.Error(),
					}
					return
				}
				extraReports[idx] = rep
			}(i, target)
		}
		wg2.Wait()
		reports = append(reports, extraReports...)
	}

	// Ensure local machine log file is always included if it matched filter and
	// wasn't already fetched over TLS from a live local desktop instance.
	hasLocal := false
	for _, r := range reports {
		if r.Local && r.Error == "" {
			hasLocal = true
			break
		}
	}
	if !hasLocal {
		hostName, _ := os.Hostname()
		if hostName == "" {
			hostName = "local"
		}
		if matches(hostName, "local") {
			logFile := diag.DefaultLogFile()
			localLines, total := diag.ReadLinesFromFile(logFile, normMode, normLines)
			localRep := diag.NodeReport{
				Device:     hostName,
				Version:    update.BuildVersion,
				OS:         runtime.GOOS,
				Arch:       runtime.GOARCH,
				PID:        os.Getpid(),
				State:      "local-file",
				UptimeSec:  diag.UptimeSeconds(),
				Now:        time.Now().Format(time.RFC3339),
				LogPath:    logFile,
				Mode:       normMode,
				TotalLines: total,
				Lines:      localLines,
				Local:      true,
			}
			// Replace failed local TLS attempt if present, else prepend.
			replaced := false
			for i := range reports {
				if reports[i].Local {
					reports[i] = localRep
					replaced = true
					break
				}
			}
			if !replaced {
				reports = append([]diag.NodeReport{localRep}, reports...)
			}
		}
	}

	sort.SliceStable(reports, func(i, j int) bool {
		if reports[i].Local != reports[j].Local {
			return reports[i].Local
		}
		if reports[i].Device == reports[j].Device {
			return reports[i].Address < reports[j].Address
		}
		return reports[i].Device < reports[j].Device
	})

	if *saveDir != "" {
		if err := os.MkdirAll(*saveDir, 0o755); err != nil {
			return err
		}
		bundle := diag.FormatBundle(reports)
		if err := os.WriteFile(filepath.Join(*saveDir, "bundle.txt"), []byte(bundle), 0o644); err != nil {
			return err
		}
		jsonBytes, _ := json.MarshalIndent(reports, "", "  ")
		_ = os.WriteFile(filepath.Join(*saveDir, "bundle.json"), jsonBytes, 0o644)
		for idx, r := range reports {
			safe := sanitizeFilename(fmt.Sprintf("%02d-%s.log", idx+1, r.Device))
			content := strings.Join(r.Lines, "\n") + "\n"
			if r.Error != "" {
				content = "ERROR: " + r.Error + "\n"
			}
			_ = os.WriteFile(filepath.Join(*saveDir, safe), []byte(content), 0o644)
		}
		fmt.Fprintf(os.Stderr, "已保存 %d 台设备的诊断日志到 %s\n", len(reports), *saveDir)
	}

	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(reports)
	}
	fmt.Print(diag.FormatBundle(reports))
	return nil
}

func sanitizeFilename(name string) string {
	var b strings.Builder
	for _, r := range name {
		switch {
		case r == '/' || r == '\\' || r == ':' || r == '*' || r == '?' || r == '"' || r == '<' || r == '>' || r == '|':
			b.WriteByte('_')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func hostAddress(listen string) (netip.AddrPort, error) {
	if listen != "" {
		addr, err := netip.ParseAddrPort(listen)
		if err != nil || !pairing.IsLocal(addr.Addr()) {
			return netip.AddrPort{}, errors.New("--listen 需要私有 IPv4 或 IPv6 与端口，例如 192.168.1.20:48731 或 [fd00::20]:48731")
		}
		return addr, nil
	}
	candidates := netinfo.Interfaces()
	if len(candidates) == 0 {
		return netip.AddrPort{}, errors.New("未找到私有网络地址，请检查网线、Wi-Fi 或私有组网，或用 --listen 指定地址")
	}
	choice, ok := netinfo.Preferred(context.Background())
	if ok {
		fmt.Fprintf(os.Stderr, "使用局域网地址 %s（%s，%s）\n", choice.Addr, choice.Name, choice.Link)
		return netip.AddrPortFrom(choice.Addr, host.DefaultPort), nil
	}
	var addresses []string
	for _, c := range netinfo.Ranked(candidates) {
		addresses = append(addresses, fmt.Sprintf("%s(%s %s)", c.Addr, c.Name, c.Link))
	}
	return netip.AddrPort{}, fmt.Errorf("检测到多个地址（%s），请用 --listen 指定两台设备互通的地址和端口", strings.Join(addresses, "、"))
}
