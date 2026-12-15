package dvc

import "testing"

// FuzzAdd feeds arbitrary command bytes at arbitrary geometry, mode and flags, twice on one
// decoder so the second packet runs on the first's picture. Nothing may panic, and a finished
// frame must be exactly width*height*4 bytes.
func FuzzAdd(f *testing.F) {
	f.Add(uint16(4), uint16(4), byte(ModeRGB15), byte(3), []byte{0xFC, 0x00, 0x22, 0x83, 0xE0, 0x44, 0x6A, 0x44})
	f.Add(uint16(16), uint16(2), byte(ModeGrey7), byte(3), []byte{0xC0, 0xFF, 0x75, 0x2A, 0x21, 0x4E})
	f.Add(uint16(1024), uint16(768), byte(ModeRGB15), byte(3), []byte{0x00, 0x00, 0x00, 0x18})
	f.Add(uint16(3), uint16(1), byte(ModeRGB23), byte(1), []byte{0x7F, 0xFF, 0xFF, 0x41})
	f.Add(uint16(2), uint16(2), byte(ModePalette7), byte(2), []byte{0x60, 0x70, 0xFF})
	f.Fuzz(func(t *testing.T, w, h uint16, mode, flags byte, data []byte) {
		d := NewDecoder()
		for range 2 {
			done, err := d.Add(Mode(mode%4+1), int(w), int(h), flags, data)
			if err != nil {
				return
			}
			if done && len(d.Frame()) != int(w)*int(h)*4 {
				t.Fatalf("frame is %d bytes, want %d", len(d.Frame()), int(w)*int(h)*4)
			}
			flags |= FlagStartOfFrame | FlagEndOfFrame
		}
	})
}
