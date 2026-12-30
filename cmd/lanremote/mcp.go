package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"log/slog"
	"os"
	"strings"

	"lanremote/internal/mcp"
	"lanremote/internal/update"
)

func runMCP(ctx context.Context, args []string) error {
	// Route all default Go loggers to stderr so MCP JSON-RPC stdout is never corrupted.
	log.SetOutput(os.Stderr)
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn})))
	return runMCPWithIO(ctx, args, os.Stdin, os.Stdout, os.Stderr)
}

func runMCPWithIO(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer) error {
	flags := flag.NewFlagSet("mcp", flag.ContinueOnError)
	flags.SetOutput(errOut)
	monitorAddr := flags.String("monitor-addr", "127.0.0.1:0", "Loopback address for the local human supervision & takeover monitor (must be 127.0.0.1 or ::1)")
	allowDevice := flags.String("allow-device", "", "Optional comma-separated allowlist of device names, 12-char IDs, or LAN addresses")
	startPaused := flags.Bool("start-paused", false, "Start paused until the local human operator clicks Resume in the monitor")
	readOnly := flags.Bool("read-only", false, "Read-only mode: permit only list_devices, agent_status, capture_screen, and clipboard_read")
	ffmpegPath := flags.String("ffmpeg", "", "Optional path to ffmpeg executable for H.264 screen frame decoding")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("mcp received unexpected positional arguments: %s", strings.Join(flags.Args(), " "))
	}

	allowlist := mcp.ParseAllowlist(*allowDevice)
	server, err := mcp.NewServer(mcp.ServerConfig{
		Version:      update.BuildVersion,
		MonitorAddr:  *monitorAddr,
		AllowDevices: allowlist,
		StartPaused:  *startPaused,
		ReadOnly:     *readOnly,
		FFmpegPath:   *ffmpegPath,
		LogOut:       errOut,
	})
	if err != nil {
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
	fmt.Fprintf(errOut, "[linzhuo-mcp] Local human supervision monitor: %s (mode=%s, allowlist=%d)\n",
		server.MonitorURL(), modeLabel, len(allowlist))
	return server.Serve(ctx, in, out)
}
