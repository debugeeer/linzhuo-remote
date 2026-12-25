package input

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/draw"
	"image/png"
	"math/bits"
)

const (
	// MaxClipboardImageBytes bounds PNG screenshots synced over the clipboard channel.
	MaxClipboardImageBytes = 20 << 20
	maxClipboardImageDim   = 16384
	maxClipboardImagePix   = 64_000_000

	dibCompressionRGB       = 0
	dibCompressionBitfields = 3
)

var (
	pngSignature            = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	errClipboardNoImage     = errors.New("the clipboard contains no supported image")
	errClipboardImageTooBig = errors.New("剪贴板图片超过 20 MiB 或分辨率上限")
	errClipboardImageBad    = errors.New("剪贴板图片格式无效或不受支持")
)

// ValidateClipboardPNG verifies that raw is a valid, size-bounded PNG image.
func ValidateClipboardPNG(raw []byte) error {
	if len(raw) < len(pngSignature) || !bytes.Equal(raw[:len(pngSignature)], pngSignature) {
		return errClipboardImageBad
	}
	if len(raw) > MaxClipboardImageBytes {
		return errClipboardImageTooBig
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return errClipboardImageBad
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxClipboardImageDim || cfg.Height > maxClipboardImageDim {
		return errClipboardImageTooBig
	}
	if int64(cfg.Width)*int64(cfg.Height) > maxClipboardImagePix {
		return errClipboardImageTooBig
	}
	return nil
}

// DecodeDIBToPNG converts a Windows CF_DIB / CF_DIBV5 payload (24-bit or 32-bit
// BI_RGB / BI_BITFIELDS) into a PNG image.
func DecodeDIBToPNG(dib []byte) ([]byte, error) {
	if len(dib) < 40 {
		return nil, errClipboardImageBad
	}
	headerSize := binary.LittleEndian.Uint32(dib[0:4])
	if headerSize < 40 || int(headerSize) > len(dib) {
		return nil, errClipboardImageBad
	}
	width := int(int32(binary.LittleEndian.Uint32(dib[4:8])))
	rawHeight := int(int32(binary.LittleEndian.Uint32(dib[8:12])))
	planes := binary.LittleEndian.Uint16(dib[12:14])
	bitCount := binary.LittleEndian.Uint16(dib[14:16])
	compression := binary.LittleEndian.Uint32(dib[16:20])
	clrUsed := binary.LittleEndian.Uint32(dib[32:36])

	topDown := rawHeight < 0
	height := rawHeight
	if topDown {
		height = -rawHeight
	}
	if planes != 1 || width <= 0 || height <= 0 || width > maxClipboardImageDim || height > maxClipboardImageDim {
		return nil, errClipboardImageBad
	}
	if int64(width)*int64(height) > maxClipboardImagePix {
		return nil, errClipboardImageTooBig
	}
	if bitCount != 24 && bitCount != 32 {
		return nil, errClipboardImageBad
	}
	if compression != dibCompressionRGB && !(compression == dibCompressionBitfields && bitCount == 32) {
		return nil, errClipboardImageBad
	}

	offset := int64(headerSize)
	var rMask, gMask, bMask, aMask uint32
	if compression == dibCompressionBitfields {
		if headerSize == 40 {
			if len(dib) < 52 {
				return nil, errClipboardImageBad
			}
			rMask = binary.LittleEndian.Uint32(dib[40:44])
			gMask = binary.LittleEndian.Uint32(dib[44:48])
			bMask = binary.LittleEndian.Uint32(dib[48:52])
			offset += 12
		} else if headerSize >= 56 {
			rMask = binary.LittleEndian.Uint32(dib[40:44])
			gMask = binary.LittleEndian.Uint32(dib[44:48])
			bMask = binary.LittleEndian.Uint32(dib[48:52])
			aMask = binary.LittleEndian.Uint32(dib[52:56])
		} else {
			return nil, errClipboardImageBad
		}
		if rMask == 0 || gMask == 0 || bMask == 0 {
			return nil, errClipboardImageBad
		}
	}
	if clrUsed > 0 {
		if clrUsed > 1<<16 {
			return nil, errClipboardImageBad
		}
		offset += int64(clrUsed) * 4
	}

	stride := ((int64(width)*int64(bitCount) + 31) / 32) * 4
	if offset < 0 || stride <= 0 || offset+stride*int64(height) > int64(len(dib)) {
		return nil, errClipboardImageBad
	}

	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	src := dib[offset:]
	hasNonZeroAlpha := false

	rShift, rBits := maskShiftBits(rMask)
	gShift, gBits := maskShiftBits(gMask)
	bShift, bBits := maskShiftBits(bMask)
	aShift, aBits := maskShiftBits(aMask)

	for y := 0; y < height; y++ {
		srcY := y
		if !topDown {
			srcY = height - 1 - y
		}
		row := src[int64(srcY)*stride : int64(srcY)*stride+stride]
		dst := img.Pix[y*img.Stride : y*img.Stride+width*4]
		switch bitCount {
		case 24:
			for x := 0; x < width; x++ {
				si := x * 3
				di := x * 4
				dst[di] = row[si+2]
				dst[di+1] = row[si+1]
				dst[di+2] = row[si]
				dst[di+3] = 0xff
			}
			hasNonZeroAlpha = true
		case 32:
			if compression == dibCompressionBitfields {
				for x := 0; x < width; x++ {
					px := binary.LittleEndian.Uint32(row[x*4 : x*4+4])
					di := x * 4
					dst[di] = extractMask8(px, rMask, rShift, rBits)
					dst[di+1] = extractMask8(px, gMask, gShift, gBits)
					dst[di+2] = extractMask8(px, bMask, bShift, bBits)
					if aMask != 0 {
						a := extractMask8(px, aMask, aShift, aBits)
						dst[di+3] = a
						if a != 0 {
							hasNonZeroAlpha = true
						}
					} else {
						dst[di+3] = 0xff
						hasNonZeroAlpha = true
					}
				}
			} else {
				for x := 0; x < width; x++ {
					si := x * 4
					di := x * 4
					dst[di] = row[si+2]
					dst[di+1] = row[si+1]
					dst[di+2] = row[si]
					a := row[si+3]
					dst[di+3] = a
					if a != 0 {
						hasNonZeroAlpha = true
					}
				}
			}
		}
	}

	// Many Win32 GDI sources leave alpha=0 in 32-bit BI_RGB DIBs for opaque images.
	if !hasNonZeroAlpha {
		for i := 3; i < len(img.Pix); i += 4 {
			img.Pix[i] = 0xff
		}
	}

	var out bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&out, img); err != nil {
		return nil, errClipboardImageBad
	}
	if out.Len() > MaxClipboardImageBytes {
		return nil, errClipboardImageTooBig
	}
	return out.Bytes(), nil
}

// EncodePNGToDIB decodes a PNG and encodes a bottom-up 32-bit BI_RGB Windows CF_DIB.
func EncodePNGToDIB(pngBytes []byte) ([]byte, error) {
	if err := ValidateClipboardPNG(pngBytes); err != nil {
		return nil, err
	}
	decoded, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		return nil, errClipboardImageBad
	}
	bounds := decoded.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	if width <= 0 || height <= 0 || int64(width)*int64(height) > maxClipboardImagePix {
		return nil, errClipboardImageTooBig
	}

	nrgba, ok := decoded.(*image.NRGBA)
	if !ok || bounds.Min.X != 0 || bounds.Min.Y != 0 {
		nrgba = image.NewNRGBA(image.Rect(0, 0, width, height))
		draw.Draw(nrgba, nrgba.Bounds(), decoded, bounds.Min, draw.Src)
	}

	const headerSize = 40
	pixelBytes := int64(width) * int64(height) * 4
	if pixelBytes <= 0 || pixelBytes > maxClipboardImagePix*4 {
		return nil, errClipboardImageTooBig
	}
	dib := make([]byte, headerSize+int(pixelBytes))
	binary.LittleEndian.PutUint32(dib[0:4], headerSize)
	binary.LittleEndian.PutUint32(dib[4:8], uint32(int32(width)))
	binary.LittleEndian.PutUint32(dib[8:12], uint32(int32(height))) // bottom-up
	binary.LittleEndian.PutUint16(dib[12:14], 1)
	binary.LittleEndian.PutUint16(dib[14:16], 32)
	binary.LittleEndian.PutUint32(dib[16:20], dibCompressionRGB)
	binary.LittleEndian.PutUint32(dib[20:24], uint32(pixelBytes))

	stride := width * 4
	dst := dib[headerSize:]
	for y := 0; y < height; y++ {
		srcRow := nrgba.Pix[y*nrgba.Stride : y*nrgba.Stride+stride]
		dstRow := dst[(height-1-y)*stride : (height-y)*stride]
		for x := 0; x < stride; x += 4 {
			dstRow[x] = srcRow[x+2]
			dstRow[x+1] = srcRow[x+1]
			dstRow[x+2] = srcRow[x]
			dstRow[x+3] = srcRow[x+3]
		}
	}
	return dib, nil
}

func maskShiftBits(mask uint32) (shift uint, width uint) {
	if mask == 0 {
		return 0, 0
	}
	shift = uint(bits.TrailingZeros32(mask))
	width = uint(bits.OnesCount32(mask))
	return shift, width
}

func extractMask8(px, mask uint32, shift, width uint) uint8 {
	if width == 0 {
		return 0
	}
	v := (px & mask) >> shift
	if width == 8 {
		return uint8(v)
	}
	if width > 8 {
		return uint8(v >> (width - 8))
	}
	maxVal := uint32((1 << width) - 1)
	return uint8((v*255 + maxVal/2) / maxVal)
}
