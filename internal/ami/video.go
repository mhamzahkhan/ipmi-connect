package ami

import (
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/mhamzahkhan/ipmi-connect/internal/aspeed"
)

const videoHeaderSize = 86

// VideoDecoder applies AMI ASPEED frames in order; its zero value is ready to use.
type VideoDecoder struct {
	decoder *aspeed.Decoder
}

// Decode returns the current image. RGBA aliases the decoder's frame buffer.
func (d *VideoDecoder) Decode(frame []byte) (width, height int, rgba []byte, err error) {
	h, stream, err := videoHeader(frame)
	if err != nil {
		return 0, 0, nil, err
	}
	if d.decoder == nil {
		d.decoder = aspeed.NewDecoder()
	}
	if err := d.decoder.Decode(h, stream); err != nil {
		return 0, 0, nil, err
	}
	return h.Width, h.Height, d.decoder.Frame(), nil
}

func videoHeader(frame []byte) (aspeed.Header, []byte, error) {
	if len(frame) < videoHeaderSize || len(frame) > maxFrameBytes {
		return aspeed.Header{}, nil, errors.New("invalid AMI video frame length")
	}
	h := aspeed.Header{
		Width:           int(binary.LittleEndian.Uint16(frame[13:])),
		Height:          int(binary.LittleEndian.Uint16(frame[15:])),
		LumaSelector:    frame[44],
		ChromaSelector:  frame[44],
		AdvanceSelector: frame[47],
		ChromaUsesLuma:  frame[45] == 1,
		Mode420:         frame[55],
		AMI:             true,
	}
	if h.Width < 1 || h.Height < 1 || h.Width > aspeed.MaxWidth || h.Height > aspeed.MaxHeight {
		return aspeed.Header{}, nil, fmt.Errorf("invalid AMI video dimensions %dx%d", h.Width, h.Height)
	}
	if frame[53] != 0 {
		return aspeed.Header{}, nil, errors.New("AMI video payload encryption is not supported")
	}
	if h.Mode420 > 1 {
		return aspeed.Header{}, nil, errors.New("invalid AMI video chroma mode")
	}
	n := binary.LittleEndian.Uint32(frame[69:])
	if n < 8 || n > uint32(len(frame)-videoHeaderSize) {
		return aspeed.Header{}, nil, errors.New("invalid AMI compressed video length")
	}
	return h, frame[videoHeaderSize : videoHeaderSize+int(n)], nil
}
