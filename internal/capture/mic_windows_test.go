package capture

import (
	"archive/zip"
	"encoding/binary"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMatchVirtualMicPairSupportsDefaultAndRenamedVBCable(t *testing.T) {
	renders := []wasapiEndpointDesc{
		{id: "{r0}", name: "扬声器 (Realtek(R) Audio)"},
		{id: "{r1}", name: "CABLE In 16ch (VB-Audio Virtual Cable)"},
		{id: "{r2}", name: "CABLE Input (VB-Audio Virtual Cable)"},
	}
	captures := []wasapiEndpointDesc{
		{id: "{c0}", name: "麦克风阵列 (Realtek(R) Audio)"},
		{id: "{c1}", name: "XLive Studio (VB-Audio Virtual Cable)"},
	}
	info, ok := matchVirtualMicPair(renders, captures)
	if !ok {
		t.Fatal("expected VB-Audio Virtual Cable pair to match")
	}
	if info.RenderID != "{r2}" || info.CaptureID != "{c1}" {
		t.Fatalf("unexpected pair: %+v", info)
	}
}

func TestMatchVirtualMicPairNoVirtualCable(t *testing.T) {
	renders := []wasapiEndpointDesc{{id: "{r0}", name: "扬声器 (Realtek(R) Audio)"}}
	captures := []wasapiEndpointDesc{{id: "{c0}", name: "麦克风阵列 (Realtek(R) Audio)"}}
	if _, ok := matchVirtualMicPair(renders, captures); ok {
		t.Fatal("physical audio devices should not be matched as a virtual mic cable")
	}
}

func TestFindVirtualMicProbe(t *testing.T) {
	info, ok := FindVirtualMic()
	t.Logf("FindVirtualMic: ok=%v info=%+v", ok, info)
	name, problem := MicStatus()
	t.Logf("MicStatus: name=%q problem=%q", name, problem)
}

func TestMicNormalizeRTPOnSSRCChange(t *testing.T) {
	sink := &MicSink{}
	makePkt := func(seq uint16, ts, ssrc uint32) []byte {
		buf := make([]byte, 15)
		buf[0] = 0x80
		buf[1] = audioPayloadType
		binary.BigEndian.PutUint16(buf[2:4], seq)
		binary.BigEndian.PutUint32(buf[4:8], ts)
		binary.BigEndian.PutUint32(buf[8:12], ssrc)
		return buf
	}

	t0 := time.Date(2026, 12, 5, 17, 0, 0, 0, time.UTC)
	p1 := makePkt(100, 48000, 0x11112222)
	sink.normalizeRTP(p1, t0)
	if seq := binary.BigEndian.Uint16(p1[2:4]); seq != 100 {
		t.Fatalf("p1 seq = %d, want 100", seq)
	}
	if ssrc := binary.BigEndian.Uint32(p1[8:12]); ssrc != 0x11112222 {
		t.Fatalf("p1 ssrc = %x, want 11112222", ssrc)
	}

	// Simulate controller mic restarting with a brand-new SSRC, seq=1, ts=960 after 100ms.
	p2 := makePkt(1, 960, 0x99998888)
	sink.normalizeRTP(p2, t0.Add(100*time.Millisecond))
	if seq := binary.BigEndian.Uint16(p2[2:4]); seq != 101 {
		t.Fatalf("p2 seq = %d, want 101", seq)
	}
	if ts := binary.BigEndian.Uint32(p2[4:8]); ts != 48000+4800 {
		t.Fatalf("p2 ts = %d, want %d", ts, 48000+4800)
	}
	if ssrc := binary.BigEndian.Uint32(p2[8:12]); ssrc != 0x11112222 {
		t.Fatalf("p2 ssrc = %x, want original 11112222", ssrc)
	}

	// Next packet on new SSRC continues smoothly.
	p3 := makePkt(2, 1920, 0x99998888)
	sink.normalizeRTP(p3, t0.Add(120*time.Millisecond))
	if seq := binary.BigEndian.Uint16(p3[2:4]); seq != 102 {
		t.Fatalf("p3 seq = %d, want 102", seq)
	}
	if ts := binary.BigEndian.Uint32(p3[4:8]); ts != 48000+4800+960 {
		t.Fatalf("p3 ts = %d, want %d", ts, 48000+4800+960)
	}
}

func TestProcessAlive(t *testing.T) {
	if !processAlive(os.Getpid()) {
		t.Fatal("current process must be reported alive")
	}
	if processAlive(0) || processAlive(-1) {
		t.Fatal("invalid PID must not be reported alive")
	}
}

func TestIsOfficialVBAudioHost(t *testing.T) {
	for _, good := range []string{
		"https://download.vb-audio.com/Download_CABLE/VBCABLE_Driver_Pack46.zip",
		"https://vb-audio.com/Cable/",
	} {
		u, _ := url.Parse(good)
		if !isOfficialVBAudioHost(u) {
			t.Fatalf("expected official host for %s", good)
		}
	}
	for _, bad := range []string{
		"http://download.vb-audio.com/a.zip",
		"https://evil-vb-audio.com/a.zip",
		"https://example.com/VBCABLE.zip",
	} {
		u, _ := url.Parse(bad)
		if isOfficialVBAudioHost(u) {
			t.Fatalf("rejected host %s was wrongly accepted", bad)
		}
	}
}

func TestAllowedDriverHosts(t *testing.T) {
	for _, good := range []string{
		"https://yl.zj-ai.cn/linzhuo/runtime/VBCABLE_Driver_Pack46.zip",
		"https://download.vb-audio.com/Download_CABLE/VBCABLE_Driver_Pack46.zip",
	} {
		u, _ := url.Parse(good)
		if !isAllowedVBCableHost(u) {
			t.Fatalf("expected allowed VB-Cable host for %s", good)
		}
	}
	for _, bad := range []string{
		"https://yl.zj-ai.cn/other/VBCABLE_Driver_Pack46.zip",
		"https://yl.zj-ai.cn:444/linzhuo/runtime/VBCABLE_Driver_Pack46.zip",
		"http://yl.zj-ai.cn/linzhuo/runtime/VBCABLE_Driver_Pack46.zip",
		"https://example.com/linzhuo/runtime/VBCABLE_Driver_Pack46.zip",
	} {
		u, _ := url.Parse(bad)
		if isAllowedVBCableHost(u) {
			t.Fatalf("rejected VB-Cable URL %s was wrongly accepted", bad)
		}
	}
}

func TestExtractSafeZipRejectsTraversal(t *testing.T) {
	dir := t.TempDir()
	goodZip := filepath.Join(dir, "good.zip")
	f, err := os.Create(goodZip)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, err := zw.Create("VBCABLE_Setup_x64.exe")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte("ok"))
	_ = zw.Close()
	_ = f.Close()

	out := filepath.Join(dir, "out")
	if err := extractSafeZip(goodZip, out); err != nil {
		t.Fatalf("valid zip failed: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(out, "VBCABLE_Setup_x64.exe")); err != nil || string(data) != "ok" {
		t.Fatalf("extracted file mismatch: %q, %v", data, err)
	}

	badZip := filepath.Join(dir, "bad.zip")
	bf, _ := os.Create(badZip)
	bzw := zip.NewWriter(bf)
	bw, _ := bzw.Create("../escape.txt")
	_, _ = bw.Write([]byte("nope"))
	_ = bzw.Close()
	_ = bf.Close()
	if err := extractSafeZip(badZip, filepath.Join(dir, "badout")); err == nil {
		t.Fatal("zip traversal path was not rejected")
	}
}
