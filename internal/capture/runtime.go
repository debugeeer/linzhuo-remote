package capture

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type runtimeSource struct {
	url    string
	size   int64
	digest string
}

type runtimeArchive struct {
	url          string
	size         int64
	digest       string
	fallback     *runtimeSource
	member       string
	memberSize   int64
	memberDigest string
}

// These hashes pin both the slim single-binary mirror, the upstream Gyan archive,
// and our one cached executable. Refresh them together when updating FFmpeg.
var windowsFFmpeg = runtimeArchive{
	url:    "https://yl.zj-ai.cn/linzhuo/runtime/ffmpeg-9.1-win64-slim.zip",
	size:   40470046,
	digest: "85038285f4c7f60fac7286b9069f5beeed8b1999d39069bc4e6e9f8fcaed0d97",
	fallback: &runtimeSource{
		url:    "https://github.com/GyanD/codexffmpeg/releases/download/9.1/ffmpeg-9.1-essentials_build.zip",
		size:   119467219,
		digest: "b9bbbb3acece000cbeec994f856649354e52c773807841e78908374b24d658fd",
	},
	member:       "ffmpeg-9.1-essentials_build/bin/ffmpeg.exe",
	memberSize:   110590976,
	memberDigest: "ed8f66cb877087a96f5bbb40a2944f0e764f2ad8870d5cb647360d912e62bc07",
}

var windows386FFmpeg = runtimeArchive{
	url:    "https://yl.zj-ai.cn/linzhuo/runtime/ffmpeg-8.1.4-win32-slim.zip",
	size:   48709082,
	digest: "3be1358cd4b3ef050ea3176a556e825a0a679d9ffb1542b928198ee01f6df951",
	fallback: &runtimeSource{
		url:    "https://github.com/defisym/FFmpeg-Builds-Win32/releases/download/autobuild-2026-12-01-01-06/ffmpeg-n8.1.4-win32-gpl-8.1.zip",
		size:   148435974,
		digest: "e0a3483bfa9117568baf4805857bd2765f831dcc38b248777056a7bcce6873d1",
	},
	member:       "ffmpeg-n8.1.4-win32-gpl-8.1/bin/ffmpeg.exe",
	memberSize:   115564046,
	memberDigest: "a2667ce399080a51ada9eee041269c7244f076b31985295807ac07321dee5fd4",
}

var darwinArm64FFmpeg = runtimeArchive{
	url:          "https://yl.zj-ai.cn/linzhuo/runtime/ffmpeg-macos-arm64.zip",
	size:         28623086,
	digest:       "1f66e9a690a7f1c9e60b012379f8869c11818d1797f45b21dbb2f2564ba61ae1",
	member:       "ffmpeg",
	memberSize:   66848272,
	memberDigest: "bc18dd239c4e699e080f0d92d3707004a160da54e12f8d4946e4145080143d40",
}

var darwinAmd64FFmpeg = runtimeArchive{
	url:          "https://yl.zj-ai.cn/linzhuo/runtime/ffmpeg-macos-amd64.zip",
	size:         34064287,
	digest:       "35b3d82cccc2c1d644d49d15f5e57eb913a08ef68f798042c90eecec62c51f1e",
	member:       "ffmpeg",
	memberSize:   95329264,
	memberDigest: "1d6e304464619a50c36dfc9a6a2f08bc124cef7f7901fa66158b9d5df1da9be2",
}

// RuntimeProgress reports download and extraction progress for FFmpeg.
type RuntimeProgress struct {
	Phase    string `json:"phase"`
	Received int64  `json:"received"`
	Total    int64  `json:"total"`
}

// InstallFFmpeg returns the verified FFmpeg runtime in the current user's cache,
// downloading it from the pinned release if it is missing or corrupted.
func InstallFFmpeg(ctx context.Context, onProgress func(RuntimeProgress)) (string, error) {
	var spec runtimeArchive
	var subdir string
	switch {
	case runtime.GOOS == "windows" && runtime.GOARCH == "amd64":
		spec = windowsFFmpeg
		subdir = "ffmpeg-9.1"
	case runtime.GOOS == "windows" && runtime.GOARCH == "386":
		spec = windows386FFmpeg
		subdir = "ffmpeg-8.1.4-win32"
	case runtime.GOOS == "darwin" && runtime.GOARCH == "arm64":
		spec = darwinArm64FFmpeg
		subdir = "ffmpeg-macos-arm64"
	case runtime.GOOS == "darwin" && runtime.GOARCH == "amd64":
		spec = darwinAmd64FFmpeg
		subdir = "ffmpeg-macos-amd64"
	default:
		return "", errors.New("automatic FFmpeg acquisition is available on Windows (x64/x86) and macOS")
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	// Under Windows LocalSystem (LinzhuoService), UserCacheDir points inside
	// C:\Windows\system32\config\systemprofile, which is subject to WOW64
	// redirection on 32-bit builds. Store shared service runtime under ProgramData.
	if runtime.GOOS == "windows" && strings.Contains(strings.ToLower(cache), `\system32\`) {
		progData := strings.TrimSpace(os.Getenv("ProgramData"))
		if progData == "" {
			progData = `C:\ProgramData`
		}
		serviceRuntimeDir := filepath.Join(progData, "Linzhuo", "runtime", subdir)
		if err := os.MkdirAll(serviceRuntimeDir, 0o755); err == nil {
			ctx, cancel := context.WithTimeout(ctx, 8*time.Minute)
			defer cancel()
			client := &http.Client{CheckRedirect: runtimeRedirect}
			return installRuntime(ctx, client, serviceRuntimeDir, spec, onProgress)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Minute)
	defer cancel()
	client := &http.Client{CheckRedirect: runtimeRedirect}
	dir := filepath.Join(cache, "Linzhuo", "runtime", subdir)
	return installRuntime(ctx, client, dir, spec, onProgress)
}

func runtimeRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 5 || req.URL.Scheme != "https" || req.URL.User != nil || (req.URL.Port() != "" && req.URL.Port() != "443") {
		return errors.New("unsafe FFmpeg download redirect")
	}
	switch req.URL.Hostname() {
	case "release-assets.githubusercontent.com", "objects.githubusercontent.com":
		return nil
	case "github.com", "yl.zj-ai.cn":
		if req.URL.Path == via[0].URL.Path {
			return nil
		}
	}
	return errors.New("unexpected FFmpeg download host")
}

func installRuntime(ctx context.Context, client *http.Client, dir string, want runtimeArchive, onProgress func(RuntimeProgress)) (string, error) {
	targetName := path.Base(want.member)
	if targetName == "" || targetName == "." || targetName == "/" {
		targetName = "ffmpeg.exe"
	}
	target := filepath.Join(dir, targetName)
	if matchesRuntime(ctx, target, want) {
		return target, nil
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	report := func(phase string, received, total int64) {
		if onProgress != nil {
			onProgress(RuntimeProgress{Phase: phase, Received: min(received, total), Total: total})
		}
	}
	sources := []runtimeSource{{url: want.url, size: want.size, digest: want.digest}}
	if want.fallback != nil && want.fallback.url != "" && want.fallback.url != want.url {
		sources = append(sources, *want.fallback)
	}
	var archive *os.File
	var used runtimeSource
	var err error
	for _, src := range sources {
		report("downloading", 0, src.size)
		archive, err = downloadRuntime(ctx, client, dir, src, func(received int64) {
			report("downloading", received, src.size)
		})
		if err == nil {
			used = src
			break
		}
		if ctx.Err() != nil {
			break
		}
	}
	if err != nil && ctx.Err() == nil {
		timer := time.NewTimer(750 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-timer.C:
			last := sources[len(sources)-1]
			report("downloading", 0, last.size)
			archive, err = downloadRuntime(ctx, client, dir, last, func(received int64) {
				report("downloading", received, last.size)
			})
			used = last
		}
	}
	if err != nil {
		return "", err
	}
	defer os.Remove(archive.Name())
	defer archive.Close()
	report("extracting", used.size, used.size)
	if err := extractRuntime(ctx, archive, used.size, target, want); err != nil {
		return "", err
	}
	return target, nil
}

func downloadRuntime(ctx context.Context, client *http.Client, dir string, src runtimeSource, onRead func(int64)) (*os.File, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src.url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := client.Do(req)
	if err != nil {
		// Don't put temporary GitHub redirect URLs or their query data in logs.
		if unwrapped := errors.Unwrap(err); unwrapped != nil {
			err = unwrapped
		}
		return nil, fmt.Errorf("download FFmpeg runtime: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("FFmpeg release download returned HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength >= 0 && resp.ContentLength != src.size {
		return nil, errors.New("unexpected FFmpeg archive size")
	}
	archive, err := os.CreateTemp(dir, ".ffmpeg-archive-*.zip")
	if err != nil {
		return nil, err
	}
	if err := copyVerified(ctx, archive, resp.Body, src.size, src.digest, onRead); err != nil {
		_ = archive.Close()
		_ = os.Remove(archive.Name())
		return nil, fmt.Errorf("verify FFmpeg archive: %w", err)
	}
	return archive, nil
}

func extractRuntime(ctx context.Context, archive io.ReaderAt, archiveSize int64, target string, want runtimeArchive) error {
	reader, err := zip.NewReader(archive, archiveSize)
	if err != nil {
		return fmt.Errorf("open FFmpeg release archive: %w", err)
	}
	var executable *zip.File
	for _, member := range reader.File {
		if member.Name == want.member {
			if executable != nil || !member.Mode().IsRegular() || member.UncompressedSize64 != uint64(want.memberSize) {
				return errors.New("invalid FFmpeg executable in the release archive")
			}
			executable = member
		}
	}
	if executable == nil {
		return errors.New("FFmpeg executable is absent from the release archive")
	}
	input, err := executable.Open()
	if err != nil {
		return err
	}
	defer input.Close()
	stage, err := os.CreateTemp(filepath.Dir(target), ".ffmpeg-stage-*.exe")
	if err != nil {
		return err
	}
	defer os.Remove(stage.Name())
	defer stage.Close()
	if err := copyVerified(ctx, stage, input, want.memberSize, want.memberDigest, nil); err != nil {
		return fmt.Errorf("verify FFmpeg executable: %w", err)
	}
	if err := stage.Chmod(0o755); err != nil {
		return err
	}
	if err := stage.Sync(); err != nil {
		return err
	}
	if err := stage.Close(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Rename(stage.Name(), target); err != nil && !matchesRuntime(ctx, target, want) {
		return err
	}
	return nil
}

func matchesRuntime(ctx context.Context, target string, want runtimeArchive) bool {
	info, err := os.Lstat(target)
	if err != nil || !info.Mode().IsRegular() || info.Size() != want.memberSize {
		return false
	}
	f, err := os.Open(target)
	if err != nil {
		return false
	}
	defer f.Close()
	return copyVerified(ctx, io.Discard, f, want.memberSize, want.memberDigest, nil) == nil
}

func copyVerified(ctx context.Context, dst io.Writer, src io.Reader, expectedSize int64, expectedHash string, onRead func(int64)) error {
	hash := sha256.New()
	reader := &runtimeReader{ctx: ctx, src: src, onRead: onRead}
	size, err := io.Copy(io.MultiWriter(dst, hash), io.LimitReader(reader, expectedSize+1))
	if err != nil {
		return err
	}
	if size != expectedSize || hex.EncodeToString(hash.Sum(nil)) != expectedHash {
		return errors.New("size or SHA-256 verification failed")
	}
	return nil
}

type runtimeReader struct {
	ctx    context.Context
	src    io.Reader
	onRead func(int64)
	read   int64
}

func (r *runtimeReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.src.Read(p)
	if n > 0 {
		r.read += int64(n)
		if r.onRead != nil {
			r.onRead(r.read)
		}
	}
	return n, err
}
