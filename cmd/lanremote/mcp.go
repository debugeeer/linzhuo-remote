package main

import (
	"context"
	"io"
	"os"

	"lanremote/internal/mcp"
	"lanremote/internal/update"
)

func runMCP(ctx context.Context, args []string) error {
	_ = ctx
	return mcp.RunCLI(args, update.BuildVersion, os.Stdin, os.Stdout, os.Stderr)
}

func runMCPWithIO(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer) error {
	return mcp.RunCLIContext(ctx, args, update.BuildVersion, in, out, errOut)
}
