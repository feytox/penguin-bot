package capture

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"math"
	"os"

	"github.com/godbus/dbus/v5"
)

const (
	kwinService   = "org.kde.KWin"
	kwinPath      = "/org/kde/KWin/ScreenShot2"
	kwinInterface = "org.kde.KWin.ScreenShot2"
	kwinMethod    = kwinInterface + ".CaptureActiveScreen"

	maxRawImageBytes = 256 * 1024 * 1024

	qtFormatRGB32                 uint32 = 4
	qtFormatARGB32                uint32 = 5
	qtFormatARGB32Premultiplied   uint32 = 6
	qtFormatRGB888                uint32 = 13
	qtFormatRGBX8888              uint32 = 16
	qtFormatRGBA8888              uint32 = 17
	qtFormatRGBA8888Premultiplied uint32 = 18
	qtFormatBGR30                 uint32 = 19
	qtFormatA2BGR30Premultiplied  uint32 = 20
	qtFormatRGB30                 uint32 = 21
	qtFormatA2RGB30Premultiplied  uint32 = 22
	qtFormatRGBX64                uint32 = 25
	qtFormatRGBA64                uint32 = 26
	qtFormatRGBA64Premultiplied   uint32 = 27
	qtFormatBGR888                uint32 = 29
)

type Capturer interface {
	CapturePrimary(ctx context.Context) ([]byte, error)
}

type RawMeta struct {
	Type   string
	Width  uint32
	Height uint32
	Stride uint32
	Format uint32
}

type KWinCapturer struct{}

func NewKWinCapturer() *KWinCapturer {
	return &KWinCapturer{}
}

func (k *KWinCapturer) CapturePrimary(ctx context.Context) ([]byte, error) {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, fmt.Errorf("connect session dbus: %w", err)
	}

	defer func() {
		_ = conn.Close()
	}()

	pr, pw, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("create pipe: %w", err)
	}

	defer func() {
		_ = pr.Close()
	}()

	type pipeResult struct {
		data []byte
		err  error
	}

	readDone := make(chan pipeResult, 1)

	go func() {
		data, readErr := io.ReadAll(io.LimitReader(pr, maxRawImageBytes+1))
		readDone <- pipeResult{data: data, err: readErr}
	}()

	stopWatch := context.AfterFunc(ctx, func() {
		_ = pr.Close()
	})
	defer stopWatch()

	options := map[string]dbus.Variant{
		"include-cursor":    dbus.MakeVariant(false),
		"native-resolution": dbus.MakeVariant(true),
	}

	fd := pw.Fd()
	if fd > math.MaxInt32 {
		_ = pw.Close()
		_ = pr.Close()

		<-readDone

		return nil, errors.New("pipe fd exceeds int32 range")
	}

	var results map[string]dbus.Variant

	obj := conn.Object(kwinService, kwinPath)
	callErr := obj.CallWithContext(ctx, kwinMethod, 0, options, dbus.UnixFD(fd)).Store(&results)
	_ = pw.Close()

	if callErr != nil {
		_ = pr.Close()

		<-readDone

		return nil, fmt.Errorf("kwin CaptureActiveScreen: %w", callErr)
	}

	prRes := <-readDone
	if prRes.err != nil {
		return nil, fmt.Errorf("read screenshot pipe: %w", prRes.err)
	}

	if len(prRes.data) > maxRawImageBytes {
		return nil, fmt.Errorf("screenshot raw buffer exceeds %d bytes", maxRawImageBytes)
	}

	meta, err := parseRawMeta(results)
	if err != nil {
		return nil, err
	}

	img, err := DecodeRawImage(prRes.data, meta)
	if err != nil {
		return nil, err
	}

	var out bytes.Buffer

	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&out, img); err != nil {
		return nil, fmt.Errorf("encode png: %w", err)
	}

	return out.Bytes(), nil
}

func parseRawMeta(results map[string]dbus.Variant) (RawMeta, error) {
	imgType, err := variantString(results, "type")
	if err != nil {
		return RawMeta{}, err
	}

	width, err := variantUint32(results, "width")
	if err != nil {
		return RawMeta{}, err
	}

	height, err := variantUint32(results, "height")
	if err != nil {
		return RawMeta{}, err
	}

	stride, err := variantUint32(results, "stride")
	if err != nil {
		return RawMeta{}, err
	}

	format, err := variantUint32(results, "format")
	if err != nil {
		return RawMeta{}, err
	}

	return RawMeta{
		Type:   imgType,
		Width:  width,
		Height: height,
		Stride: stride,
		Format: format,
	}, nil
}

func variantString(m map[string]dbus.Variant, key string) (string, error) {
	v, ok := m[key]
	if !ok {
		return "", fmt.Errorf("missing metadata key %q", key)
	}

	s, ok := v.Value().(string)
	if !ok {
		return "", fmt.Errorf("metadata key %q has unexpected type %T", key, v.Value())
	}

	return s, nil
}

func variantUint32(m map[string]dbus.Variant, key string) (uint32, error) {
	v, ok := m[key]
	if !ok {
		return 0, fmt.Errorf("missing metadata key %q", key)
	}

	switch val := v.Value().(type) {
	case uint32:
		return val, nil
	case int32:
		if val < 0 {
			return 0, fmt.Errorf("metadata key %q is negative: %d", key, val)
		}

		return uint32(val), nil
	case uint64:
		if val > uint64(^uint32(0)) {
			return 0, fmt.Errorf("metadata key %q overflows uint32: %d", key, val)
		}

		return uint32(val), nil
	case int64:
		if val < 0 || val > int64(^uint32(0)) {
			return 0, fmt.Errorf("metadata key %q out of uint32 range: %d", key, val)
		}

		return uint32(val), nil
	default:
		return 0, fmt.Errorf("metadata key %q has unexpected type %T", key, v.Value())
	}
}

func DecodeRawImage(raw []byte, meta RawMeta) (*image.NRGBA, error) {
	if meta.Type != "" && meta.Type != "raw" {
		return nil, fmt.Errorf("unsupported kwin image type %q", meta.Type)
	}

	if meta.Width == 0 || meta.Height == 0 {
		return nil, errors.New("invalid image dimensions")
	}

	bpp, err := bytesPerPixel(meta.Format)
	if err != nil {
		return nil, err
	}

	width := int(meta.Width)
	height := int(meta.Height)
	stride := int(meta.Stride)

	if stride < width*bpp {
		return nil, fmt.Errorf("stride %d is smaller than row bytes %d", stride, width*bpp)
	}

	required := stride * height
	if len(raw) < required {
		return nil, fmt.Errorf("raw image truncated: got %d bytes, want at least %d", len(raw), required)
	}

	img := image.NewNRGBA(image.Rect(0, 0, width, height))

	for y := range height {
		srcRow := raw[y*stride : y*stride+width*bpp]
		dstRow := img.Pix[y*img.Stride : y*img.Stride+width*4]

		decodeRow(dstRow, srcRow, width, meta.Format)
	}

	return img, nil
}

func bytesPerPixel(format uint32) (int, error) {
	switch format {
	case qtFormatRGB888, qtFormatBGR888:
		return 3, nil
	case qtFormatRGB32, qtFormatARGB32, qtFormatARGB32Premultiplied,
		qtFormatRGBX8888, qtFormatRGBA8888, qtFormatRGBA8888Premultiplied,
		qtFormatBGR30, qtFormatA2BGR30Premultiplied, qtFormatRGB30, qtFormatA2RGB30Premultiplied:
		return 4, nil
	case qtFormatRGBX64, qtFormatRGBA64, qtFormatRGBA64Premultiplied:
		return 8, nil
	default:
		return 0, fmt.Errorf("unsupported QImage format %d", format)
	}
}

func decodeRow(dst, src []byte, width int, format uint32) {
	switch format {
	case qtFormatRGB32:
		for x := range width {
			si, di := x*4, x*4
			dst[di] = src[si+2]
			dst[di+1] = src[si+1]
			dst[di+2] = src[si]
			dst[di+3] = 0xff
		}
	case qtFormatARGB32:
		for x := range width {
			si, di := x*4, x*4
			dst[di] = src[si+2]
			dst[di+1] = src[si+1]
			dst[di+2] = src[si]
			dst[di+3] = src[si+3]
		}
	case qtFormatARGB32Premultiplied:
		for x := range width {
			si, di := x*4, x*4
			r, g, b, a := unpremultiply8(src[si+2], src[si+1], src[si], src[si+3])
			dst[di] = r
			dst[di+1] = g
			dst[di+2] = b
			dst[di+3] = a
		}
	case qtFormatRGBX8888:
		for x := range width {
			si, di := x*4, x*4
			dst[di] = src[si]
			dst[di+1] = src[si+1]
			dst[di+2] = src[si+2]
			dst[di+3] = 0xff
		}
	case qtFormatRGBA8888:
		copy(dst[:width*4], src[:width*4])
	case qtFormatRGBA8888Premultiplied:
		for x := range width {
			si, di := x*4, x*4
			r, g, b, a := unpremultiply8(src[si], src[si+1], src[si+2], src[si+3])
			dst[di] = r
			dst[di+1] = g
			dst[di+2] = b
			dst[di+3] = a
		}
	case qtFormatRGB888:
		for x := range width {
			si, di := x*3, x*4
			dst[di] = src[si]
			dst[di+1] = src[si+1]
			dst[di+2] = src[si+2]
			dst[di+3] = 0xff
		}
	case qtFormatBGR888:
		for x := range width {
			si, di := x*3, x*4
			dst[di] = src[si+2]
			dst[di+1] = src[si+1]
			dst[di+2] = src[si]
			dst[di+3] = 0xff
		}
	case qtFormatBGR30, qtFormatA2BGR30Premultiplied:
		for x := range width {
			si, di := x*4, x*4
			p := binary.LittleEndian.Uint32(src[si : si+4])
			dst[di] = scale10To8(p & 0x3ff)
			dst[di+1] = scale10To8((p >> 10) & 0x3ff)
			dst[di+2] = scale10To8((p >> 20) & 0x3ff)
			dst[di+3] = 0xff
		}
	case qtFormatRGB30, qtFormatA2RGB30Premultiplied:
		for x := range width {
			si, di := x*4, x*4
			p := binary.LittleEndian.Uint32(src[si : si+4])
			dst[di] = scale10To8((p >> 20) & 0x3ff)
			dst[di+1] = scale10To8((p >> 10) & 0x3ff)
			dst[di+2] = scale10To8(p & 0x3ff)
			dst[di+3] = 0xff
		}
	case qtFormatRGBX64, qtFormatRGBA64, qtFormatRGBA64Premultiplied:
		for x := range width {
			si, di := x*8, x*4
			r := uint8(binary.LittleEndian.Uint16(src[si:si+2]) >> 8)
			g := uint8(binary.LittleEndian.Uint16(src[si+2:si+4]) >> 8)
			b := uint8(binary.LittleEndian.Uint16(src[si+4:si+6]) >> 8)
			a := uint8(0xff)

			switch format {
			case qtFormatRGBA64:
				a = uint8(binary.LittleEndian.Uint16(src[si+6:si+8]) >> 8)
			case qtFormatRGBA64Premultiplied:
				a = uint8(binary.LittleEndian.Uint16(src[si+6:si+8]) >> 8)
				r, g, b, a = unpremultiply8(r, g, b, a)
			}

			dst[di] = r
			dst[di+1] = g
			dst[di+2] = b
			dst[di+3] = a
		}
	}
}

func scale10To8(v uint32) uint8 {
	clamped := min((v&0x3ff)*255+511, 255*1023) / 1023

	return uint8(clamped)
}

func unpremultiply8(r, g, b, a uint8) (uint8, uint8, uint8, uint8) {
	if a == 0 || a == 0xff {
		return r, g, b, a
	}

	ur := min(uint32(r)*255/uint32(a), 255)
	ug := min(uint32(g)*255/uint32(a), 255)
	ub := min(uint32(b)*255/uint32(a), 255)

	return uint8(ur), uint8(ug), uint8(ub), a
}
