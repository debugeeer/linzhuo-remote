package main

import (
	"os"

	"lanremote/internal/mcp"
	"lanremote/internal/update"
)

func maybeRunMCPMode(args []string) (bool, error) {
	if len(args) == 0 || args[0] != "mcp" {
		return false, nil
	}
	return true, mcp.RunCLI(args[1:], update.BuildVersion, os.Stdin, os.Stdout, os.Stderr)
}
