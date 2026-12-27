package main

import (
	"golang.org/x/sys/windows"
	"os"
	"path/filepath"
	"testing"
)

func TestResumeDesktopAcknowledgement(t *testing.T) {
	pid := uint32(os.Getpid())
	name := upgradeEventName(pid)
	signal, err := createEvent(name)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(signal)
	done := make(chan bool, 1)
	go func() {
		status, err := windows.WaitForSingleObject(signal, 1500)
		if err != nil || status != windows.WAIT_OBJECT_0 {
			done <- false
			return
		}
		ack := openEvent(name + "-Saved")
		if ack == 0 {
			done <- false
			return
		}
		defer windows.CloseHandle(ack)
		done <- windows.SetEvent(ack) == nil
	}()
	result := stageBeforeReplacement(pid)
	if !<-done || !result {
		t.Fatal("handoff did not wait for the running desktop")
	}
}

func TestResumeDesktopPath(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LOCALAPPDATA", dir)
	perUser := filepath.Join(dir, "Programs", "Linzhuo", "Linzhuo.exe")
	for _, base := range []string{perUser, serviceBinaryPath()} {
		for _, suffix := range []string{".old", ".OLD-.linzhuo-replace-379831066.tmp"} {
			if !replacedDesktopPath(base + suffix) {
				t.Fatalf("missed installed backup %s", suffix)
			}
		}
		for _, suffix := range []string{"", ".tmp", ".old.foo", ".old-.linzhuo-replace-.tmp", ".old-.linzhuo-replace-123.tmp.exe", ".old-.linzhuo-replace-x.tmp"} {
			if replacedDesktopPath(base + suffix) {
				t.Fatalf("accepted unexpected image %s", suffix)
			}
		}
	}
	if replacedDesktopPath(filepath.Join(dir, "Linzhuo.exe.old")) || resumeManagedProxy(dir) {
		t.Fatal("untrusted path or missing grant accepted")
	}
}
