package host

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
)

func TestIsBlockedMCPFetchPath(t *testing.T) {
	blockedCases := []string{
		`C:\Users\alice\AppData\Roaming\Linzhuo\mcp-hub.json`,
		`C:\Users\alice\AppData\Roaming\Linzhuo\hub-delegation.json`,
		`C:\Users\alice\AppData\Roaming\Linzhuo\owner-invites.json`,
		`C:\Users\alice\AppData\Roaming\Linzhuo\host-identity.pem`,
		`C:\Users\alice\AppData\Roaming\Linzhuo\hub-identity.pem`,
		`C:\Users\alice\AppData\Roaming\Linzhuo\peers.json`,
		`C:\ProgramData\Linzhuo\service-access.json`,
		`C:\ProgramData\Linzhuo\any-file.txt`,
		`C:\Users\alice\Downloads\mcp-hub.json`,
		`C:\Users\alice\Downloads\owner-invites.json`,
		`C:\Users\alice\.ssh\id_rsa`,
		`C:\Users\alice\.ssh\config`,
		`/home/alice/.ssh/id_ed25519`,
		`/home/alice/.gnupg/secring.gpg`,
		`/home/alice/.aws/credentials`,
		`/home/alice/.kube/config`,
		`/home/alice/.git-credentials`,
		`/home/alice/.npmrc`,
		`/home/alice/.netrc`,
		`C:\Windows\System32\config\SAM`,
		`C:\Windows\System32\drivers\etc\hosts`,
		`C:\Windows\SysWOW64\cmd.exe`,
		`/etc/shadow`,
		`/etc/sudoers`,
		`/etc/sudoers.d/admin`,
		`/Users/alice/Library/Keychains/login.keychain-db`,
		`/Users/alice/Library/Application Support/Linzhuo/mcp-hub.json`,
		`\\evil-server\share\file.txt`,
		`C:\Users\alice\Downloads\note.txt:hiddenstream`,
	}
	for _, p := range blockedCases {
		blocked, reason := IsBlockedMCPFetchPath(p)
		if !blocked {
			t.Errorf("IsBlockedMCPFetchPath(%q) = false, want blocked", p)
		} else if reason == "" {
			t.Errorf("IsBlockedMCPFetchPath(%q) returned empty reason", p)
		}
	}

	allowedCases := []string{
		`C:\Users\alice\Downloads\report.pdf`,
		`C:\Users\alice\Documents\screenshot.png`,
		`/Users/alice/Downloads/archive.zip`,
		`/home/alice/projects/readme.md`,
	}
	for _, p := range allowedCases {
		if blocked, reason := IsBlockedMCPFetchPath(p); blocked {
			t.Errorf("IsBlockedMCPFetchPath(%q) unexpectedly blocked (%s)", p, reason)
		}
	}
}

func TestResolveMCPFetchFileSafetyLatestDownloadSymlinkAndSize(t *testing.T) {
	root := t.TempDir()
	downloads := filepath.Join(root, "Downloads")
	if err := os.MkdirAll(downloads, 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Safe regular file succeeds.
	older := filepath.Join(downloads, "older.txt")
	newer := filepath.Join(downloads, "newer.png")
	ignoredTmp := filepath.Join(downloads, "downloading.crdownload")
	if err := os.WriteFile(older, []byte("older-body"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newer, []byte("newer-png-body"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ignoredTmp, []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-2 * time.Hour)
	newTime := time.Now().Add(-5 * time.Minute)
	nowTime := time.Now()
	_ = os.Chtimes(older, oldTime, oldTime)
	_ = os.Chtimes(newer, newTime, newTime)
	_ = os.Chtimes(ignoredTmp, nowTime, nowTime)

	f, info, name, err := ResolveMCPFetchFile(older, downloads, false)
	if err != nil {
		t.Fatalf("ResolveMCPFetchFile(older) failed: %v", err)
	}
	_ = f.Close()
	if name != "older.txt" || info.Size() != int64(len("older-body")) {
		t.Fatalf("unexpected resolved file: name=%q size=%d", name, info.Size())
	}

	// 2. "latest-download" picks newer.png and ignores .crdownload temporary file.
	f, info, name, err = ResolveMCPFetchFile("latest-download", downloads, false)
	if err != nil {
		t.Fatalf("ResolveMCPFetchFile(latest-download) failed: %v", err)
	}
	_ = f.Close()
	if name != "newer.png" || info.Size() != int64(len("newer-png-body")) {
		t.Fatalf("latest-download picked name=%q size=%d, want newer.png", name, info.Size())
	}

	// 3. Blocked credential file inside Downloads is rejected both directly and skipped by latest-download.
	secretCopy := filepath.Join(downloads, "mcp-hub.json")
	if err := os.WriteFile(secretCopy, []byte(`{"token":"secret"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	futureTime := time.Now().Add(time.Minute)
	_ = os.Chtimes(secretCopy, futureTime, futureTime)

	if f, _, _, err := ResolveMCPFetchFile(secretCopy, downloads, false); err == nil {
		_ = f.Close()
		t.Fatalf("expected mcp-hub.json inside Downloads to be rejected")
	}
	f, _, name, err = ResolveMCPFetchFile("latest-download", downloads, false)
	if err != nil {
		t.Fatalf("latest-download with blocked newest file failed: %v", err)
	}
	_ = f.Close()
	if name != "newer.png" {
		t.Fatalf("latest-download should skip blocked mcp-hub.json and pick newer.png, got %q", name)
	}

	// 4. Relative path and directory are rejected.
	if f, _, _, err := ResolveMCPFetchFile("relative/file.txt", downloads, false); err == nil {
		_ = f.Close()
		t.Fatalf("expected relative path to be rejected")
	}
	if f, _, _, err := ResolveMCPFetchFile(downloads, downloads, false); err == nil {
		_ = f.Close()
		t.Fatalf("expected directory path to be rejected")
	}

	// 5. File exceeding 32 MiB size limit is rejected.
	oversize := filepath.Join(downloads, "too-big.bin")
	bigFile, err := os.Create(oversize)
	if err != nil {
		t.Fatal(err)
	}
	if err := bigFile.Truncate(MaxMCPFetchFileBytes + 1); err != nil {
		_ = bigFile.Close()
		t.Fatal(err)
	}
	_ = bigFile.Close()
	if f, _, _, err := ResolveMCPFetchFile(oversize, downloads, false); err == nil {
		_ = f.Close()
		t.Fatalf("expected >32 MiB file to be rejected")
	}

	// 6. Symlink escape to a sensitive .ssh file is rejected via EvalSymlinks (both real symlink if permitted and simulated hook on restricted Windows).
	sshDir := filepath.Join(root, ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	sshKey := filepath.Join(sshDir, "my_key")
	if err := os.WriteFile(sshKey, []byte("PRIVATE KEY"), 0o600); err != nil {
		t.Fatal(err)
	}
	symlinkPath := filepath.Join(downloads, "innocent-link.txt")
	if err := os.Symlink(sshKey, symlinkPath); err == nil {
		if f, _, _, err := ResolveMCPFetchFile(symlinkPath, downloads, false); err == nil {
			_ = f.Close()
			t.Fatalf("expected real symlink escape to .ssh to be rejected")
		}
	} else {
		// Verify symlink resolution escape protection deterministically even when OS denies unprivileged symlink creation.
		if err := os.WriteFile(symlinkPath, []byte("placeholder"), 0o600); err != nil {
			t.Fatal(err)
		}
		prevEval := evalMCPSymlinksFunc
		evalMCPSymlinksFunc = func(p string) (string, error) {
			if strings.EqualFold(filepath.Clean(p), filepath.Clean(symlinkPath)) {
				return sshKey, nil
			}
			return prevEval(p)
		}
		t.Cleanup(func() { evalMCPSymlinksFunc = prevEval })
		if f, _, _, err := ResolveMCPFetchFile(symlinkPath, downloads, false); err == nil {
			_ = f.Close()
			t.Fatalf("expected symlink escape to .ssh to be rejected")
		}
	}
}

func TestSessionMCPFetchFileDataChannelChunkRoundTrip(t *testing.T) {
	downloads := t.TempDir()
	// Create a multi-chunk payload (~110 KiB -> 4 chunks at 36 KiB raw / 48 KiB base64).
	payload := bytes.Repeat([]byte("Linzhuo-MCP-Chunk-Test-0123456789ABCDEF\n"), 2800)
	wantSum := sha256.Sum256(payload)
	wantHex := hex.EncodeToString(wantSum[:])
	targetPath := filepath.Join(downloads, "multi-chunk.txt")
	if err := os.WriteFile(targetPath, payload, 0o600); err != nil {
		t.Fatal(err)
	}

	viewerPC, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer viewerPC.Close()
	hostPC, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer hostPC.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sess := &session{
		host: &host{
			options: Options{
				approvals: true,
				downloads: downloads,
			},
		},
		ctx:    ctx,
		cancel: cancel,
	}

	type dcEvent struct {
		chunk *mcpFetchFileChunk
		done  *mcpFetchFileDone
	}
	eventsCh := make(chan dcEvent, 64)
	hostReady := make(chan struct{})
	hostPC.OnDataChannel(func(dc *webrtc.DataChannel) {
		dc.OnOpen(func() {
			sess.controlDC.Store(dc)
			close(hostReady)
		})
		dc.OnMessage(func(msg webrtc.DataChannelMessage) {
			var header controlMessage
			if json.Unmarshal(msg.Data, &header) == nil {
				sess.handleMCPFetchFile(dc, header.Type, msg.Data)
			}
		})
	})

	ordered := true
	controlDC, err := viewerPC.CreateDataChannel("control", &webrtc.DataChannelInit{Ordered: &ordered})
	if err != nil {
		t.Fatal(err)
	}
	dcOpen := make(chan struct{})
	controlDC.OnOpen(func() { close(dcOpen) })
	controlDC.OnMessage(func(msg webrtc.DataChannelMessage) {
		var hdr struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(msg.Data, &hdr) != nil {
			return
		}
		switch hdr.Type {
		case "mcp-fetch-file-chunk":
			var c mcpFetchFileChunk
			if json.Unmarshal(msg.Data, &c) == nil {
				eventsCh <- dcEvent{chunk: &c}
			}
		case "mcp-fetch-file-done":
			var d mcpFetchFileDone
			if json.Unmarshal(msg.Data, &d) == nil {
				eventsCh <- dcEvent{done: &d}
			}
		}
	})

	offer, err := viewerPC.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gatherViewer := webrtc.GatheringCompletePromise(viewerPC)
	if err := viewerPC.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	<-gatherViewer
	if err := hostPC.SetRemoteDescription(*viewerPC.LocalDescription()); err != nil {
		t.Fatal(err)
	}
	answer, err := hostPC.CreateAnswer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gatherHost := webrtc.GatheringCompletePromise(hostPC)
	if err := hostPC.SetLocalDescription(answer); err != nil {
		t.Fatal(err)
	}
	<-gatherHost
	if err := viewerPC.SetRemoteDescription(*hostPC.LocalDescription()); err != nil {
		t.Fatal(err)
	}

	select {
	case <-dcOpen:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for viewer control channel open")
	}
	select {
	case <-hostReady:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for host control channel open")
	}

	// 1. Fetch via "latest-download" over real WebRTC DataChannel and reassemble chunks.
	reqMsg, _ := json.Marshal(mcpFetchFileRequest{Type: "mcp-fetch-file", ID: "fetch-1", Path: "latest-download"})
	if err := controlDC.SendText(string(reqMsg)); err != nil {
		t.Fatal(err)
	}

	var assembled bytes.Buffer
	var gotDone mcpFetchFileDone
	chunkCount := 0
	timeout := time.After(10 * time.Second)
loop:
	for {
		select {
		case ev := <-eventsCh:
			if ev.chunk != nil {
				c := *ev.chunk
				if c.ID != "fetch-1" || c.Seq != chunkCount {
					t.Fatalf("unexpected chunk seq: got id=%q seq=%d want seq=%d", c.ID, c.Seq, chunkCount)
				}
				if len(c.Data) > 48<<10 {
					t.Fatalf("chunk base64 length %d exceeded 48 KiB cap", len(c.Data))
				}
				raw, err := base64.StdEncoding.DecodeString(c.Data)
				if err != nil {
					t.Fatalf("decode chunk %d: %v", c.Seq, err)
				}
				assembled.Write(raw)
				chunkCount++
			} else if ev.done != nil {
				gotDone = *ev.done
				break loop
			}
		case <-timeout:
			t.Fatal("timed out waiting for mcp-fetch-file-done")
		}
	}
	if !gotDone.OK || gotDone.ID != "fetch-1" || gotDone.Filename != "multi-chunk.txt" || gotDone.Size != int64(len(payload)) || gotDone.SHA256 != wantHex {
		t.Fatalf("unexpected done message: %+v", gotDone)
	}
	if chunkCount < 3 {
		t.Fatalf("expected >=3 chunks for ~110 KiB file, got %d", chunkCount)
	}
	if !bytes.Equal(assembled.Bytes(), payload) {
		t.Fatalf("reassembled payload mismatch: got %d bytes want %d bytes", assembled.Len(), len(payload))
	}

	// 2. Blocked path returns ok=false with error cleanly.
	blockedPath := `/etc/sudoers`
	if runtime.GOOS == "windows" {
		blockedPath = `C:\Windows\System32\config\SAM`
	}
	blockedReq, _ := json.Marshal(mcpFetchFileRequest{Type: "mcp-fetch-file", ID: "fetch-2", Path: blockedPath})
	if err := controlDC.SendText(string(blockedReq)); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-eventsCh:
		if ev.done == nil || ev.done.OK || ev.done.ID != "fetch-2" || !strings.Contains(ev.done.Error, "安全策略") {
			t.Fatalf("expected security policy error for %s, got %+v", blockedPath, ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for blocked error reply")
	}

	// 3. restrictedHost rejects mcp-fetch-file cleanly.
	sess.host.options.restrictedHost = true
	restReq, _ := json.Marshal(mcpFetchFileRequest{Type: "mcp-fetch-file", ID: "fetch-3", Path: targetPath})
	if err := controlDC.SendText(string(restReq)); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-eventsCh:
		if ev.done == nil || ev.done.OK || ev.done.ID != "fetch-3" || ev.done.Error == "" {
			t.Fatalf("expected restrictedHost rejection, got %+v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for restrictedHost rejection")
	}
}
