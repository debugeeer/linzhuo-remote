package mcp

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
)

// RunCLI parses MCP CLI flags and executes either --save-hub or the native
// stdio JSON-RPC 2.0 MCP server. Shared by both `lanremote mcp` and the
// desktop executable (`Linzhuo mcp`).
func RunCLI(args []string, version string, stdin io.Reader, stdout, stderr io.Writer) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	return RunCLIContext(ctx, args, version, stdin, stdout, stderr)
}

// RunCLIContext is identical to RunCLI but binds the server lifecycle to ctx.
func RunCLIContext(ctx context.Context, args []string, version string, stdin io.Reader, stdout, stderr io.Writer) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if stdin == nil {
		stdin = os.Stdin
	}
	if stdout == nil {
		stdout = os.Stdout
	}
	if stderr == nil {
		stderr = os.Stderr
	}
	// Route default Go loggers to stderr when attached to process stderr so
	// MCP JSON-RPC stdout is never corrupted by package-level logging.
	if stderr == os.Stderr {
		log.SetOutput(os.Stderr)
		slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn})))
	}

	flags := flag.NewFlagSet("mcp", flag.ContinueOnError)
	flags.SetOutput(stderr)
	monitorAddr := flags.String("monitor-addr", "127.0.0.1:0", "Loopback address for the local human supervision & takeover monitor (must be 127.0.0.1 or ::1)")
	allowDevice := flags.String("allow-device", "", "Optional comma-separated allowlist of device names, 12-char IDs, or LAN addresses")
	startPaused := flags.Bool("start-paused", false, "Start paused until the local human operator clicks Resume in the monitor")
	readOnly := flags.Bool("read-only", false, "Read-only mode: permit only list_devices, connect_device, disconnect_device, agent_status, capture_screen, clipboard_read, and fetch_file (blocks mouse, keyboard, clipboard write, and send_file)")
	ffmpegPath := flags.String("ffmpeg", "", "Optional path to ffmpeg executable for H.264 screen frame decoding")
	saveHub := flags.String("save-hub", "", "Parse and securely save a linzhuo-hub:// pairing URI to local mcp-hub.json (mode 0600) and exit")
	hubFlag := flags.String("hub", "", "Delegate remote control through a Linzhuo Host Hub (auto, default, <host:port>, or <path-to-hub.json>)")
	caller := flags.String("caller", "", "Caller display name shown on the Host Hub supervision banner (default: local hostname)")
	noDirectFallback := flags.Bool("no-direct-fallback", false, "Disable automatic trusted-circle direct fallback when the configured Host AI Hub is unreachable")

	if err := flags.Parse(normalizeCLIArgs(args)); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("mcp received unexpected positional arguments: %s", strings.Join(flags.Args(), " "))
	}

	if rawURI := strings.TrimSpace(*saveHub); rawURI != "" {
		cfg, err := ParseHubURI(rawURI)
		if err != nil {
			return err
		}
		savePath := ""
		if custom := strings.TrimSpace(*hubFlag); strings.HasSuffix(strings.ToLower(custom), ".json") {
			savePath = custom
		} else {
			savePath, err = DefaultHubConfigPath()
			if err != nil {
				return err
			}
		}
		if err := SaveHubConfig(savePath, cfg); err != nil {
			return err
		}
		fmt.Fprintf(stderr, "Saved Linzhuo Hub config for %s (id=%s) to %s\n", cfg.Address, cfg.SafeID(), savePath)
		return nil
	}

	var hubClient *HubClient
	if rawHub := strings.TrimSpace(*hubFlag); rawHub != "" {
		hubCfg, err := ResolveHubConfig(rawHub)
		if err != nil {
			return err
		}
		hubClient, err = NewHubClient(hubCfg, *caller)
		if err != nil {
			return err
		}
	}

	allowlist := ParseAllowlist(*allowDevice)
	server, err := NewServer(ServerConfig{
		Version:               version,
		MonitorAddr:           *monitorAddr,
		AllowDevices:          allowlist,
		StartPaused:           *startPaused,
		ReadOnly:              *readOnly,
		FFmpegPath:            *ffmpegPath,
		AuditLogPath:          DefaultAuditLogPath(),
		LogOut:                stderr,
		Hub:                   hubClient,
		DisableDirectFallback: *noDirectFallback,
	})
	if err != nil {
		if hubClient != nil {
			hubClient.Close()
		}
		return err
	}
	defer func() {
		_ = server.Close()
	}()

	modeLabel := "standard"
	if *readOnly {
		modeLabel = "read-only"
	} else if *startPaused {
		modeLabel = "start-paused"
	}
	if hubClient != nil {
		fmt.Fprintf(stderr, "[linzhuo-mcp] Local human supervision monitor: %s (mode=%s, hub=%s, hub_id=%s, caller=%s, allowlist=%d, direct_fallback=%v)\n",
			server.MonitorURL(), modeLabel, hubClient.Address(), hubClient.SafeID(), hubClient.Caller(), len(allowlist), server.router.Enabled())
	} else {
		fmt.Fprintf(stderr, "[linzhuo-mcp] Local human supervision monitor: %s (mode=%s, allowlist=%d)\n",
			server.MonitorURL(), modeLabel, len(allowlist))
	}
	return server.Serve(ctx, stdin, stdout)
}

// normalizeCLIArgs lets bare `--hub` (without an explicit value) act like
// `--hub=auto` while keeping `--hub auto`, `--hub default`, `--hub <addr>`,
// `--hub <file.json>`, and all other flags 100% compatible with Go's flag pkg.
func normalizeCLIArgs(args []string) []string {
	if len(args) == 0 {
		return args
	}
	out := make([]string, len(args))
	copy(out, args)
	for i := 0; i < len(out); i++ {
		arg := out[i]
		if arg == "--" {
			break
		}
		switch arg {
		case "--monitor-addr", "-monitor-addr",
			"--allow-device", "-allow-device",
			"--ffmpeg", "-ffmpeg",
			"--save-hub", "-save-hub",
			"--caller", "-caller":
			i++
			continue
		}
		if arg == "--hub" || arg == "-hub" {
			if i+1 >= len(out) || strings.HasPrefix(out[i+1], "-") {
				out[i] = "--hub=auto"
			} else {
				i++
			}
		}
	}
	return out
}
