package capture

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/pion/rtp/codecs"
)

func TestH265RTPPacketizerAnnexBAndRoundTrip(t *testing.T) {
	p := NewH265RTPPacketizer()
	startSeq := p.seq

	// Minimal valid HEVC parameter sets (2-byte NAL header + payload) and a
	// large IDR_W_RADL slice that must fragment into RFC 7798 FU packets.
	vps := []byte{0x40, 0x01, 0x0c, 0x01, 0xff, 0xff, 0x01, 0x60, 0x00, 0x00, 0x03, 0x00, 0x90, 0x00, 0x00, 0x03, 0x00, 0x00, 0x03, 0x00, 0x5d, 0xac, 0x09}
	sps := []byte{0x42, 0x01, 0x01, 0x01, 0x60, 0x00, 0x00, 0x03, 0x00, 0x90, 0x00, 0x00, 0x03, 0x00, 0x00, 0x03, 0x00, 0x5d, 0xa0, 0x02, 0x80, 0x80, 0x2d, 0x16}
	pps := []byte{0x44, 0x01, 0xc1, 0x72, 0xb4, 0x62, 0x40}
	aud := []byte{0x46, 0x01, 0x50} // AUD (type 35) must be skipped by H265Payloader
	idr := make([]byte, 3000)
	idr[0] = 0x26 // type=19 (IDR_W_RADL) => (19 << 1) = 0x26
	idr[1] = 0x01 // TID=1
	for i := 2; i < len(idr); i++ {
		idr[i] = byte((i * 7) & 0xff)
	}

	var annexB bytes.Buffer
	// Mix 4-byte and 3-byte Annex-B start codes.
	annexB.Write([]byte{0x00, 0x00, 0x00, 0x01})
	annexB.Write(aud)
	annexB.Write([]byte{0x00, 0x00, 0x00, 0x01})
	annexB.Write(vps)
	annexB.Write([]byte{0x00, 0x00, 0x01})
	annexB.Write(sps)
	annexB.Write([]byte{0x00, 0x00, 0x00, 0x01})
	annexB.Write(pps)
	annexB.Write([]byte{0x00, 0x00, 0x00, 0x01})
	annexB.Write(idr)

	var packets [][]byte
	err := p.PacketizeAnnexB(annexB.Bytes(), 180000, func(pkt []byte) error {
		packets = append(packets, append([]byte(nil), pkt...))
		return nil
	})
	if err != nil {
		t.Fatalf("PacketizeAnnexB failed: %v", err)
	}
	if len(packets) < 4 {
		t.Fatalf("expected at least 4 RTP packets (AP/params + fragmented IDR), got %d", len(packets))
	}

	var depkt codecs.H265Depacketizer
	var reassembled bytes.Buffer
	sawFU := false
	for i, pkt := range packets {
		if len(pkt) <= 12 || len(pkt) > packetSize {
			t.Fatalf("packet %d invalid length %d", i, len(pkt))
		}
		if pkt[0] != 0x80 {
			t.Fatalf("packet %d version byte = 0x%x, want 0x80", i, pkt[0])
		}
		if pt := pkt[1] & 0x7f; pt != payloadType {
			t.Fatalf("packet %d pt = %d, want %d", i, pt, payloadType)
		}
		if marker := (pkt[1] & 0x80) != 0; marker != (i == len(packets)-1) {
			t.Fatalf("packet %d marker = %v, want %v", i, marker, i == len(packets)-1)
		}
		if seq := binary.BigEndian.Uint16(pkt[2:4]); seq != startSeq+uint16(i) {
			t.Fatalf("packet %d seq = %d, want %d", i, seq, startSeq+uint16(i))
		}
		if ts := binary.BigEndian.Uint32(pkt[4:8]); ts != 180000 {
			t.Fatalf("packet %d ts = %d, want 180000", i, ts)
		}
		nalType := (pkt[12] >> 1) & 0x3f
		if nalType == 49 {
			sawFU = true
		}
		out, err := depkt.Unmarshal(pkt[12:])
		if err != nil {
			t.Fatalf("H265Depacketizer.Unmarshal packet %d (nalType=%d): %v", i, nalType, err)
		}
		reassembled.Write(out)
	}
	if !sawFU {
		t.Fatal("expected large IDR to emit RFC 7798 FU (type 49) packets")
	}
	got := reassembled.Bytes()
	for name, want := range map[string][]byte{"VPS": vps, "SPS": sps, "PPS": pps, "IDR": idr} {
		if !bytes.Contains(got, want) {
			t.Errorf("depacketized H.265 stream missing %s bytes", name)
		}
	}
	if bytes.Contains(got, aud) {
		t.Errorf("AUD NAL should have been stripped")
	}
}

func TestH265RTPPacketizerNALUsAndHVCCParsing(t *testing.T) {
	var hvcc bytes.Buffer
	writeNAL := func(b []byte) {
		var hdr [4]byte
		binary.BigEndian.PutUint32(hdr[:], uint32(len(b)))
		hvcc.Write(hdr[:])
		hvcc.Write(b)
	}
	writeNAL([]byte{0x46, 0x01, 0x50})       // AUD (type 35) -> dropped
	writeNAL([]byte{0x4c, 0x01, 0xff})       // FD_NUT filler (type 38) -> dropped
	writeNAL([]byte{0x02, 0x01, 0xaa, 0xbb}) // TRAIL_R (type 1) -> kept

	nals := parseHVCCNALUs(hvcc.Bytes(), 4)
	if len(nals) != 1 || !bytes.Equal(nals[0], []byte{0x02, 0x01, 0xaa, 0xbb}) {
		t.Fatalf("unexpected HVCC NALs: %x", nals)
	}

	p := NewH265RTPPacketizer()
	var count int
	if err := p.PacketizeNALUs(nals, 90000, func(pkt []byte) error {
		count++
		if pkt[1]&0x80 == 0 {
			t.Error("single-NALU packet should have marker bit set")
		}
		return nil
	}); err != nil {
		t.Fatalf("PacketizeNALUs failed: %v", err)
	}
	if count != 1 {
		t.Fatalf("got %d packets, want 1", count)
	}
}
