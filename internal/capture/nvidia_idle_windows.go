//go:build windows

package capture

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

// Keep the queries compatible with the 616.56 Windows driver. WDDM lists
// ordinary desktop clients as C+G, including in --query-compute-apps.
const (
	nvidiaComputeQuery = "--query-compute-apps=pid,process_name"
	nvidiaLoadQuery    = "--query-gpu=utilization.gpu,utilization.encoder,utilization.decoder"
)

var (
	errNVIDIAUnknown = errors.New("NVIDIA activity unavailable or ambiguous")
	errNVIDIABusy    = errors.New("NVIDIA compute, rendering or video activity detected")
	nvidiaWorkload   = regexp.MustCompile("(?i)(python|blender|ffmpeg|ollama|cuda|handbrake|afterfx|aerender|resolve|nuke|premiere pro|media encoder|nvenc|obs32|obs64|llama-|comfyui|octane|redshift|vray|cinema 4d|maya|3dsmax|houdini|unrealeditor|topaz video)")
	nvidiaProcessRow = regexp.MustCompile("^0[[:space:]]+(?:N/A[[:space:]]+N/A[[:space:]]+)?([0-9]+)[[:space:]]+([^[:space:]]+)[[:space:]]+(.+?)[[:space:]]+(?:N/A|[0-9]+[[:space:]]*MiB)$")
)

// checkNVIDIAIdle is only a read-only preflight. The caller must separately
// verify display ownership and the affected driver before any recovery.
func checkNVIDIAIdle(ctx context.Context) error {
	dir, err := windows.GetSystemDirectory()
	if err != nil || !filepath.IsAbs(dir) {
		return errNVIDIAUnknown
	}
	bin := filepath.Join(dir, "nvidia-smi.exe")
	return sampleNVIDIAIdle(ctx, func(op context.Context, query string) (string, error) {
		var args []string
		if query != "" {
			args = []string{query, "--format=csv,noheader,nounits"}
		}
		cmd := exec.CommandContext(op, bin, args...)
		cmd.Dir = dir
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
		output, err := cmd.Output()
		// Never return stdout, stderr or an ExitError to the caller.
		if err != nil {
			return "", errNVIDIAUnknown
		}
		return string(output), nil
	})
}

func sampleNVIDIAIdle(ctx context.Context, run func(context.Context, string) (string, error)) error {
	check := func(query string, parse func(string) error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		op, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		out, err := run(op, query)
		if op.Err() != nil {
			return op.Err()
		}
		if err != nil {
			return errNVIDIAUnknown
		}
		return parse(strings.TrimSpace(out))
	}
	checkProcesses := func() error {
		if err := check(nvidiaComputeQuery, checkNVIDIAComputeApps); err != nil {
			return err
		}
		return check("", checkNVIDIAProcessTable)
	}
	if err := checkProcesses(); err != nil {
		return err
	}
	for i := 0; i < 3; i++ {
		if i != 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(700 * time.Millisecond):
			}
		}
		if err := check(nvidiaLoadQuery, checkNVIDIALoad); err != nil {
			return err
		}
	}
	// A job may have started during the sampling window. Even a currently
	// quiet dedicated compute context is a reason to defer recovery.
	if err := checkProcesses(); err != nil {
		return err
	}
	return ctx.Err()
}

func checkNVIDIALoad(out string) error {
	fields := strings.Split(out, ",")
	if len(fields) != 3 || strings.ContainsAny(out, "\r\n") {
		return errNVIDIAUnknown // includes multiple GPUs
	}
	for i, maximum := range []uint64{25, 5, 5} {
		n, err := strconv.ParseUint(strings.TrimSpace(fields[i]), 10, 8)
		if err != nil || n > 100 {
			return errNVIDIAUnknown
		}
		if n > maximum {
			return errNVIDIABusy
		}
	}
	return nil
}

func checkNVIDIAProcess(pid, name string) error {
	id, err := strconv.ParseUint(pid, 10, 32)
	exe := filepath.Base(strings.TrimSpace(name))
	if err != nil || id == 0 || len(exe) <= 4 || !strings.EqualFold(filepath.Ext(exe), ".exe") {
		return errNVIDIAUnknown
	}
	if nvidiaWorkload.MatchString(exe) {
		return errNVIDIABusy
	}
	return nil
}

// Check the unabridged name as well as the possibly truncated table row.
func checkNVIDIAComputeApps(out string) error {
	if out == "" {
		return nil
	}
	for _, line := range strings.Split(out, "\n") {
		pid, name, ok := strings.Cut(strings.TrimSpace(line), ",")
		if !ok {
			return errNVIDIAUnknown
		}
		name = strings.TrimSpace(name)
		if len(name) >= 2 && name[0] == '"' && name[len(name)-1] == '"' {
			name = name[1 : len(name)-1]
		}
		if err := checkNVIDIAProcess(strings.TrimSpace(pid), name); err != nil {
			return err
		}
	}
	return nil
}

func checkNVIDIAProcessTable(out string) error {
	_, body, ok := strings.Cut(out, "| Processes:")
	if !ok {
		return errNVIDIAUnknown
	}
	_, body, ok = strings.Cut(body, "\n")
	if !ok {
		return errNVIDIAUnknown
	}
	lines := strings.Split(body, "\n")
	if len(lines) < 5 || !strings.Contains(strings.Join(strings.Fields(lines[0]), " "), "PID Type Process name") ||
		!strings.Contains(lines[1], "Usage") || !strings.HasPrefix(strings.TrimSpace(lines[2]), "|===") ||
		!strings.HasPrefix(lines[len(lines)-1], "+---") || !strings.HasSuffix(lines[len(lines)-1], "---+") {
		return errNVIDIAUnknown
	}
	rows := lines[3 : len(lines)-1]
	for _, row := range rows {
		row = strings.TrimSpace(row)
		if len(row) < 2 || row[0] != '|' || row[len(row)-1] != '|' {
			return errNVIDIAUnknown
		}
		row = strings.TrimSpace(row[1 : len(row)-1])
		if len(rows) == 1 && row == "No running processes found" {
			return nil
		}
		match := nvidiaProcessRow.FindStringSubmatch(row)
		if match == nil {
			return errNVIDIAUnknown
		}
		switch match[2] {
		case "C", "M", "M+C":
			return errNVIDIABusy
		case "G", "C+G":
			if err := checkNVIDIAProcess(match[1], match[3]); err != nil {
				return err
			}
		default:
			return errNVIDIAUnknown
		}
	}
	return nil
}
