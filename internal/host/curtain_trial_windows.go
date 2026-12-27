//go:build curtaintrial && relaytrial

package host

import (
	"context"
	"errors"
	"log"
	"os"
	"regexp"
	"strings"
	"time"

	"golang.org/x/sys/windows"

	"lanremote/internal/curtain"
	"lanremote/internal/update"
)

const curtainTrialEnabled = true

var trialVersionPattern = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

// An exclusive empty directory prevents a desktop restart or a service
// takeover from repeating this one-shot test. Use the same machine cache
// for both, without following a user-chosen path or writing as another user.
func claimCurtainTrial(version string) error {
	if !trialVersionPattern.MatchString(version) {
		return os.ErrInvalid
	}
	cache, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(cache)
	if err != nil {
		return err
	}
	defer root.Close()
	return root.Mkdir("Linzhuo-Curtain-Trial-"+version+".once", 0700)
}

// Only the explicitly opted-in Windows trial binary reaches this path.
// No request, remote message or triggering API is registered.
func (d *Desktop) runCurtainTrial(ctx context.Context, service bool) {
	if !strings.HasPrefix(update.BuildID, "trial-") || !strings.HasSuffix(update.BuildID, "-curtain") {
		return
	}
	if !service {
		if _, running := d.serviceState(); running {
			log.Print("[curtain-test] skipped reason=service")
			return
		}
	}
	if ctx.Err() != nil {
		log.Print("[curtain-test] skipped reason=cancelled")
		return
	}
	if err := claimCurtainTrial(update.BuildVersion); err != nil {
		if errors.Is(err, os.ErrExist) {
			log.Print("[curtain-test] skipped reason=duplicate")
		} else {
			log.Print("[curtain-test] skipped reason=marker")
		}
		return
	}
	target, err := currentLockConsole(service)
	if err != nil {
		log.Print("[curtain-test] skipped reason=owner")
		return
	}
	if !target.unlocked(service) {
		log.Print("[curtain-test] skipped reason=desktop")
		return
	}
	preview, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		ticker := time.NewTicker(200 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-preview.Done():
				return
			case <-ticker.C:
				if !target.unlocked(service) {
					cancel()
					return
				}
			}
		}
	}()
	result := "completed"
	err = curtain.RunPreview(preview, func(count int) {
		log.Printf("[curtain-test] ready screens=%d", count)
	}, func(reason string) {
		result = "interrupted"
		code := "other"
		switch {
		case strings.Contains(reason, "本机输入"):
			code = "activity"
		case strings.Contains(reason, "快捷键"):
			code = "hotkey"
		case strings.Contains(reason, "显示器"):
			code = "display"
		}
		log.Printf("[curtain-test] interrupted reason=%s", code)
	})
	if err != nil {
		log.Printf("[curtain-test] failed reason=%s", curtainCheckFailure(err))
		return
	}
	if preview.Err() != nil && result == "completed" {
		result = "cancelled"
	}
	log.Printf("[curtain-test] removed result=%s", result)
}

func curtainCheckFailure(err error) string {
	text := err.Error()
	switch {
	case strings.Contains(text, "排除遮挡"):
		return "affinity"
	case strings.Contains(text, "不透明"):
		return "opacity"
	case strings.Contains(text, "快捷键"):
		return "hotkey"
	case strings.Contains(text, "活动退出") || strings.Contains(text, "本机输入"):
		return "activity"
	case strings.Contains(text, "清理"):
		return "cleanup"
	case strings.Contains(text, "桌面"):
		return "desktop"
	case strings.Contains(text, "显示器"):
		return "layout"
	case strings.Contains(text, "遮挡窗口") || strings.Contains(text, "提示窗口"):
		return "visibility"
	}
	return "other"
}
