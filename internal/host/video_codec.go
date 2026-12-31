package host

import (
	"strings"

	"github.com/pion/webrtc/v4"

	"lanremote/internal/capture"
)

const (
	codecHeader  = "X-Linzhuo-Codec"
	chromaHeader = "X-Linzhuo-Chroma"
)

func parsePreferredCodecHeader(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "h265", "hevc":
		return capture.CodecH265
	default:
		return ""
	}
}

func parsePreferredChromaHeader(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "444", "yuv444", "yuv444p":
		return capture.Chroma444
	default:
		return ""
	}
}

// selectNegotiatedChroma enables 4:4:4 full-chroma mode ONLY when the viewer
// explicitly opted in with X-Linzhuo-Chroma: 444 AND the host confirmed
// hardware 4:4:4 support for the negotiated video codec.
func selectNegotiatedChroma(preferChroma string, host444Available bool) bool {
	return preferChroma == capture.Chroma444 && host444Available
}

// registerVideoCodecs registers Pion's default audio/video codecs (which
// include H.264 profiles + RTX and H.265/90000 + RTX) and ensures H.265 is
// present on the MediaEngine alongside H.264.
func registerVideoCodecs(mediaEngine *webrtc.MediaEngine) error {
	return mediaEngine.RegisterDefaultCodecs()
}

func h265VideoCodecCapability() webrtc.RTPCodecCapability {
	return webrtc.RTPCodecCapability{
		MimeType:  webrtc.MimeTypeH265,
		ClockRate: 90000,
	}
}

// offerSupportsH265 inspects the video m-line of an SDP Offer and reports
// whether it advertises at least one 90 kHz H.265/HEVC payload type compatible
// with Main 8-bit SRST encoding (profile-id=1, tier-flag=0, tx-mode=SRST).
func offerSupportsH265(offer webrtc.SessionDescription) bool {
	parsed, err := offer.Unmarshal()
	if err != nil {
		return false
	}
	for _, m := range parsed.MediaDescriptions {
		if m.MediaName.Media != "video" {
			continue
		}
		listedPTs := make(map[string]bool, len(m.MediaName.Formats))
		for _, pt := range m.MediaName.Formats {
			listedPTs[pt] = true
		}
		h265PTs := make([]string, 0, 2)
		h265Set := make(map[string]bool)
		for _, attr := range m.Attributes {
			if attr.Key != "rtpmap" {
				continue
			}
			pt, rest, ok := strings.Cut(attr.Value, " ")
			if !ok || !listedPTs[pt] {
				continue
			}
			low := strings.ToLower(strings.TrimSpace(rest))
			if strings.HasPrefix(low, "h265/90000") || strings.HasPrefix(low, "hevc/90000") {
				if !h265Set[pt] {
					h265Set[pt] = true
					h265PTs = append(h265PTs, pt)
				}
			}
		}
		if len(h265PTs) == 0 {
			return false
		}
		fmtps := make(map[string]string, len(h265PTs))
		for _, attr := range m.Attributes {
			if attr.Key != "fmtp" {
				continue
			}
			pt, params, ok := strings.Cut(attr.Value, " ")
			if ok && h265Set[pt] {
				fmtps[pt] = params
			}
		}
		for _, pt := range h265PTs {
			if h265FMTPCompatible(fmtps[pt]) {
				return true
			}
		}
		return false
	}
	return false
}

// h265FMTPCompatible checks draft-ietf-avtcore-hevc-webrtc-09 Section 2.1
// parameters against our 8-bit Main SRST encoder. level-id is intentionally
// not compared per W3C WebRTC / RFC 7798 Section 7.2.2.
func h265FMTPCompatible(params string) bool {
	profileID := "1"
	tierFlag := "0"
	txMode := "srst"
	for _, item := range strings.Split(params, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(item), "=")
		if !ok {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(k))
		val := strings.ToLower(strings.TrimSpace(v))
		switch key {
		case "profile-id":
			profileID = val
		case "tier-flag":
			tierFlag = val
		case "tx-mode":
			txMode = val
		}
	}
	return profileID == "1" && tierFlag == "0" && txMode == "srst"
}

// selectNegotiatedCodec selects H.265 ONLY when the viewer explicitly opted
// in, its Offer SDP carries a compatible H265/90000 codec, and the host
// confirms hardware HEVC availability. Otherwise it returns H.264 seamlessly.
func selectNegotiatedCodec(preferCodec string, offer webrtc.SessionDescription, hostHEVCAvailable bool) string {
	if preferCodec == capture.CodecH265 && hostHEVCAvailable && offerSupportsH265(offer) {
		return capture.CodecH265
	}
	return capture.CodecH264
}

func (h *host) hevcAvailable() bool {
	if h == nil {
		return false
	}
	if h.options.hevcAvailable != nil {
		return h.options.hevcAvailable()
	}
	if usesPortal() {
		return false
	}
	return capture.HardwareHEVCAvailableFor(h.options.FFmpeg)
}

func (h *host) highRefreshAvailable() bool {
	if h == nil {
		return false
	}
	if h.options.highRefreshAvailable != nil {
		return h.options.highRefreshAvailable()
	}
	if usesPortal() {
		return false
	}
	return capture.HardwareHighRefreshAvailableFor(h.options.FFmpeg)
}

func (h *host) chroma444Available(codec string) bool {
	if h == nil {
		return false
	}
	if h.options.chroma444Available != nil {
		return h.options.chroma444Available(codec)
	}
	if usesPortal() {
		return false
	}
	return capture.Hardware444AvailableFor(h.options.FFmpeg, codec)
}
