package capture

import (
	"crypto/rand"
	"encoding/binary"

	"github.com/pion/rtp/codecs"
)

// H265RTPPacketizer emits RFC 7798 Single-NAL, AP, and FU H.265 (HEVC) RTP
// packets bounded to packetSize bytes, matching the RTP format consumed by host
// sessions and Pion's WebRTC TrackLocalStaticRTP.
type H265RTPPacketizer struct {
	seq        uint16
	ssrc       uint32
	maxPayload int
	payloader  *codecs.H265Payloader
	buf        []byte
	annexBBuf  []byte
}

// NewH265RTPPacketizer constructs an RFC 7798 packetizer backed by Pion's
// codecs.H265Payloader with a random initial sequence number and SSRC.
func NewH265RTPPacketizer() *H265RTPPacketizer {
	var seed [6]byte
	_, _ = rand.Read(seed[:])
	return &H265RTPPacketizer{
		seq:        binary.BigEndian.Uint16(seed[0:2]),
		ssrc:       binary.BigEndian.Uint32(seed[2:6]),
		maxPayload: packetSize - 12,
		payloader:  &codecs.H265Payloader{},
		buf:        make([]byte, packetSize),
	}
}

// parseHVCCNALUs splits an HVCC length-prefixed H.265 buffer (nalLenSize in 1..4)
// into individual NAL unit slices without copying payload bytes.
func parseHVCCNALUs(data []byte, nalLenSize int) [][]byte {
	if nalLenSize < 1 || nalLenSize > 4 {
		nalLenSize = 4
	}
	var out [][]byte
	for len(data) >= nalLenSize {
		var n uint32
		for i := 0; i < nalLenSize; i++ {
			n = (n << 8) | uint32(data[i])
		}
		data = data[nalLenSize:]
		if n == 0 || int(n) > len(data) {
			break
		}
		nal := data[:n]
		data = data[n:]
		if len(nal) < 2 {
			continue
		}
		// Drop HEVC AUD (type 35) and FD_NUT filler (type 38) units.
		nalType := (nal[0] >> 1) & 0x3f
		if nalType == 35 || nalType == 38 {
			continue
		}
		out = append(out, nal)
	}
	return out
}

// PacketizeAnnexB splits an Annex-B H.265 access unit (3- or 4-byte start codes,
// including VPS/SPS/PPS and slice NALUs) into RFC 7798 RTP packets with the
// given 90 kHz timestamp, setting the RTP marker bit on the final packet.
func (p *H265RTPPacketizer) PacketizeAnnexB(annexB []byte, timestamp uint32, write func([]byte) error) error {
	if len(annexB) == 0 {
		return nil
	}
	payloads := p.payloader.Payload(uint16(p.maxPayload), annexB)
	if len(payloads) == 0 {
		return nil
	}
	for i, pl := range payloads {
		if len(pl) == 0 || len(pl) > p.maxPayload {
			continue
		}
		marker := i == len(payloads)-1
		p.writeHeader(timestamp, marker)
		copy(p.buf[12:], pl)
		if err := write(p.buf[:12+len(pl)]); err != nil {
			return err
		}
	}
	return nil
}

// PacketizeNALUs wraps individual H.265 NAL unit slices (such as parameter sets
// + HVCC slice NALUs) as an Annex-B access unit and emits RFC 7798 RTP packets.
func (p *H265RTPPacketizer) PacketizeNALUs(nals [][]byte, timestamp uint32, write func([]byte) error) error {
	total := 0
	for _, nal := range nals {
		if len(nal) >= 2 {
			total += 4 + len(nal)
		}
	}
	if total == 0 {
		return nil
	}
	if cap(p.annexBBuf) < total {
		p.annexBBuf = make([]byte, 0, total)
	}
	buf := p.annexBBuf[:0]
	for _, nal := range nals {
		if len(nal) < 2 {
			continue
		}
		buf = append(buf, 0x00, 0x00, 0x00, 0x01)
		buf = append(buf, nal...)
	}
	p.annexBBuf = buf
	return p.PacketizeAnnexB(buf, timestamp, write)
}

func (p *H265RTPPacketizer) writeHeader(timestamp uint32, marker bool) {
	p.buf[0] = 0x80 // V=2, P=0, X=0, CC=0
	if marker {
		p.buf[1] = 0x80 | byte(payloadType)
	} else {
		p.buf[1] = byte(payloadType)
	}
	binary.BigEndian.PutUint16(p.buf[2:4], p.seq)
	p.seq++
	binary.BigEndian.PutUint32(p.buf[4:8], timestamp)
	binary.BigEndian.PutUint32(p.buf[8:12], p.ssrc)
}
