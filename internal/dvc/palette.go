package dvc

// palette is the fixed 128-colour table of the 7-bit palette mode, as 0xAARRGGBB.
//
// It is built from 125 colours (every mix of five channel levels, indexed 25*blue + 5*green +
// red) and three greys, reordered by paletteOrder, which maps a wire index to that list.
var palette = buildPalette()

var paletteLevels = [5]uint32{0, 70, 127, 191, 255}

var paletteOrder = [128]byte{
	0, 25, 50, 75, 5, 30, 55, 80, 10, 35, 60, 85, 15, 40, 65, 90,
	1, 26, 51, 76, 6, 31, 56, 81, 11, 36, 61, 86, 16, 41, 66, 91,
	2, 27, 52, 77, 7, 32, 57, 82, 12, 37, 62, 87, 17, 42, 67, 92,
	3, 28, 53, 78, 8, 33, 58, 83, 13, 38, 63, 88, 18, 43, 68, 93,
	100, 101, 102, 103, 105, 106, 107, 108, 110, 111, 112, 113, 115, 116, 117, 118,
	20, 45, 70, 95, 21, 46, 71, 96, 22, 47, 72, 97, 23, 48, 73, 98,
	4, 29, 54, 79, 9, 34, 59, 84, 14, 39, 64, 89, 19, 44, 69, 94,
	120, 121, 122, 123, 104, 109, 114, 119, 24, 49, 74, 99, 124, 125, 126, 127,
}

func buildPalette() [128]uint32 {
	var base [128]uint32
	for i := range 125 {
		r, g, b := paletteLevels[i%5], paletteLevels[i/5%5], paletteLevels[i/25]
		base[i] = opaqueBlack | r<<16 | g<<8 | b
	}
	base[125], base[126], base[127] = 0xFF5F5F5F, 0xFF9F9F9F, 0xFFDFDFDF

	var p [128]uint32
	for i, j := range paletteOrder {
		p[i] = base[j]
	}
	return p
}
