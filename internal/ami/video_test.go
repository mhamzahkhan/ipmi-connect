package ami

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"testing"

	"github.com/mhamzahkhan/ipmi-connect/internal/aspeed"
)

func syntheticFrame(w, h uint16, mode byte, words [3]uint32) []byte {
	frame := make([]byte, 98)
	binary.LittleEndian.PutUint16(frame[2:], 86)
	binary.LittleEndian.PutUint16(frame[13:], w)
	binary.LittleEndian.PutUint16(frame[15:], h)
	frame[55] = mode
	binary.LittleEndian.PutUint32(frame[69:], 12)
	for i, word := range words {
		binary.LittleEndian.PutUint32(frame[86+4*i:], word)
	}
	return frame
}

func vqFrame(w, h uint16, mode byte) []byte {
	// Palette-index-0 tile (Y=0x90, Cb=Cr=0x80), then end of frame.
	return syntheticFrame(w, h, mode, [3]uint32{0x59210101, 0x20000000, 0})
}

func TestVideoVQAndResolutionChange(t *testing.T) {
	var d VideoDecoder
	for _, size := range [][2]uint16{{8, 8}, {7, 5}} {
		w, h, rgba, err := d.Decode(vqFrame(size[0], size[1], 0))
		if err != nil || w != int(size[0]) || h != int(size[1]) {
			t.Fatalf("bad geometry: %dx%d, err = %v", w, h, err)
		}
		if !bytes.Equal(rgba, bytes.Repeat([]byte{149, 149, 149, 255}, w*h)) {
			t.Fatalf("unexpected pixels for %dx%d: first %v, last %v", w, h, rgba[:4], rgba[len(rgba)-4:])
		}
	}
}

func TestVideoMatchesAMIReference(t *testing.T) {
	for _, tt := range []struct {
		name string
		raw  []byte
		want string // SHA-256 of the reference decoder's RGBA output for the same input
	}{
		{
			// JPEG block: zero DC in all channels; Cb has a single +31 AC at
			// horizontal frequency 4, whose unsigned quantizer is above 127.
			"JPEG-signed-quant", syntheticFrame(8, 8, 0, [3]uint32{0x028ffe7f, 0x81200000, 0}),
			"2eec7441c8fb26ee29eb38e8f4de4eb283599817e0b40c17acd080cdddb40640",
		},
		{"VQ-420", vqFrame(16, 16, 1), "1a0d83c0e7408f11e885358e756aeb85541ad4f05391be85be8191279f137e06"},
		{"VQ-420-odd-size", vqFrame(13, 9, 1), "5e781848e90c2d5e49bb83ccb7d77e0a97044d5e9f765604203b6a3ab14ec2a9"},
		{
			// Skip to tile (1,1) of a new, non-aligned framebuffer.
			"VQ-420-offset", syntheticFrame(30, 19, 1, [3]uint32{0xd0101921, 0x01012000, 0}),
			"284e0902893252c08cabc957fd22297008a809f6bd3bc86d9ff4cf4e01f2aa2a",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var d VideoDecoder
			_, _, rgba, err := d.Decode(tt.raw)
			if err != nil {
				t.Fatal(err)
			}
			if got := fmt.Sprintf("%x", sha256.Sum256(rgba)); got != tt.want {
				t.Fatalf("pixel digest = %s; want %s (first %v, last %v)", got, tt.want, rgba[:4], rgba[len(rgba)-4:])
			}
		})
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

func TestSignedQuantizersMatchReference(t *testing.T) {
	const want = "7d95cd57689ca9ecbffe173db5c19476442a7f1a4ca8d2b067645d2bd70dd842"
	var tables []byte
	for _, plane := range []int{0, 1} {
		for sel := range byte(8) {
			var captured [][64]int32
			cfg := videoConfig()
			cfg.Quantizer = func(table [64]int32, selector byte, chroma bool) [64]int32 {
				result := signedQuantizer(table, selector, chroma)
				captured = append(captured, result)
				return result
			}
			d := aspeed.NewDecoderWithConfig(cfg)
			h := aspeed.Header{Width: 8, Height: 8, LumaSelector: sel, ChromaSelector: sel, AdvanceSelector: sel}
			if err := d.Decode(h, []byte{0, 0, 0, 0x90, 0, 0, 0, 0}); err != nil {
				t.Fatal(err)
			}
			if captured[plane] != captured[plane+2] {
				t.Fatalf("selector %d plane %d differs between passes", sel, plane)
			}
			for _, q := range captured[plane] {
				tables = binary.LittleEndian.AppendUint32(tables, uint32(q))
			}
		}
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(tables)); got != want {
		t.Fatalf("quantizers = %s, want %s", got, want)
	}
}

func FuzzVideoDecode(f *testing.F) {
	f.Add(vqFrame(13, 9, 1))
	f.Add(syntheticFrame(8, 8, 0, [3]uint32{0x028ffe7f, 0x81200000, 0}))
	f.Fuzz(func(t *testing.T, raw []byte) {
		var d VideoDecoder
		for range 2 {
			w, h, rgba, err := d.Decode(raw)
			if err == nil && len(rgba) != w*h*4 {
				t.Fatalf("%dx%d: %d bytes", w, h, len(rgba))
			}
		}
	})
}
