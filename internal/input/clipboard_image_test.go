package input

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func makeTestPNG(t *testing.T, w, h int, fn func(x, y int) color.NRGBA) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, fn(x, y))
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestEncodeAndDecodePNGDIBRoundTrip(t *testing.T) {
	origPNG := makeTestPNG(t, 5, 3, func(x, y int) color.NRGBA {
		return color.NRGBA{
			R: uint8(40 * x),
			G: uint8(70 * y),
			B: uint8(20*(x+y) + 10),
			A: uint8(255 - 30*x),
		}
	})
	if err := ValidateClipboardPNG(origPNG); err != nil {
		t.Fatalf("ValidateClipboardPNG: %v", err)
	}
	dib, err := EncodePNGToDIB(origPNG)
	if err != nil {
		t.Fatalf("EncodePNGToDIB: %v", err)
	}
	roundPNG, err := DecodeDIBToPNG(dib)
	if err != nil {
		t.Fatalf("DecodeDIBToPNG: %v", err)
	}
	gotImg, err := png.Decode(bytes.NewReader(roundPNG))
	if err != nil {
		t.Fatalf("png.Decode: %v", err)
	}
	wantImg, _ := png.Decode(bytes.NewReader(origPNG))
	if gotImg.Bounds() != wantImg.Bounds() {
		t.Fatalf("bounds = %v, want %v", gotImg.Bounds(), wantImg.Bounds())
	}
	for y := 0; y < 3; y++ {
		for x := 0; x < 5; x++ {
			gr, gg, gb, ga := gotImg.At(x, y).RGBA()
			wr, wg, wb, wa := wantImg.At(x, y).RGBA()
			if gr != wr || gg != wg || gb != wb || ga != wa {
				t.Fatalf("pixel (%d,%d) = (%d,%d,%d,%d), want (%d,%d,%d,%d)", x, y, gr, gg, gb, ga, wr, wg, wb, wa)
			}
		}
	}
}

func TestDecodeDIB32BitZeroAlphaBecomesOpaque(t *testing.T) {
	// 2x2 top-down 32-bit BI_RGB DIB with all A=0 (common GDI screenshot output).
	dib := make([]byte, 40+2*2*4)
	binary.LittleEndian.PutUint32(dib[0:4], 40)
	binary.LittleEndian.PutUint32(dib[4:8], 2)
	negHeight := int32(-2)
	binary.LittleEndian.PutUint32(dib[8:12], uint32(negHeight)) // top-down
	binary.LittleEndian.PutUint16(dib[12:14], 1)
	binary.LittleEndian.PutUint16(dib[14:16], 32)
	binary.LittleEndian.PutUint32(dib[16:20], dibCompressionRGB)
	// Pixel (0,0): B=10, G=20, R=30, A=0
	dib[40], dib[41], dib[42], dib[43] = 10, 20, 30, 0
	out, err := DecodeDIBToPNG(dib)
	if err != nil {
		t.Fatalf("DecodeDIBToPNG: %v", err)
	}
	img, err := png.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	c := color.NRGBAModel.Convert(img.At(0, 0)).(color.NRGBA)
	if c.R != 30 || c.G != 20 || c.B != 10 || c.A != 255 {
		t.Fatalf("pixel (0,0) = %+v, want {R:30 G:20 B:10 A:255}", c)
	}
}

func TestDecodeDIB24BitWithRowPadding(t *testing.T) {
	// 3x2 bottom-up 24-bit DIB: row stride = ceil(3*3/4)*4 = 12 bytes.
	dib := make([]byte, 40+12*2)
	binary.LittleEndian.PutUint32(dib[0:4], 40)
	binary.LittleEndian.PutUint32(dib[4:8], 3)
	binary.LittleEndian.PutUint32(dib[8:12], 2)
	binary.LittleEndian.PutUint16(dib[12:14], 1)
	binary.LittleEndian.PutUint16(dib[14:16], 24)
	// Bottom row (y=1): pixel x=2 is B=1, G=2, R=3
	dib[40+6], dib[40+7], dib[40+8] = 1, 2, 3
	// Top row (y=0): pixel x=0 is B=100, G=150, R=200
	dib[40+12+0], dib[40+12+1], dib[40+12+2] = 100, 150, 200
	out, err := DecodeDIBToPNG(dib)
	if err != nil {
		t.Fatalf("DecodeDIBToPNG 24-bit: %v", err)
	}
	img, err := png.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	cTop := color.NRGBAModel.Convert(img.At(0, 0)).(color.NRGBA)
	if cTop != (color.NRGBA{R: 200, G: 150, B: 100, A: 255}) {
		t.Fatalf("top-left = %+v, want {200 150 100 255}", cTop)
	}
	cBot := color.NRGBAModel.Convert(img.At(2, 1)).(color.NRGBA)
	if cBot != (color.NRGBA{R: 3, G: 2, B: 1, A: 255}) {
		t.Fatalf("bottom-right = %+v, want {3 2 1 255}", cBot)
	}
}

func TestDecodeDIBV5Bitfields(t *testing.T) {
	// BITMAPV5HEADER (124 bytes) with BI_BITFIELDS RGBA masks.
	dib := make([]byte, 124+4)
	binary.LittleEndian.PutUint32(dib[0:4], 124)
	binary.LittleEndian.PutUint32(dib[4:8], 1)
	binary.LittleEndian.PutUint32(dib[8:12], 1)
	binary.LittleEndian.PutUint16(dib[12:14], 1)
	binary.LittleEndian.PutUint16(dib[14:16], 32)
	binary.LittleEndian.PutUint32(dib[16:20], dibCompressionBitfields)
	binary.LittleEndian.PutUint32(dib[40:44], 0x00ff0000) // R
	binary.LittleEndian.PutUint32(dib[44:48], 0x0000ff00) // G
	binary.LittleEndian.PutUint32(dib[48:52], 0x000000ff) // B
	binary.LittleEndian.PutUint32(dib[52:56], 0xff000000) // A
	binary.LittleEndian.PutUint32(dib[124:128], 0x80112233)

	out, err := DecodeDIBToPNG(dib)
	if err != nil {
		t.Fatalf("DecodeDIBToPNG V5: %v", err)
	}
	img, err := png.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	c := color.NRGBAModel.Convert(img.At(0, 0)).(color.NRGBA)
	if c != (color.NRGBA{R: 0x11, G: 0x22, B: 0x33, A: 0x80}) {
		t.Fatalf("pixel = %+v, want {0x11 0x22 0x33 0x80}", c)
	}
}

func TestValidateClipboardPNGRejectsInvalid(t *testing.T) {
	if err := ValidateClipboardPNG([]byte("not a png")); err == nil {
		t.Fatal("accepted non-PNG payload")
	}
	if _, err := DecodeDIBToPNG([]byte{1, 2, 3}); err == nil {
		t.Fatal("accepted truncated DIB")
	}
}
