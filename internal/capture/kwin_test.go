package capture

import (
	"bytes"
	"encoding/binary"
	"image/png"
	"testing"
)

func TestDecodeRawImageFormats(t *testing.T) {
	t.Parallel()

	t.Run("Format_RGB32 with stride padding", func(t *testing.T) {
		t.Parallel()

		raw := []byte{
			10, 20, 30, 0, 40, 50, 60, 0, 99, 99, 99, 99,
			70, 80, 90, 0, 100, 110, 120, 0, 88, 88, 88, 88,
		}

		img, err := DecodeRawImage(raw, RawMeta{
			Type:   "raw",
			Width:  2,
			Height: 2,
			Stride: 12,
			Format: qtFormatRGB32,
		})
		if err != nil {
			t.Fatalf("DecodeRawImage() error = %v", err)
		}

		got := img.NRGBAAt(0, 0)
		if got.R != 30 || got.G != 20 || got.B != 10 || got.A != 255 {
			t.Fatalf("(0,0) = %+v, want {30 20 10 255}", got)
		}

		got2 := img.NRGBAAt(1, 1)
		if got2.R != 120 || got2.G != 110 || got2.B != 100 || got2.A != 255 {
			t.Fatalf("(1,1) = %+v, want {120 110 100 255}", got2)
		}

		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			t.Fatalf("png.Encode() error = %v", err)
		}
	})

	t.Run("Format_ARGB32_Premultiplied", func(t *testing.T) {
		t.Parallel()

		raw := []byte{50, 100, 127, 128}

		img, err := DecodeRawImage(raw, RawMeta{
			Type:   "raw",
			Width:  1,
			Height: 1,
			Stride: 4,
			Format: qtFormatARGB32Premultiplied,
		})
		if err != nil {
			t.Fatalf("DecodeRawImage() error = %v", err)
		}

		got := img.NRGBAAt(0, 0)
		if got.R < 250 || got.G < 195 || got.B < 95 || got.A != 128 {
			t.Fatalf("unpremultiplied pixel = %+v", got)
		}
	})

	t.Run("Format_RGBA8888", func(t *testing.T) {
		t.Parallel()

		raw := []byte{11, 22, 33, 44}

		img, err := DecodeRawImage(raw, RawMeta{
			Width:  1,
			Height: 1,
			Stride: 4,
			Format: qtFormatRGBA8888,
		})
		if err != nil {
			t.Fatalf("DecodeRawImage() error = %v", err)
		}

		got := img.NRGBAAt(0, 0)
		if got.R != 11 || got.G != 22 || got.B != 33 || got.A != 44 {
			t.Fatalf("pixel = %+v, want {11 22 33 44}", got)
		}
	})

	t.Run("Format_RGB30", func(t *testing.T) {
		t.Parallel()

		raw := make([]byte, 4)
		packed := uint32(1023)<<20 | uint32(512)<<10 | uint32(0)
		binary.LittleEndian.PutUint32(raw, packed)

		img, err := DecodeRawImage(raw, RawMeta{
			Width:  1,
			Height: 1,
			Stride: 4,
			Format: qtFormatRGB30,
		})
		if err != nil {
			t.Fatalf("DecodeRawImage() error = %v", err)
		}

		got := img.NRGBAAt(0, 0)
		if got.R != 255 || got.G != 128 || got.B != 0 || got.A != 255 {
			t.Fatalf("RGB30 pixel = %+v, want {255 128 0 255}", got)
		}
	})

	t.Run("Format_RGBA64", func(t *testing.T) {
		t.Parallel()

		raw := make([]byte, 8)
		binary.LittleEndian.PutUint16(raw[0:2], 0xaa00)
		binary.LittleEndian.PutUint16(raw[2:4], 0xbb00)
		binary.LittleEndian.PutUint16(raw[4:6], 0xcc00)
		binary.LittleEndian.PutUint16(raw[6:8], 0xdd00)

		img, err := DecodeRawImage(raw, RawMeta{
			Width:  1,
			Height: 1,
			Stride: 8,
			Format: qtFormatRGBA64,
		})
		if err != nil {
			t.Fatalf("DecodeRawImage() error = %v", err)
		}

		got := img.NRGBAAt(0, 0)
		if got.R != 0xaa || got.G != 0xbb || got.B != 0xcc || got.A != 0xdd {
			t.Fatalf("RGBA64 pixel = %+v", got)
		}
	})
}

func TestDecodeRawImageErrors(t *testing.T) {
	t.Parallel()

	if _, err := DecodeRawImage([]byte{1, 2, 3, 4}, RawMeta{Width: 1, Height: 1, Stride: 4, Format: 999}); err == nil {
		t.Fatalf("expected unsupported format error")
	}

	if _, err := DecodeRawImage([]byte{1, 2}, RawMeta{Width: 1, Height: 1, Stride: 4, Format: qtFormatRGB32}); err == nil {
		t.Fatalf("expected truncated buffer error")
	}

	if _, err := DecodeRawImage([]byte{1, 2, 3, 4}, RawMeta{Type: "png", Width: 1, Height: 1, Stride: 4, Format: qtFormatRGB32}); err == nil {
		t.Fatalf("expected unsupported type error")
	}
}
