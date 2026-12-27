package linuxdesktop

import (
	"encoding/binary"
	"slices"
	"strings"
	"testing"

	"github.com/jezek/xgb/res"
)

func TestXvfbServerRequiresPrivateLocalScreen(t *testing.T) {
	const auth = "/private/Xauthority"
	args := []string{"Xvfb", ":99", "-screen", "0", "1280x1024x24", "-nolisten", "tcp", "-auth", auth}
	if !privateServerArgs(args, "99", auth) {
		t.Fatal("expected the usual private single-screen xvfb-run arguments")
	}
	for _, extra := range [][]string{{"-ac"}, {"-listen", "tcp"}, {"-fbdir", "/tmp"}, {"-screen", "1", "1024x768x24"}, {"-auth", auth}, {"-shmem"}} {
		if privateServerArgs(slices.Concat(args, extra), "99", auth) {
			t.Fatalf("accepted %q", extra)
		}
	}
	if privateServerArgs(args, "100", auth) || privateServerArgs(args, "99", auth+".other") ||
		privateServerArgs(args[:len(args)-1], "99", auth) ||
		privateServerArgs(slices.Concat(args[:5], args[7:]), "99", auth) {
		t.Fatal("accepted a different display, authority or insecure transport")
	}
}

func TestXvfbAuthorityIsLocalExactAndUnambiguous(t *testing.T) {
	record := []byte{1, 0}
	for _, field := range []string{"host", "99", "MIT-MAGIC-COOKIE-1", strings.Repeat("x", 16)} {
		record = binary.BigEndian.AppendUint16(record, uint16(len(field)))
		record = append(record, field...)
	}
	if len(privateCookie(record, "host", "99")) != 32 {
		t.Fatal("valid private authority record not accepted")
	}
	for i := 0; i < len(record); i++ {
		if privateCookie(record[:i], "host", "99") != "" {
			t.Fatal("accepted truncated authority")
		}
	}
	if privateCookie(record, "other", "99") != "" || privateCookie(record, "host", "98") != "" ||
		privateCookie(slices.Concat(record, record), "host", "99") != "" {
		t.Fatal("accepted mismatched or multiple records")
	}
}

func TestXvfbClientCheckPinsEncoderInstance(t *testing.T) {
	clients := []res.ClientIdValue{
		{Spec: res.ClientIdSpec{Mask: res.ClientIdMaskClientXID}, Value: []uint32{8}},
		{Spec: res.ClientIdSpec{Mask: res.ClientIdMaskLocalClientPID}, Value: []uint32{9}},
	}
	if includesClient(clients, 8) || !includesClient(clients, 9) || includesClient(clients, 10) {
		t.Fatal("must match the local client PID, never an X resource ID")
	}
	var x Xvfb
	end := x.BindVideo(9)
	oldCheck := x.VideoCheck()
	endNew := x.BindVideo(9)
	end()
	if x.video.Load() == nil || oldCheck() {
		t.Fatal("a reused PID revived the original guard or stale cleanup removed the new guard")
	}
	endNew()
	if x.video.Load() != nil || x.VideoCheck()() {
		t.Fatal("an absent encoder was accepted")
	}
}
