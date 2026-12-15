package gameart

import (
	"encoding/binary"
	"errors"
	"image"
)

// A Nintendo 3DS SMDH holds the titles and icons of a game: "SMDH", then
// sixteen titles of 0x200 bytes at 0x8, then a 24×24 icon at 0x2040 and a
// 48×48 icon at 0x24C0. Icons are RGB565 in 8×8 tiles, row after row of
// tiles; inside a tile the pixels are in Morton order, x's bit first.
const (
	SMDHSize     = 0x36C0
	smdhLargeAt  = 0x24C0
	smdhLargeLen = 48 * 48 * 2
)

// SMDH returns the large icon of a 3DS SMDH as PNG.
func SMDH(b []byte) ([]byte, error) {
	if len(b) < smdhLargeAt+smdhLargeLen || string(b[:4]) != "SMDH" {
		return nil, errors.New("not an SMDH")
	}
	pix := b[smdhLargeAt:]
	img := image.NewNRGBA(image.Rect(0, 0, 48, 48))
	for i := range 48 * 48 {
		tile, in := i/64, i%64
		x, y := 0, 0
		for bit := range 3 { // undo the Morton order inside the tile
			x |= (in >> (2 * bit) & 1) << bit
			y |= (in >> (2*bit + 1) & 1) << bit
		}
		img.SetNRGBA(tile%6*8+x, tile/6*8+y, rgb565(binary.LittleEndian.Uint16(pix[2*i:])))
	}
	return encode(img)
}
