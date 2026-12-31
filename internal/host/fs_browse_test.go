package host

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lanremote/internal/pairing"
)

func newTestFSHost(t *testing.T, denyFiles, restricted bool) (pairing.Invite, *httptest.Server, *http.Client) {
	t.Helper()
	invite, cert, err := pairing.New(netip.MustParseAddrPort("127.0.0.1:48731"))
	if err != nil {
		t.Fatalf("pairing.New: %v", err)
	}
	handler := NewFSBrowseHandler(invite, denyFiles, restricted)
	ts := httptest.NewUnstartedServer(handler)
	ts.TLS = &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
	}
	ts.StartTLS()
	t.Cleanup(ts.Close)

	liveInvite, err := invite.WithEndpoint(ts.Listener.Addr().String())
	if err != nil {
		t.Fatalf("WithEndpoint: %v", err)
	}
	client := &http.Client{
		Transport: &http.Transport{
			DialContext:     liveInvite.DialContext,
			TLSClientConfig: liveInvite.TLSConfig(),
		},
	}
	return liveInvite, ts, client
}

func doFSReq(t *testing.T, client *http.Client, invite pairing.Invite, method, targetURL string, body io.Reader, contentType string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, targetURL, body)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if invite.Token != "" {
		req.Header.Set("Authorization", "Bearer "+invite.Token)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("Do %s %s: %v", method, targetURL, err)
	}
	return resp
}

func TestFSBrowseAuthAndPolicyEnforcement(t *testing.T) {
	// 1. Missing or wrong Bearer token -> 401.
	inv, _, client := newTestFSHost(t, false, false)
	badInv := inv
	badInv.Token = "wrong-token"
	resp := doFSReq(t, client, badInv, http.MethodGet, "https://"+inv.Authority()+"/fs/roots", nil, "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong token status = %d, want 401", resp.StatusCode)
	}

	// 2. DenyFiles policy -> 403 with exact Chinese message.
	invDeny, _, clientDeny := newTestFSHost(t, true, false)
	for _, ep := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/fs/roots", ""},
		{http.MethodGet, "/fs/list?path=" + url.QueryEscape(t.TempDir()), ""},
		{http.MethodPost, "/fs/mkdir", `{"dir":"` + strings.ReplaceAll(t.TempDir(), `\`, `\\`) + `","name":"sub"}`},
		{http.MethodPost, "/fs/delete", `{"path":"` + strings.ReplaceAll(t.TempDir(), `\`, `\\`) + `","recursive":false}`},
	} {
		var bodyReader io.Reader
		ct := ""
		if ep.body != "" {
			bodyReader = strings.NewReader(ep.body)
			ct = "application/json"
		}
		r := doFSReq(t, clientDeny, invDeny, ep.method, "https://"+invDeny.Authority()+ep.path, bodyReader, ct)
		raw, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if r.StatusCode != http.StatusForbidden {
			t.Fatalf("DenyFiles %s %s status = %d, want 403 (body=%s)", ep.method, ep.path, r.StatusCode, raw)
		}
		if !strings.Contains(string(raw), "机主已关闭文件传输权限") {
			t.Fatalf("DenyFiles body = %q, want permission message", string(raw))
		}
	}

	// 3. restrictedHost -> 403.
	invRestr, _, clientRestr := newTestFSHost(t, false, true)
	r := doFSReq(t, clientRestr, invRestr, http.MethodGet, "https://"+invRestr.Authority()+"/fs/roots", nil, "")
	r.Body.Close()
	if r.StatusCode != http.StatusForbidden {
		t.Fatalf("restrictedHost status = %d, want 403", r.StatusCode)
	}
}

func TestFSBrowseRootsListSortAndTruncate(t *testing.T) {
	inv, _, client := newTestFSHost(t, false, false)
	baseURL := "https://" + inv.Authority()

	// GET /fs/roots
	r := doFSReq(t, client, inv, http.MethodGet, baseURL+"/fs/roots", nil, "")
	defer r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("GET /fs/roots status = %d, want 200", r.StatusCode)
	}
	var roots FSRootsResponse
	if err := json.NewDecoder(r.Body).Decode(&roots); err != nil {
		t.Fatalf("decode roots: %v", err)
	}
	if len(roots.Roots) == 0 || roots.Separator == "" || roots.OS == "" {
		t.Fatalf("unexpected roots response: %+v", roots)
	}

	// Prepare temp directory with unsorted dirs & files.
	dir := t.TempDir()
	for _, sub := range []string{"zeta-dir", "Alpha-dir"} {
		if err := os.Mkdir(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, fn := range []string{"notes.TXT", "Archive.zip", "beta.md"} {
		if err := os.WriteFile(filepath.Join(dir, fn), []byte("hello"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	lr := doFSReq(t, client, inv, http.MethodGet, baseURL+"/fs/list?path="+url.QueryEscape(dir), nil, "")
	defer lr.Body.Close()
	if lr.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(lr.Body)
		t.Fatalf("GET /fs/list status = %d: %s", lr.StatusCode, raw)
	}
	var listed FSListResponse
	if err := json.NewDecoder(lr.Body).Decode(&listed); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if listed.Truncated {
		t.Fatalf("expected truncated=false")
	}
	wantNames := []string{"Alpha-dir", "zeta-dir", "Archive.zip", "beta.md", "notes.TXT"}
	if len(listed.Entries) != len(wantNames) {
		t.Fatalf("entries len = %d, want %d: %+v", len(listed.Entries), len(wantNames), listed.Entries)
	}
	for i, want := range wantNames {
		if listed.Entries[i].Name != want {
			t.Fatalf("entry[%d].Name = %q, want %q", i, listed.Entries[i].Name, want)
		}
	}
	if !listed.Entries[0].IsDir || !listed.Entries[1].IsDir || listed.Entries[2].IsDir {
		t.Fatalf("dirs-first ordering broken: %+v", listed.Entries)
	}
	if listed.Entries[4].Ext != ".txt" {
		t.Fatalf("ext = %q, want .txt", listed.Entries[4].Ext)
	}
	if listed.Parent == "" {
		t.Fatalf("expected non-empty parent for %q", listed.Path)
	}

	// Verify MaxFSListEntries (2000) cap sets truncated=true and preserves dirs-first sorting.
	bigDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(bigDir, "z-always-first"), 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < MaxFSListEntries+15; i++ {
		f, err := os.Create(filepath.Join(bigDir, "f-"+string(rune('a'+i/676))+string(rune('a'+(i/26)%26))+string(rune('a'+i%26))+".txt"))
		if err != nil {
			t.Fatal(err)
		}
		_ = f.Close()
	}
	bigRes, err := FSListDir(bigDir)
	if err != nil {
		t.Fatalf("FSListDir(bigDir): %v", err)
	}
	if !bigRes.Truncated || len(bigRes.Entries) != MaxFSListEntries {
		t.Fatalf("bigDir len=%d truncated=%v, want len=%d truncated=true", len(bigRes.Entries), bigRes.Truncated, MaxFSListEntries)
	}
	if !bigRes.Entries[0].IsDir || bigRes.Entries[0].Name != "z-always-first" {
		t.Fatalf("expected directory sorted first in truncated listing, got %+v", bigRes.Entries[0])
	}
}

func TestFSBrowseStreamingUploadDownloadRoundtrip(t *testing.T) {
	inv, _, client := newTestFSHost(t, false, false)
	baseURL := "https://" + inv.Authority()
	dir := t.TempDir()

	// Create 3 MiB random payload to exercise multi-chunk streaming.
	payload := make([]byte, 3<<20+137)
	if _, err := rand.Read(payload); err != nil {
		t.Fatal(err)
	}
	wantHash := sha256.Sum256(payload)

	// 1. Upload report.bin (overwrite=0)
	upURL := baseURL + "/fs/upload?dir=" + url.QueryEscape(dir) + "&name=" + url.QueryEscape("report.bin") + "&overwrite=0"
	ur := doFSReq(t, client, inv, http.MethodPost, upURL, bytes.NewReader(payload), "application/octet-stream")
	var upRes FSUploadResponse
	if ur.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(ur.Body)
		ur.Body.Close()
		t.Fatalf("upload 1 status = %d: %s", ur.StatusCode, raw)
	}
	if err := json.NewDecoder(ur.Body).Decode(&upRes); err != nil {
		ur.Body.Close()
		t.Fatal(err)
	}
	ur.Body.Close()
	if upRes.Name != "report.bin" || upRes.Size != int64(len(payload)) {
		t.Fatalf("unexpected upload 1 response: %+v", upRes)
	}

	// 2. Upload again with overwrite=0 -> auto-suffixes "report (1).bin"
	ur2 := doFSReq(t, client, inv, http.MethodPost, upURL, bytes.NewReader([]byte("second")), "application/octet-stream")
	var upRes2 FSUploadResponse
	if ur2.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(ur2.Body)
		ur2.Body.Close()
		t.Fatalf("upload 2 status = %d: %s", ur2.StatusCode, raw)
	}
	_ = json.NewDecoder(ur2.Body).Decode(&upRes2)
	ur2.Body.Close()
	if upRes2.Name != "report (1).bin" {
		t.Fatalf("auto-suffix name = %q, want %q", upRes2.Name, "report (1).bin")
	}

	// 3. Download report.bin and verify SHA-256 roundtrip.
	dlURL := baseURL + "/fs/download?path=" + url.QueryEscape(upRes.Path)
	dr := doFSReq(t, client, inv, http.MethodGet, dlURL, nil, "")
	if dr.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(dr.Body)
		dr.Body.Close()
		t.Fatalf("download status = %d: %s", dr.StatusCode, raw)
	}
	gotBytes, err := io.ReadAll(dr.Body)
	dr.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if sha256.Sum256(gotBytes) != wantHash {
		t.Fatalf("downloaded payload hash mismatch (got %d bytes, want %d)", len(gotBytes), len(payload))
	}

	// 4. Upload overwrite=1 replaces report.bin atomically.
	upOverURL := baseURL + "/fs/upload?dir=" + url.QueryEscape(dir) + "&name=" + url.QueryEscape("report.bin") + "&overwrite=1"
	ur3 := doFSReq(t, client, inv, http.MethodPost, upOverURL, bytes.NewReader([]byte("overwritten")), "application/octet-stream")
	ur3.Body.Close()
	if ur3.StatusCode != http.StatusOK {
		t.Fatalf("overwrite upload status = %d, want 200", ur3.StatusCode)
	}
	gotAfter, err := os.ReadFile(filepath.Join(dir, "report.bin"))
	if err != nil || string(gotAfter) != "overwritten" {
		t.Fatalf("after overwrite = %q, err=%v", gotAfter, err)
	}
}

func TestFSBrowseMkdirRenameDelete(t *testing.T) {
	inv, _, client := newTestFSHost(t, false, false)
	baseURL := "https://" + inv.Authority()
	dir := t.TempDir()

	// Mkdir
	mkBody, _ := json.Marshal(map[string]any{"dir": dir, "name": "Projects"})
	r := doFSReq(t, client, inv, http.MethodPost, baseURL+"/fs/mkdir", bytes.NewReader(mkBody), "application/json")
	var mkRes FSNodeResponse
	if r.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(r.Body)
		r.Body.Close()
		t.Fatalf("mkdir status = %d: %s", r.StatusCode, raw)
	}
	_ = json.NewDecoder(r.Body).Decode(&mkRes)
	r.Body.Close()
	if mkRes.Name != "Projects" {
		t.Fatalf("mkdir name = %q", mkRes.Name)
	}

	// Create nested file inside Projects
	nestedFile := filepath.Join(mkRes.Path, "hello.txt")
	if err := os.WriteFile(nestedFile, []byte("abc"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Rename Projects -> Archive
	renBody, _ := json.Marshal(map[string]any{"path": mkRes.Path, "newName": "Archive"})
	r2 := doFSReq(t, client, inv, http.MethodPost, baseURL+"/fs/rename", bytes.NewReader(renBody), "application/json")
	var renRes FSNodeResponse
	if r2.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(r2.Body)
		r2.Body.Close()
		t.Fatalf("rename status = %d: %s", r2.StatusCode, raw)
	}
	_ = json.NewDecoder(r2.Body).Decode(&renRes)
	r2.Body.Close()
	if renRes.Name != "Archive" {
		t.Fatalf("rename name = %q", renRes.Name)
	}
	if _, err := os.Stat(filepath.Join(renRes.Path, "hello.txt")); err != nil {
		t.Fatalf("nested file missing after rename: %v", err)
	}

	// Non-recursive delete of non-empty folder -> 409 Conflict
	delNonRec, _ := json.Marshal(map[string]any{"path": renRes.Path, "recursive": false})
	r3 := doFSReq(t, client, inv, http.MethodPost, baseURL+"/fs/delete", bytes.NewReader(delNonRec), "application/json")
	r3.Body.Close()
	if r3.StatusCode != http.StatusConflict {
		t.Fatalf("non-recursive delete non-empty dir status = %d, want 409", r3.StatusCode)
	}

	// Recursive delete -> 200 OK
	delRec, _ := json.Marshal(map[string]any{"path": renRes.Path, "recursive": true})
	r4 := doFSReq(t, client, inv, http.MethodPost, baseURL+"/fs/delete", bytes.NewReader(delRec), "application/json")
	r4.Body.Close()
	if r4.StatusCode != http.StatusOK {
		t.Fatalf("recursive delete status = %d, want 200", r4.StatusCode)
	}
	if _, err := os.Stat(renRes.Path); !os.IsNotExist(err) {
		t.Fatalf("expected deleted dir to be gone, err=%v", err)
	}
}

func TestFSBrowseSecurityRejections(t *testing.T) {
	inv, _, client := newTestFSHost(t, false, false)
	baseURL := "https://" + inv.Authority()
	dir := t.TempDir()

	// Seed sensitive Linzhuo credential filenames inside temp dir.
	blockedFiles := []string{
		"mcp-hub.json",
		"owner-invites.json",
		"host-identity.pem",
		"hub-identity.pem",
		"service-access.json",
	}
	for _, fn := range blockedFiles {
		full := filepath.Join(dir, fn)
		if err := os.WriteFile(full, []byte("secret"), 0o600); err != nil {
			t.Fatal(err)
		}
		// Reject download (403)
		dr := doFSReq(t, client, inv, http.MethodGet, baseURL+"/fs/download?path="+url.QueryEscape(full), nil, "")
		dr.Body.Close()
		if dr.StatusCode != http.StatusForbidden {
			t.Fatalf("download %s status = %d, want 403", fn, dr.StatusCode)
		}
		// Reject upload overwrite (403)
		upURL := baseURL + "/fs/upload?dir=" + url.QueryEscape(dir) + "&name=" + url.QueryEscape(fn) + "&overwrite=1"
		ur := doFSReq(t, client, inv, http.MethodPost, upURL, strings.NewReader("pwn"), "application/octet-stream")
		ur.Body.Close()
		if ur.StatusCode != http.StatusForbidden {
			t.Fatalf("upload %s status = %d, want 403", fn, ur.StatusCode)
		}
		// Reject delete (403)
		delBody, _ := json.Marshal(map[string]any{"path": full, "recursive": false})
		delR := doFSReq(t, client, inv, http.MethodPost, baseURL+"/fs/delete", bytes.NewReader(delBody), "application/json")
		delR.Body.Close()
		if delR.StatusCode != http.StatusForbidden {
			t.Fatalf("delete %s status = %d, want 403", fn, delR.StatusCode)
		}
	}

	// Reject directory traversal & bad names in upload/mkdir/rename.
	for _, badName := range []string{"..", "../evil.txt", `sub\file.txt`, "sub/file.txt", "bad\x00name", "CON", "NUL.txt"} {
		upURL := baseURL + "/fs/upload?dir=" + url.QueryEscape(dir) + "&name=" + url.QueryEscape(badName)
		ur := doFSReq(t, client, inv, http.MethodPost, upURL, strings.NewReader("x"), "application/octet-stream")
		ur.Body.Close()
		if ur.StatusCode != http.StatusBadRequest && ur.StatusCode != http.StatusForbidden {
			t.Fatalf("upload bad name %q status = %d, want 400/403", badName, ur.StatusCode)
		}

		mkBody, _ := json.Marshal(map[string]any{"dir": dir, "name": badName})
		mr := doFSReq(t, client, inv, http.MethodPost, baseURL+"/fs/mkdir", bytes.NewReader(mkBody), "application/json")
		mr.Body.Close()
		if mr.StatusCode != http.StatusBadRequest && mr.StatusCode != http.StatusForbidden {
			t.Fatalf("mkdir bad name %q status = %d, want 400/403", badName, mr.StatusCode)
		}
	}

	// Reject downloading a directory.
	dr := doFSReq(t, client, inv, http.MethodGet, baseURL+"/fs/download?path="+url.QueryEscape(dir), nil, "")
	dr.Body.Close()
	if dr.StatusCode != http.StatusBadRequest {
		t.Fatalf("download dir status = %d, want 400", dr.StatusCode)
	}

	// Reject NUL byte in list path.
	lr := doFSReq(t, client, inv, http.MethodGet, baseURL+"/fs/list?path="+url.QueryEscape(dir+"\x00sub"), nil, "")
	lr.Body.Close()
	if lr.StatusCode != http.StatusBadRequest {
		t.Fatalf("list NUL byte status = %d, want 400", lr.StatusCode)
	}

	// Reject blocked Linzhuo config directory listing.
	fakeLinzhuo := filepath.Join(dir, "AppData", "Roaming", "Linzhuo")
	if err := os.MkdirAll(fakeLinzhuo, 0o755); err != nil {
		t.Fatal(err)
	}
	lr2 := doFSReq(t, client, inv, http.MethodGet, baseURL+"/fs/list?path="+url.QueryEscape(fakeLinzhuo), nil, "")
	lr2.Body.Close()
	if lr2.StatusCode != http.StatusForbidden {
		t.Fatalf("list Linzhuo appdata status = %d, want 403", lr2.StatusCode)
	}

	// Strictly refuse deleting drive/OS/home/Linzhuo roots.
	protectedCases := []struct {
		path string
		home string
	}{
		{`C:\`, `C:\Users\Alice`},
		{`C:`, `C:\Users\Alice`},
		{`D:\`, `C:\Users\Alice`},
		{`C:\Windows`, `C:\Users\Alice`},
		{`C:\Windows\System32`, `C:\Users\Alice`},
		{`C:\Users\Alice`, `C:\Users\Alice`},
		{`C:\Users`, `C:\Users\Alice`},
		{`C:\Users\Alice\AppData`, `C:\Users\Alice`},
		{`C:\Users\Alice\AppData\Roaming\Linzhuo`, `C:\Users\Alice`},
		{`/`, `/Users/alice`},
		{`/System`, `/Users/alice`},
		{`/System/Library`, `/Users/alice`},
		{`/etc`, `/home/alice`},
		{`/etc/passwd`, `/home/alice`},
		{`/Users/alice`, `/Users/alice`},
		{`/home/alice`, `/home/alice`},
		{`/home/alice/.config/Linzhuo`, `/home/alice`},
	}
	for _, tc := range protectedCases {
		if protected, _ := IsProtectedDeletePath(tc.path, tc.home); !protected {
			t.Fatalf("expected IsProtectedDeletePath(%q, %q) = true", tc.path, tc.home)
		}
	}

	// Also verify HTTP POST /fs/delete refuses home root and OS root directly.
	homeDir, err := os.UserHomeDir()
	if err == nil && homeDir != "" {
		delHome, _ := json.Marshal(map[string]any{"path": homeDir, "recursive": true})
		rHome := doFSReq(t, client, inv, http.MethodPost, baseURL+"/fs/delete", bytes.NewReader(delHome), "application/json")
		rHome.Body.Close()
		if rHome.StatusCode != http.StatusForbidden {
			t.Fatalf("delete home root status = %d, want 403", rHome.StatusCode)
		}
	}
	delLinzhuo, _ := json.Marshal(map[string]any{"path": fakeLinzhuo, "recursive": true})
	rLz := doFSReq(t, client, inv, http.MethodPost, baseURL+"/fs/delete", bytes.NewReader(delLinzhuo), "application/json")
	rLz.Body.Close()
	if rLz.StatusCode != http.StatusForbidden {
		t.Fatalf("delete Linzhuo appdata status = %d, want 403", rLz.StatusCode)
	}
}

func TestFSBrowsePreview(t *testing.T) {
	inv, _, client := newTestFSHost(t, false, false)
	baseURL := "https://" + inv.Authority()
	dir := t.TempDir()

	// 1. Safe raster image preview (minimal valid 1x1 PNG).
	pngBytes := []byte{
		0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
		0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
		0x89, 0x00, 0x00, 0x00, 0x0a, 0x49, 0x44, 0x41,
		0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
		0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00,
		0x00, 0x00, 0x00, 0x49, 0x45, 0x4e, 0x44, 0xae,
		0x42, 0x60, 0x82,
	}
	pngPath := filepath.Join(dir, "sample.png")
	if err := os.WriteFile(pngPath, pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	resp := doFSReq(t, client, inv, http.MethodGet, baseURL+"/fs/preview?path="+url.QueryEscape(pngPath), nil, "")
	gotPNG, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PNG preview status = %d, want 200 (body=%s)", resp.StatusCode, gotPNG)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "image/png" {
		t.Fatalf("PNG Content-Type = %q, want image/png", ct)
	}
	if resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing nosniff header: %q", resp.Header.Get("X-Content-Type-Options"))
	}
	if resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", resp.Header.Get("Cache-Control"))
	}
	if !strings.Contains(resp.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("CSP = %q, want sandbox", resp.Header.Get("Content-Security-Policy"))
	}
	if resp.Header.Get("X-Linzhuo-Preview-Kind") != "image" {
		t.Fatalf("preview kind = %q, want image", resp.Header.Get("X-Linzhuo-Preview-Kind"))
	}
	if !bytes.Equal(gotPNG, pngBytes) {
		t.Fatalf("PNG body mismatch: got %d bytes, want %d", len(gotPNG), len(pngBytes))
	}

	// 2. SVG must never be served as executable image/svg+xml; served as text/plain + sandbox.
	svgPath := filepath.Join(dir, "vector.svg")
	svgBody := `<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`
	if err := os.WriteFile(svgPath, []byte(svgBody), 0o644); err != nil {
		t.Fatal(err)
	}
	svgResp := doFSReq(t, client, inv, http.MethodGet, baseURL+"/fs/preview?path="+url.QueryEscape(svgPath), nil, "")
	gotSVG, _ := io.ReadAll(svgResp.Body)
	svgResp.Body.Close()
	if svgResp.StatusCode != http.StatusOK {
		t.Fatalf("SVG preview status = %d, want 200", svgResp.StatusCode)
	}
	if !strings.HasPrefix(svgResp.Header.Get("Content-Type"), "text/plain") {
		t.Fatalf("SVG Content-Type = %q, want text/plain", svgResp.Header.Get("Content-Type"))
	}
	if !strings.Contains(svgResp.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("SVG CSP = %q, want sandbox", svgResp.Header.Get("Content-Security-Policy"))
	}
	if string(gotSVG) != svgBody {
		t.Fatalf("SVG body mismatch")
	}

	// 3. UTF-8 text preview (including multi-byte Chinese crossing the 8 KiB sniff boundary).
	utf8Chunk := strings.Repeat("邻桌局域网远控日志记录\n", 400) // ~13.2 KiB (> 8 KiB sniff window)
	noExtPath := filepath.Join(dir, "Makefile")
	if err := os.WriteFile(noExtPath, []byte(utf8Chunk), 0o644); err != nil {
		t.Fatal(err)
	}
	txtResp := doFSReq(t, client, inv, http.MethodGet, baseURL+"/fs/preview?path="+url.QueryEscape(noExtPath), nil, "")
	gotTxt, _ := io.ReadAll(txtResp.Body)
	txtResp.Body.Close()
	if txtResp.StatusCode != http.StatusOK {
		t.Fatalf("UTF-8 preview status = %d, want 200 (body=%s)", txtResp.StatusCode, gotTxt)
	}
	if !strings.HasPrefix(txtResp.Header.Get("Content-Type"), "text/plain") {
		t.Fatalf("UTF-8 Content-Type = %q, want text/plain", txtResp.Header.Get("Content-Type"))
	}
	if string(gotTxt) != utf8Chunk {
		t.Fatalf("UTF-8 body mismatch (got %d bytes, want %d)", len(gotTxt), len(utf8Chunk))
	}

	// 4. Oversize image (> 4 MiB) -> 413 with friendly Chinese message.
	bigPNG := filepath.Join(dir, "huge.png")
	if err := os.WriteFile(bigPNG, append(pngBytes, make([]byte, MaxFSPreviewImageBytes)...), 0o644); err != nil {
		t.Fatal(err)
	}
	rBigImg := doFSReq(t, client, inv, http.MethodGet, baseURL+"/fs/preview?path="+url.QueryEscape(bigPNG), nil, "")
	rawBigImg, _ := io.ReadAll(rBigImg.Body)
	rBigImg.Body.Close()
	if rBigImg.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize image status = %d, want 413 (body=%s)", rBigImg.StatusCode, rawBigImg)
	}
	if !strings.Contains(string(rawBigImg), "文件过大，暂不支持预览，请直接下载") {
		t.Fatalf("oversize image body = %q", string(rawBigImg))
	}

	// 5. Oversize text (> 512 KiB) -> 413.
	bigTxt := filepath.Join(dir, "huge.log")
	if err := os.WriteFile(bigTxt, bytes.Repeat([]byte("A"), MaxFSPreviewTextBytes+1), 0o644); err != nil {
		t.Fatal(err)
	}
	rBigTxt := doFSReq(t, client, inv, http.MethodGet, baseURL+"/fs/preview?path="+url.QueryEscape(bigTxt), nil, "")
	rawBigTxt, _ := io.ReadAll(rBigTxt.Body)
	rBigTxt.Body.Close()
	if rBigTxt.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize text status = %d, want 413 (body=%s)", rBigTxt.StatusCode, rawBigTxt)
	}
	if !strings.Contains(string(rawBigTxt), "文件过大，暂不支持预览，请直接下载") {
		t.Fatalf("oversize text body = %q", string(rawBigTxt))
	}

	// 6. Binary non-image files -> 415.
	binPath := filepath.Join(dir, "blob.bin")
	if err := os.WriteFile(binPath, []byte{0x7f, 'E', 'L', 'F', 0x00, 0x01, 0xff}, 0o644); err != nil {
		t.Fatal(err)
	}
	pdfPath := filepath.Join(dir, "doc.pdf")
	if err := os.WriteFile(pdfPath, []byte("%PDF-1.4\n1 0 obj\n<<>>\nendobj\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{binPath, pdfPath} {
		rb := doFSReq(t, client, inv, http.MethodGet, baseURL+"/fs/preview?path="+url.QueryEscape(p), nil, "")
		rawB, _ := io.ReadAll(rb.Body)
		rb.Body.Close()
		if rb.StatusCode != http.StatusUnsupportedMediaType {
			t.Fatalf("binary preview %s status = %d, want 415 (body=%s)", filepath.Base(p), rb.StatusCode, rawB)
		}
		if !strings.Contains(string(rawB), "暂不支持预览此文件类型") {
			t.Fatalf("binary preview %s body = %q", filepath.Base(p), string(rawB))
		}
	}

	// 7. Directory -> 400; relative/traversal -> 400; blocked Linzhuo file -> 403.
	rDir := doFSReq(t, client, inv, http.MethodGet, baseURL+"/fs/preview?path="+url.QueryEscape(dir), nil, "")
	rDir.Body.Close()
	if rDir.StatusCode != http.StatusBadRequest {
		t.Fatalf("preview dir status = %d, want 400", rDir.StatusCode)
	}
	rRel := doFSReq(t, client, inv, http.MethodGet, baseURL+"/fs/preview?path="+url.QueryEscape("../secret.txt"), nil, "")
	rRel.Body.Close()
	if rRel.StatusCode != http.StatusBadRequest {
		t.Fatalf("preview relative path status = %d, want 400", rRel.StatusCode)
	}
	secretPath := filepath.Join(dir, "owner-invites.json")
	if err := os.WriteFile(secretPath, []byte(`["secret"]`), 0o600); err != nil {
		t.Fatal(err)
	}
	rSec := doFSReq(t, client, inv, http.MethodGet, baseURL+"/fs/preview?path="+url.QueryEscape(secretPath), nil, "")
	rSec.Body.Close()
	if rSec.StatusCode != http.StatusForbidden {
		t.Fatalf("preview blocked file status = %d, want 403", rSec.StatusCode)
	}

	// 8. Auth, DenyFiles, and restrictedHost enforcement on /fs/preview.
	badInv := inv
	badInv.Token = "wrong-token"
	rUnauth := doFSReq(t, client, badInv, http.MethodGet, baseURL+"/fs/preview?path="+url.QueryEscape(pngPath), nil, "")
	rUnauth.Body.Close()
	if rUnauth.StatusCode != http.StatusUnauthorized {
		t.Fatalf("preview bad token status = %d, want 401", rUnauth.StatusCode)
	}
	invDeny, _, clientDeny := newTestFSHost(t, true, false)
	rDeny := doFSReq(t, clientDeny, invDeny, http.MethodGet, "https://"+invDeny.Authority()+"/fs/preview?path="+url.QueryEscape(pngPath), nil, "")
	rDeny.Body.Close()
	if rDeny.StatusCode != http.StatusForbidden {
		t.Fatalf("preview DenyFiles status = %d, want 403", rDeny.StatusCode)
	}
	invRestr, _, clientRestr := newTestFSHost(t, false, true)
	rRestr := doFSReq(t, clientRestr, invRestr, http.MethodGet, "https://"+invRestr.Authority()+"/fs/preview?path="+url.QueryEscape(pngPath), nil, "")
	rRestr.Body.Close()
	if rRestr.StatusCode != http.StatusForbidden {
		t.Fatalf("preview restrictedHost status = %d, want 403", rRestr.StatusCode)
	}
}
