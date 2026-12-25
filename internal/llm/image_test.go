package llm

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func encodeTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()

	img := image.NewRGBA(image.Rect(0, 0, w, h))

	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, color.RGBA{
				R: uint8(x % 256),
				G: uint8(y % 256),
				B: 120,
				A: 255,
			})
		}
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode() error = %v", err)
	}

	return buf.Bytes()
}

func TestPrepareImageKeepsSmallPNG(t *testing.T) {
	t.Parallel()

	raw := encodeTestPNG(t, 64, 32)

	got, err := PrepareImage(raw)
	if err != nil {
		t.Fatalf("PrepareImage() error = %v", err)
	}

	if got.MIMEType != "image/png" {
		t.Fatalf("MIMEType = %q, want image/png", got.MIMEType)
	}

	if !bytes.Equal(got.Data, raw) {
		t.Fatalf("expected small PNG to remain unmodified")
	}
}

func TestPrepareImageDownscalesOversizedImage(t *testing.T) {
	t.Parallel()

	raw := encodeTestPNG(t, 2560, 1440)

	got, err := PrepareImage(raw)
	if err != nil {
		t.Fatalf("PrepareImage() error = %v", err)
	}

	cfg, _, err := image.DecodeConfig(bytes.NewReader(got.Data))
	if err != nil {
		t.Fatalf("DecodeConfig() error = %v", err)
	}

	if cfg.Width != maxImageDimension || cfg.Height != 1152 {
		t.Fatalf("resized dims = %dx%d, want %dx1152", cfg.Width, cfg.Height, maxImageDimension)
	}
}

func TestPrepareImageInvalidInput(t *testing.T) {
	t.Parallel()

	if _, err := PrepareImage([]byte("not-an-image")); err == nil {
		t.Fatalf("expected error on invalid image bytes")
	}
}
