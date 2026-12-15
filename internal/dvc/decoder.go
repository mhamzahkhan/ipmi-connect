// Package dvc decodes Avocent DVC video, the run-length codec iDRAC7/8 BMCs stream on their
// video channel (packets 129, 130, 131 and 138). The wire format is described in docs/protocols.md.
//
// A frame is a byte stream of commands over a linear cursor that runs across the whole picture,
// row by row from the top left:
//
//	000nnnnn  no change:   skip a run of pixels (they keep the previous frame's values)
//	001nnnnn  repeat left: fill a run with the pixel left of the cursor
//	010nnnnn  copy above:  copy a run from one row up, one pixel at a time
//	011cbbbb  series:      4 pixels of two colours, then 7 more per continuation byte while c is set
//	1vvvvvvv  literal:     one pixel; the mode sets how many more bytes follow
package dvc

import (
	"errors"
	"fmt"
)

// Mode is the colour mode, chosen by the BMC and named by the packet ID.
type Mode byte

// The four DVC colour modes.
const (
	ModeRGB15    Mode = iota + 1 // 15-bit RGB, two bytes per literal
	ModePalette7                 // 7-bit fixed palette, one byte per literal
	ModeGrey7                    // 7-bit grey, one byte per literal
	ModeRGB23                    // 23-bit RGB (8/8/7), three bytes per literal
)

// Flag bits in byte 8 of a DVC payload header.
const (
	FlagStartOfFrame byte = 1 << 0 // move the cursor to the first pixel before this packet's data
	FlagEndOfFrame   byte = 1 << 1 // this packet completes the frame
)

// MaxSide bounds the frame geometry a packet may announce (the vendor viewer refuses ~2000).
const MaxSide = 2048

// maxFrameBytes bounds the command bytes buffered for one frame. A frame of literals in the
// widest mode needs 3 bytes a pixel; anything far beyond that is a stream that never ends.
const maxFrameBytes = 4 * MaxSide * MaxSide

// opaqueBlack is the initial value of every pixel. Pixels are stored as 0xAARRGGBB because the
// series command compares whole values, alpha included (repeat left at pixel 0 writes alpha 0).
const opaqueBlack = 0xFF000000

// Errors returned by Add.
var (
	ErrBadGeometry   = errors.New("dvc: implausible frame size")
	ErrFrameTooLarge = errors.New("dvc: frame data exceeds the size limit")
)

// ModeForPacket maps a video-channel packet ID to its DVC colour mode. The 0x86xx IDs are
// aliases the BMC may also use.
func ModeForPacket(id uint16) (Mode, bool) {
	switch id {
	case 129, 34305:
		return ModeRGB15, true
	case 130, 34306:
		return ModePalette7, true
	case 131, 34307:
		return ModeGrey7, true
	case 138, 34314:
		return ModeRGB23, true
	}
	return 0, false
}

// Decoder keeps the picture between frames: "no change" and "copy above" read the previous one.
type Decoder struct {
	width, height int
	pixels        []uint32
	rgba          []byte
	pending       []byte // command bytes of the frame being received
	inFrame       bool   // a start of frame has arrived and its end has not
	frameMode     Mode   // colour mode of the frame being received
}

// NewDecoder returns a decoder with no picture yet.
func NewDecoder() *Decoder {
	return &Decoder{}
}

// Size returns the picture size in pixels.
func (d *Decoder) Size() (width, height int) {
	return d.width, d.height
}

// Add takes one packet's command bytes. It buffers a frame from its start-of-frame packet and
// decodes it whole when the end-of-frame packet arrives, so commands may span packets. It
// reports whether the picture was updated. Packets outside a frame are dropped.
func (d *Decoder) Add(mode Mode, width, height int, flags byte, data []byte) (frameDone bool, err error) {
	if width <= 0 || height <= 0 || width > MaxSide || height > MaxSide {
		return false, fmt.Errorf("%w: %dx%d", ErrBadGeometry, width, height)
	}
	if width != d.width || height != d.height {
		d.resize(width, height)
	}

	if flags&FlagStartOfFrame != 0 {
		d.pending, d.inFrame, d.frameMode = d.pending[:0], true, mode
	}
	if !d.inFrame {
		return false, nil
	}
	if mode != d.frameMode { // the buffered bytes would decode out of step in another mode
		d.DropPartialFrame()
		return false, nil
	}
	if len(d.pending)+len(data) > maxFrameBytes {
		d.pending, d.inFrame = d.pending[:0], false
		return false, ErrFrameTooLarge
	}
	d.pending = append(d.pending, data...)

	if flags&FlagEndOfFrame == 0 {
		return false, nil
	}
	d.decode(mode, d.pending)
	d.pending, d.inFrame = d.pending[:0], false
	return true, nil
}

// DropPartialFrame forgets a frame that has started but not ended, keeping the picture. Call it
// when the stream breaks (a reconnect), so the next connection's packets do not finish it.
func (d *Decoder) DropPartialFrame() {
	d.pending, d.inFrame = d.pending[:0], false
}

// Frame returns the picture as RGBA (width*height*4 bytes). The slice is reused by the next call.
func (d *Decoder) Frame() []byte {
	for i, p := range d.pixels {
		d.rgba[4*i] = byte(p >> 16)
		d.rgba[4*i+1] = byte(p >> 8)
		d.rgba[4*i+2] = byte(p)
		d.rgba[4*i+3] = 0xFF
	}
	return d.rgba
}

func (d *Decoder) resize(width, height int) {
	d.width, d.height = width, height
	d.pixels = make([]uint32, width*height)
	for i := range d.pixels {
		d.pixels[i] = opaqueBlack
	}
	d.rgba = make([]byte, 4*width*height)
	d.pending, d.inFrame = d.pending[:0], false
}

// decode applies one frame's commands. A command cut off by the end of the frame is applied
// with what it has (a run) or dropped (a series or literal).
func (d *Decoder) decode(mode Mode, data []byte) {
	end := len(d.pixels)
	cursor := 0
	for i := 0; i < len(data); {
		cmd := data[i]
		if cmd&0x80 != 0 {
			n := literalLen(mode)
			if i+n > len(data) {
				return
			}
			if cursor < end {
				d.pixels[cursor] = literalPixel(mode, data[i:i+n])
			}
			cursor++
			i += n
			continue
		}

		if cmd&0xE0 == 0x60 {
			i, cursor = d.series(data, i, cursor)
			continue
		}

		run, used := readRun(data[i:], mode)
		i += used
		switch cmd & 0xE0 {
		case 0x00: // no change
			cursor = min(cursor+run, end)
		case 0x20: // repeat left
			colour := uint32(0)
			if cursor > 0 && cursor <= end {
				colour = d.pixels[cursor-1]
			}
			n := max(min(run, end-cursor), 0)
			for k := range n {
				d.pixels[cursor+k] = colour
			}
			cursor += n
		case 0x40: // copy above
			src := cursor - d.width
			if src < 0 {
				continue // first row: nothing to copy, and the cursor stays put
			}
			n := max(min(run, end-cursor), 0)
			// One pixel at a time, forwards: a run longer than a row reads pixels this run wrote.
			for k := range n {
				d.pixels[cursor+k] = d.pixels[src+k]
			}
			cursor += n
		}
	}
}

// series decodes a two-colour series at data[i]. Colour A is the pixel left of the cursor and B
// the nearest earlier pixel that differs from it; set bits draw B. It returns the next command
// index and the cursor.
func (d *Decoder) series(data []byte, i, cursor int) (next, newCursor int) {
	end := len(d.pixels)
	a := uint32(0)
	if cursor > 0 && cursor <= end {
		a = d.pixels[cursor-1]
	}
	b := a
	for k := min(cursor, end) - 2; k >= 0; k-- {
		if d.pixels[k] != a {
			b = d.pixels[k]
			break
		}
	}

	draw := func(bits byte, count int) {
		// The vendor viewer skips a group that would reach the last pixel; a real encoder never sends one.
		if cursor+count >= end {
			return
		}
		for k := range count {
			if bits&(1<<(count-1-k)) != 0 {
				d.pixels[cursor+k] = b
			} else {
				d.pixels[cursor+k] = a
			}
		}
		cursor += count
	}

	cmd := data[i]
	draw(cmd&0x0F, 4)
	i++
	if cmd&0x10 == 0 {
		return i, cursor
	}
	for i < len(data) {
		c := data[i]
		i++
		draw(c&0x7F, 7)
		if c&0x80 == 0 {
			break
		}
	}
	return i, cursor
}

// readRun reads a run length: 5 bits in the command byte, extended by up to four more bytes with
// the same top three bits, least significant first. The one-byte modes add 2. It returns the run
// and the number of bytes used.
func readRun(data []byte, mode Mode) (run, used int) {
	top := data[0] & 0xE0
	run = int(data[0] & 0x1F)
	used = 1
	for k := 1; k <= 4 && used < len(data) && data[used]&0xE0 == top; k++ {
		run |= int(data[used]&0x1F) << (5 * k)
		used++
	}
	if mode == ModePalette7 || mode == ModeGrey7 {
		run += 2
	}
	return run, used
}

func literalLen(mode Mode) int {
	switch mode {
	case ModeRGB15:
		return 2
	case ModeRGB23:
		return 3
	default:
		return 1
	}
}

// literalPixel builds a pixel from a literal's bytes; b[0] has bit 7 set.
func literalPixel(mode Mode, b []byte) uint32 {
	switch mode {
	case ModeRGB15:
		v := uint32(b[0]&0x7F)<<8 | uint32(b[1])
		return opaqueBlack | (v>>10&0x1F)<<19 | (v>>5&0x1F)<<11 | (v&0x1F)<<3
	case ModeRGB23:
		v := uint32(b[0]&0x7F)<<16 | uint32(b[1])<<8 | uint32(b[2])
		return opaqueBlack | (v>>15&0xFF)<<16 | (v>>7&0xFF)<<8 | (v&0x7F)<<1
	case ModeGrey7:
		g := uint32(b[0]&0x7F) << 1
		return opaqueBlack | g<<16 | g<<8 | g
	default:
		return palette[b[0]&0x7F]
	}
}
