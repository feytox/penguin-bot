package protocol

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
)

const (
	MaxHeaderSize = 64 * 1024
	MaxFrameSize  = 32 * 1024 * 1024

	TypeScreenshotRequest  = "screenshot_req"
	TypeScreenshotResponse = "screenshot_res"
	TypeError              = "error"
)

var (
	ErrInvalidFrame  = errors.New("invalid protocol frame")
	ErrFrameTooLarge = errors.New("protocol frame exceeds maximum size")
)

type Header struct {
	Type     string `json:"type"`
	ID       string `json:"id"`
	MimeType string `json:"mime_type,omitempty"`
	Error    string `json:"error,omitempty"`
}

type Frame struct {
	Header  Header
	Payload []byte
}

func EncodeFrame(frame Frame) ([]byte, error) {
	if frame.Header.Type == "" {
		return nil, fmt.Errorf("%w: empty type", ErrInvalidFrame)
	}

	headerBytes, err := json.Marshal(frame.Header)
	if err != nil {
		return nil, fmt.Errorf("marshal header: %w", err)
	}

	headerLen := len(headerBytes)
	if headerLen > MaxHeaderSize || headerLen > math.MaxUint32 {
		return nil, fmt.Errorf("%w: header length %d", ErrFrameTooLarge, headerLen)
	}

	totalLen := 4 + headerLen + len(frame.Payload)
	if totalLen > MaxFrameSize {
		return nil, fmt.Errorf("%w: total length %d", ErrFrameTooLarge, totalLen)
	}

	buf := make([]byte, totalLen)
	binary.BigEndian.PutUint32(buf[:4], uint32(headerLen))
	copy(buf[4:], headerBytes)
	copy(buf[4+headerLen:], frame.Payload)

	return buf, nil
}

func DecodeFrame(data []byte) (Frame, error) {
	if len(data) > MaxFrameSize {
		return Frame{}, fmt.Errorf("%w: total length %d", ErrFrameTooLarge, len(data))
	}

	if len(data) < 4 {
		return Frame{}, fmt.Errorf("%w: truncated length prefix", ErrInvalidFrame)
	}

	headerLen := int(binary.BigEndian.Uint32(data[:4]))
	if headerLen == 0 || headerLen > MaxHeaderSize {
		return Frame{}, fmt.Errorf("%w: invalid header length %d", ErrInvalidFrame, headerLen)
	}

	if 4+headerLen > len(data) {
		return Frame{}, fmt.Errorf("%w: truncated header", ErrInvalidFrame)
	}

	var header Header
	if err := json.Unmarshal(data[4:4+headerLen], &header); err != nil {
		return Frame{}, fmt.Errorf("%w: unmarshal header: %w", ErrInvalidFrame, err)
	}

	if header.Type == "" {
		return Frame{}, fmt.Errorf("%w: empty type", ErrInvalidFrame)
	}

	var payload []byte
	if payloadLen := len(data) - 4 - headerLen; payloadLen > 0 {
		payload = make([]byte, payloadLen)
		copy(payload, data[4+headerLen:])
	}

	return Frame{
		Header:  header,
		Payload: payload,
	}, nil
}
