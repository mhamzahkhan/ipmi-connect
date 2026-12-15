// SPDX-License-Identifier: MPL-2.0
// Derived from the ASPEED decoder port.

package ami

import (
	"math"

	"github.com/mhamzahkhan/ipmi-connect/internal/aspeed"
)

func videoConfig() aspeed.Config {
	return aspeed.Config{
		Quantizer:        signedQuantizer,
		Color:            studioColor,
		Layout420:        paddedLayout,
		ResetPalette:     true,
		ClearYUVOnResize: true,
		BlackBackground:  true,
	}
}

// MegaRAC interprets the original quantizer as signed, clamping negative
// values to one. The decoder supplies tables already scaled and truncated.
func signedQuantizer(table [64]int32, sel byte, chroma bool) [64]int32 {
	var aan [8]float64
	for i := range aan {
		aan[i] = math.Sqrt2 * math.Cos(float64(i)*math.Pi/16)
	}
	aan[0], aan[4] = 1, 1
	for i, value := range table {
		scale := aan[i/8] * aan[i%8]
		if value>>16 < int32(128*scale) {
			continue
		}
		// Truncation puts these positive luma values in the same bucket as 128.
		if !chroma && sel == 0 && (i == 61 || i == 63) {
			continue
		}
		table[i] = int32(scale) << 16
	}
	return table
}

func studioColor(y, cb, cr float64) [4]byte {
	clamp := func(v float64) byte {
		v = math.Floor(v)
		if math.IsNaN(v) || v <= 0 {
			return 0
		}
		if v >= 255 {
			return 255
		}
		return byte(v)
	}
	y = math.Round(1.164 * (y - 16))
	cb, cr = cb-128, cr-128
	return [4]byte{
		clamp(y + math.Floor(1.597656*cr+0.5)),
		clamp(y + math.Floor(-0.390625*cb+0.5) + math.Floor(-0.8125*cr+0.5)),
		clamp(y + math.Floor(2.015625*cb+0.5)),
		255,
	}
}

// Tile origins use a padded stride, but rows within a tile advance by
// the visible width. Split runs at the boundary between pixels and padding.
func paddedLayout(w, height, mbx, mby, row, source int) (int, int) {
	if (height+15)&^15 == 608 && mby == 37 && row >= 8 {
		return -1, 16 - source
	}
	stride := (w + 15) &^ 15
	pixel := mby*16*stride + mbx*16 + row*w + source
	r, col := pixel/stride, pixel%stride
	count := min(16-source, stride-col)
	if col >= w {
		return -1, count
	}
	count = min(count, w-col)
	return r*w + col, count
}
