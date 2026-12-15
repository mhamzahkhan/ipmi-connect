package ami

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func vqFrame(w, h uint16, mode byte) []byte {
	frame := make([]byte, 98)
	binary.LittleEndian.PutUint16(frame[2:], 86)
	binary.LittleEndian.PutUint16(frame[13:], w)
	binary.LittleEndian.PutUint16(frame[15:], h)
	frame[55] = mode
	binary.LittleEndian.PutUint32(frame[69:], 12)
	// One palette-index-0 VQ tile, followed by end of frame.
	binary.LittleEndian.PutUint32(frame[86:], 0x59210101) // update palette 0: Y=0x90, Cb=Cr=0x80
	binary.LittleEndian.PutUint32(frame[90:], 0x20000000)
	return frame
}

func TestVideoVQAndResolutionChange(t *testing.T) {
	var d VideoDecoder
	for _, size := range []struct {
		w, h uint16
		mode byte
	}{{8, 8, 0}, {16, 16, 1}, {13, 9, 1}} {
		w, h, rgba, err := d.Decode(vqFrame(size.w, size.h, size.mode))
		if err != nil || w != int(size.w) || h != int(size.h) {
			t.Fatalf("bad geometry: %dx%d, err = %v", w, h, err)
		}
		if !bytes.Equal(rgba, bytes.Repeat([]byte{149, 149, 149, 255}, w*h)) {
			t.Fatalf("unexpected pixels for %dx%d: first %v, last %v", w, h, rgba[:4], rgba[len(rgba)-4:])
		}
	}
}

func TestVideoRejectsTruncationAndGeometry(t *testing.T) {
	var d VideoDecoder
	for _, frame := range [][]byte{vqFrame(8, 8, 0)[:85], vqFrame(8, 8, 0)[:94], vqFrame(0, 8, 0), vqFrame(65535, 8, 0)} {
		if _, _, _, err := d.Decode(frame); err == nil {
			t.Fatal("accepted invalid frame")
		}
	}
}

func FuzzVideoHeader(f *testing.F) {
	f.Add(vqFrame(8, 8, 0))
	f.Add(make([]byte, 86))
	f.Fuzz(func(t *testing.T, raw []byte) {
		h, stream, err := videoHeader(raw)
		if err == nil && (h.Width < 1 || h.Width > 1920 || h.Height < 1 || h.Height > 1200 || len(stream) < 8) {
			t.Fatalf("accepted invalid geometry or payload: %+v, %d bytes", h, len(stream))
		}
	})
}
