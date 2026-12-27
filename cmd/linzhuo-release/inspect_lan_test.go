package main

import (
	"slices"
	"testing"
)

func TestMacHistoryUsesFixedLabels(t *testing.T) {
	lines := []string{
		"time=2026-01-01T10:00:00Z msg=\"=== Linzhuo 1.0.1 macOS 启动 (pid=1) ===\"",
		"path=/Users/private/local",
		"[update] macOS 新版 v1.0.2 已下载校验完成",
		"[update] 已启动 macOS v1.0.2 自动更新",
		"=== Linzhuo macOS 退出",
		"[update] macOS install v1.0.2 result=/Users/private/local",
		"[update] macOS install v1.0.2 result=replace-failed token=private",
	}
	want := []string{"2026-01-01T10:00:00Z started 1.0.1", "verified 1.0.2", "installer-started 1.0.2", "quit", "replace-failed 1.0.2"}
	if got := macUpdateHistory(lines); !slices.Equal(got, want) {
		t.Fatalf("history %v, want %v", got, want)
	}
}
