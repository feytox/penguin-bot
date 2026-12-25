package protocol

import (
	"bytes"
	"encoding/binary"
	"errors"
	"strings"
	"testing"
)

func TestEncodeDecodeRoundTrip(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		frame Frame
	}{
		{
			name: "control frame without payload",
			frame: Frame{
				Header: Header{
					Type: TypeScreenshotRequest,
					ID:   "req-1",
				},
			},
		},
		{
			name: "binary response with payload",
			frame: Frame{
				Header: Header{
					Type:     TypeScreenshotResponse,
					ID:       "req-2",
					MimeType: "image/png",
				},
				Payload: []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a},
			},
		},
		{
			name: "error frame",
			frame: Frame{
				Header: Header{
					Type:  TypeError,
					ID:    "req-3",
					Error: "capture failed",
				},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			raw, err := EncodeFrame(tc.frame)
			if err != nil {
				t.Fatalf("EncodeFrame() error = %v", err)
			}

			got, err := DecodeFrame(raw)
			if err != nil {
				t.Fatalf("DecodeFrame() error = %v", err)
			}

			if got.Header != tc.frame.Header {
				t.Fatalf("header = %+v, want %+v", got.Header, tc.frame.Header)
			}

			if !bytes.Equal(got.Payload, tc.frame.Payload) {
				t.Fatalf("payload = %x, want %x", got.Payload, tc.frame.Payload)
			}
		})
	}
}

func TestEncodeFrameErrors(t *testing.T) {
	t.Parallel()

	if _, err := EncodeFrame(Frame{}); !errors.Is(err, ErrInvalidFrame) {
		t.Fatalf("empty type error = %v, want %v", err, ErrInvalidFrame)
	}

	oversizedHeader := Frame{
		Header: Header{
			Type:  TypeError,
			Error: strings.Repeat("a", MaxHeaderSize+1),
		},
	}
	if _, err := EncodeFrame(oversizedHeader); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("oversized header error = %v, want %v", err, ErrFrameTooLarge)
	}

	oversizedPayload := Frame{
		Header:  Header{Type: TypeScreenshotResponse},
		Payload: make([]byte, MaxFrameSize),
	}
	if _, err := EncodeFrame(oversizedPayload); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("oversized payload error = %v, want %v", err, ErrFrameTooLarge)
	}
}

func TestDecodeFrameErrors(t *testing.T) {
	t.Parallel()

	truncatedHeader := make([]byte, 6)
	binary.BigEndian.PutUint32(truncatedHeader[:4], 10)

	zeroLen := make([]byte, 8)
	binary.BigEndian.PutUint32(zeroLen[:4], 0)

	emptyType := make([]byte, 4+2)
	binary.BigEndian.PutUint32(emptyType[:4], 2)
	copy(emptyType[4:], `{}`)

	cases := []struct {
		name string
		data []byte
		want error
	}{
		{name: "too short", data: []byte{1, 2}, want: ErrInvalidFrame},
		{name: "zero header len", data: zeroLen, want: ErrInvalidFrame},
		{name: "truncated header", data: truncatedHeader, want: ErrInvalidFrame},
		{name: "empty type", data: emptyType, want: ErrInvalidFrame},
		{name: "too large", data: make([]byte, MaxFrameSize+1), want: ErrFrameTooLarge},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, err := DecodeFrame(tc.data)
			if !errors.Is(err, tc.want) {
				t.Fatalf("DecodeFrame() error = %v, want %v", err, tc.want)
			}
		})
	}
}
