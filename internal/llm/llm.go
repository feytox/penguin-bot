package llm

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
)

type Role string

const (
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"

	maxImageBytes     = 2 * 1024 * 1024
	maxImageDimension = 2048
	jpegQuality       = 88
)

type Image struct {
	MIMEType string
	Data     []byte
}

type Message struct {
	Role    Role
	Content string
	Images  []Image
}

type Request struct {
	Model       string
	System      string
	Messages    []Message
	Temperature *float64
	MaxTokens   int64
}

type Usage struct {
	InputTokens  int64
	OutputTokens int64
}

type Response struct {
	Text  string
	Usage Usage
}

type Client interface {
	Complete(ctx context.Context, req Request) (Response, error)
}

func PrepareImage(pngBytes []byte) (Image, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(pngBytes))
	if err != nil {
		return Image{}, fmt.Errorf("decode image config: %w", err)
	}

	if len(pngBytes) <= maxImageBytes && cfg.Width <= maxImageDimension && cfg.Height <= maxImageDimension {
		out := make([]byte, len(pngBytes))
		copy(out, pngBytes)

		return Image{
			MIMEType: "image/png",
			Data:     out,
		}, nil
	}

	src, _, err := image.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		return Image{}, fmt.Errorf("decode image: %w", err)
	}

	resized := src

	if cfg.Width > maxImageDimension || cfg.Height > maxImageDimension {
		newW, newH := fitDimensions(cfg.Width, cfg.Height, maxImageDimension)
		resized = downscaleBilinear(src, newW, newH)
	}

	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, resized); err == nil && pngBuf.Len() <= maxImageBytes {
		return Image{
			MIMEType: "image/png",
			Data:     pngBuf.Bytes(),
		}, nil
	}

	var jpgBuf bytes.Buffer
	if err := jpeg.Encode(&jpgBuf, resized, &jpeg.Options{Quality: jpegQuality}); err != nil {
		return Image{}, fmt.Errorf("encode jpeg: %w", err)
	}

	return Image{
		MIMEType: "image/jpeg",
		Data:     jpgBuf.Bytes(),
	}, nil
}

func fitDimensions(w, h, maxDim int) (int, int) {
	if w <= maxDim && h <= maxDim {
		return w, h
	}

	if w >= h {
		newH := max(1, (h*maxDim)/w)

		return maxDim, newH
	}

	newW := max(1, (w*maxDim)/h)

	return newW, maxDim
}

func downscaleBilinear(src image.Image, dstW, dstH int) *image.RGBA {
	bounds := src.Bounds()
	srcW := bounds.Dx()
	srcH := bounds.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))

	for y := range dstH {
		sy := float64(y) * float64(srcH-1) / float64(max(dstH-1, 1))
		y0 := int(sy)
		y1 := min(y0+1, srcH-1)
		wy := sy - float64(y0)

		for x := range dstW {
			sx := float64(x) * float64(srcW-1) / float64(max(dstW-1, 1))
			x0 := int(sx)
			x1 := min(x0+1, srcW-1)
			wx := sx - float64(x0)

			r00, g00, b00, a00 := src.At(bounds.Min.X+x0, bounds.Min.Y+y0).RGBA()
			r10, g10, b10, a10 := src.At(bounds.Min.X+x1, bounds.Min.Y+y0).RGBA()
			r01, g01, b01, a01 := src.At(bounds.Min.X+x0, bounds.Min.Y+y1).RGBA()
			r11, g11, b11, a11 := src.At(bounds.Min.X+x1, bounds.Min.Y+y1).RGBA()

			off := dst.PixOffset(x, y)
			dst.Pix[off+0] = blendChannel(r00, r10, r01, r11, wx, wy)
			dst.Pix[off+1] = blendChannel(g00, g10, g01, g11, wx, wy)
			dst.Pix[off+2] = blendChannel(b00, b10, b01, b11, wx, wy)
			dst.Pix[off+3] = blendChannel(a00, a10, a01, a11, wx, wy)
		}
	}

	return dst
}

func blendChannel(c00, c10, c01, c11 uint32, wx, wy float64) uint8 {
	top := float64(c00)*(1-wx) + float64(c10)*wx
	bot := float64(c01)*(1-wx) + float64(c11)*wx
	val := (top*(1-wy) + bot*wy) / 257.0

	if val < 0 {
		return 0
	}

	if val > 255 {
		return 255
	}

	return uint8(val + 0.5)
}
