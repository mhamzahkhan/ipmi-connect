package dvc

import (
	"bytes"
	"testing"
)

const (
	red   = 0xFFF80000 // 15-bit 0x7C00
	green = 0xFF00F800 // 15-bit 0x03E0
	grey  = 0xFF808080 // 7-bit grey 0x40
	white = 0xFFFEFEFE // 7-bit grey 0x7F
	black = 0xFF000000
)

func TestDecodeFrames(t *testing.T) {
	tests := []struct {
		name          string
		mode          Mode
		width, height int
		data          []byte
		want          []uint32
	}{
		{
			name: "15-bit literal, repeat left, copy above and series", mode: ModeRGB15, width: 4, height: 4,
			data: []byte{0xFC, 0x00, 0x22, 0x83, 0xE0, 0x44, 0x6A, 0x44},
			want: []uint32{
				red, red, red, green,
				red, red, red, green,
				red, green, red, green,
				red, green, red, green,
			},
		},
		{
			name: "7-bit grey series with continuation and +2 run bias", mode: ModeGrey7, width: 16, height: 2,
			data: []byte{0xC0, 0xFF, 0x75, 0x2A, 0x21, 0x4E},
			want: repeatRow(2, []uint32{
				grey, white, white, grey, white, grey, white, grey,
				white, grey, white, grey, white, white, white, white,
			}),
		},
		{
			name: "copy above runs forwards past one row, repeating the pattern", mode: ModeRGB15, width: 2, height: 3,
			// red, green, then copy above 4: rows 1 and 2 repeat row 0.
			data: []byte{0xFC, 0x00, 0x83, 0xE0, 0x44},
			want: []uint32{red, green, red, green, red, green},
		},
		{
			name: "copy above on the first row does nothing and keeps the cursor", mode: ModeRGB15, width: 2, height: 1,
			data: []byte{0x41, 0xFC, 0x00, 0x83, 0xE0},
			want: []uint32{red, green},
		},
		{
			name: "repeat left at cursor 0 writes the alpha-0 value", mode: ModeRGB15, width: 2, height: 1,
			data: []byte{0x22},
			want: []uint32{0, 0},
		},
		{
			name: "no change keeps the previous pixels", mode: ModeRGB15, width: 3, height: 1,
			data: []byte{0x02, 0xFC, 0x00},
			want: []uint32{black, black, red},
		},
		{
			name: "palette literal", mode: ModePalette7, width: 1, height: 1,
			data: []byte{0xE3},
			want: []uint32{0xFFFF00BF},
		},
		{
			name: "23-bit literal", mode: ModeRGB23, width: 1, height: 1,
			data: []byte{0xFF, 0xFF, 0xFF},
			want: []uint32{0xFFFFFFFE},
		},
		{
			name: "literal past the end is dropped", mode: ModeRGB15, width: 1, height: 1,
			data: []byte{0xFC, 0x00, 0x83, 0xE0},
			want: []uint32{red},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := NewDecoder()

			done, err := d.Add(tt.mode, tt.width, tt.height, FlagStartOfFrame|FlagEndOfFrame, tt.data)

			if err != nil || !done {
				t.Fatalf("Add = %v, %v; want frame done, no error", done, err)
			}
			if !equalPixels(d.pixels, tt.want) {
				t.Errorf("pixels = %08X\nwant     %08X", d.pixels, tt.want)
			}
		})
	}
}

func TestReadRun(t *testing.T) {
	tests := []struct {
		name     string
		mode     Mode
		data     []byte
		wantRun  int
		wantUsed int
	}{
		{name: "whole 1024x768 frame unchanged", mode: ModeRGB15, data: []byte{0x00, 0x00, 0x00, 0x18}, wantRun: 24 << 15, wantUsed: 4},
		{name: "stops at a different command", mode: ModeRGB15, data: []byte{0x00, 0x00, 0x1E, 0x17, 0x40}, wantRun: 30<<10 | 23<<15, wantUsed: 4},
		{name: "at most four extension bytes", mode: ModeRGB15, data: []byte{1, 1, 1, 1, 1, 1}, wantRun: 1 + 32 + 1024 + 32768 + 1048576, wantUsed: 5},
		{name: "+2 bias in the 7-bit palette mode", mode: ModePalette7, data: []byte{0x1F, 0x01}, wantRun: 31 | 1<<5 + 2, wantUsed: 2},
		{name: "no bias in 15-bit mode", mode: ModeRGB15, data: []byte{0x1F, 0x01}, wantRun: 63, wantUsed: 2},
		{name: "cut off at the end of the frame uses the bits it has", mode: ModeRGB15, data: []byte{0x03}, wantRun: 3, wantUsed: 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			run, used := readRun(tt.data, tt.mode)

			if run != tt.wantRun || used != tt.wantUsed {
				t.Errorf("readRun = %d, %d; want %d, %d", run, used, tt.wantRun, tt.wantUsed)
			}
		})
	}
}

// A frame split over packets decodes as one stream: a literal's second byte arrives in the next packet.
func TestFrameSpanningPackets(t *testing.T) {
	d := NewDecoder()

	steps := []struct {
		flags    byte
		data     []byte
		wantDone bool
	}{
		{flags: FlagStartOfFrame, data: []byte{0xFC}, wantDone: false},
		{flags: 0, data: []byte{0x00, 0x83}, wantDone: false},
		{flags: FlagEndOfFrame, data: []byte{0xE0}, wantDone: true},
	}
	for i, s := range steps {
		done, err := d.Add(ModeRGB15, 2, 1, s.flags, s.data)
		if err != nil || done != s.wantDone {
			t.Fatalf("step %d: Add = %v, %v; want %v, nil", i, done, err, s.wantDone)
		}
	}

	if want := []uint32{red, green}; !equalPixels(d.pixels, want) {
		t.Errorf("pixels = %08X, want %08X", d.pixels, want)
	}
}

func TestPacketsBeforeFirstStartOfFrameAreDropped(t *testing.T) {
	d := NewDecoder()

	done, err := d.Add(ModeRGB15, 1, 1, FlagEndOfFrame, []byte{0xFC, 0x00})

	if err != nil || done {
		t.Fatalf("Add = %v, %v; want not done, no error", done, err)
	}
}

func TestRejectsImplausibleGeometry(t *testing.T) {
	for _, size := range [][2]int{{0, 768}, {1024, 0}, {MaxSide + 1, 8}, {8, MaxSide + 1}} {
		d := NewDecoder()
		if _, err := d.Add(ModeRGB15, size[0], size[1], FlagStartOfFrame|FlagEndOfFrame, nil); err == nil {
			t.Errorf("%dx%d: want error", size[0], size[1])
		}
	}
}

func TestFrameIsRGBA(t *testing.T) {
	d := NewDecoder()
	if _, err := d.Add(ModeRGB15, 2, 1, FlagStartOfFrame|FlagEndOfFrame, []byte{0xFC, 0x00, 0x83, 0xE0}); err != nil {
		t.Fatal(err)
	}

	want := []byte{0xF8, 0, 0, 0xFF, 0, 0xF8, 0, 0xFF}
	if got := d.Frame(); !bytes.Equal(got, want) {
		t.Errorf("Frame = % x, want % x", got, want)
	}
}

func TestModeForPacket(t *testing.T) {
	tests := []struct {
		id     uint16
		want   Mode
		wantOK bool
	}{
		{129, ModeRGB15, true}, {130, ModePalette7, true}, {131, ModeGrey7, true}, {138, ModeRGB23, true},
		{34305, ModeRGB15, true}, {34314, ModeRGB23, true},
		{134, 0, false}, {0, 0, false},
	}
	for _, tt := range tests {
		got, ok := ModeForPacket(tt.id)
		if got != tt.want || ok != tt.wantOK {
			t.Errorf("ModeForPacket(%d) = %v, %v; want %v, %v", tt.id, got, ok, tt.want, tt.wantOK)
		}
	}
}

func TestPaletteMatchesItsConstruction(t *testing.T) {
	levels := [5]uint32{0, 70, 127, 191, 255}
	for i := range 0x40 {
		want := uint32(0xFF000000) | levels[(i>>4)&3]<<16 | levels[(i>>2)&3]<<8 | levels[i&3]
		if palette[i] != want {
			t.Errorf("palette[%#x] = %08X, want %08X", i, palette[i], want)
		}
	}
	if palette[0x7C] != 0xFFFFFFFF || palette[0x7F] != 0xFFDFDFDF {
		t.Errorf("palette tail = %08X %08X", palette[0x7C], palette[0x7F])
	}
}

func repeatRow(n int, row []uint32) []uint32 {
	var out []uint32
	for range n {
		out = append(out, row...)
	}
	return out
}

func equalPixels(a, b []uint32) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// After a reconnect the half-received frame must not be finished by the new stream's packets.
func TestDropPartialFrameDiscardsBufferedBytes(t *testing.T) {
	d := NewDecoder()
	if _, err := d.Add(ModeRGB15, 2, 1, FlagStartOfFrame, []byte{0xFC}); err != nil {
		t.Fatal(err)
	}

	d.DropPartialFrame()
	done, err := d.Add(ModeRGB15, 2, 1, FlagEndOfFrame, []byte{0x00, 0x83, 0xE0})

	if err != nil || done {
		t.Fatalf("Add = %v, %v; want the continuation dropped", done, err)
	}
	if want := []uint32{black, black}; !equalPixels(d.pixels, want) {
		t.Errorf("pixels = %08X, want %08X", d.pixels, want)
	}
}

// A frame's bytes are only meaningful in one colour mode; a mode change mid-frame drops it.
func TestModeChangeMidFrameDropsTheFrame(t *testing.T) {
	d := NewDecoder()
	if _, err := d.Add(ModeRGB15, 1, 1, FlagStartOfFrame, []byte{0xFC}); err != nil {
		t.Fatal(err)
	}

	done, err := d.Add(ModeRGB23, 1, 1, FlagEndOfFrame, []byte{0x00, 0x00})

	if err != nil || done {
		t.Fatalf("Add = %v, %v; want the mixed-mode frame dropped", done, err)
	}
	if want := []uint32{black}; !equalPixels(d.pixels, want) {
		t.Errorf("pixels = %08X, want %08X", d.pixels, want)
	}
}
