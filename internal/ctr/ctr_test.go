package ctr

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"unicode/utf16"

	"gameforge/internal/gameart"
	"gameforge/internal/z3ds"
)

// smdh is an SMDH whose English long title is title, with a short one
// that must not be used, and whose large icon is white with a red pixel at
// (9, 2).
func smdh(title string) []byte {
	b := make([]byte, gameart.SMDHSize)
	copy(b, "SMDH")
	for i, c := range utf16.Encode([]rune("SHORT")) {
		binary.LittleEndian.PutUint16(b[8+1*0x200+2*i:], c)
	}
	for i, c := range utf16.Encode([]rune(title)) {
		binary.LittleEndian.PutUint16(b[8+1*0x200+0x80+2*i:], c)
	}
	for i := range 48 * 48 {
		binary.LittleEndian.PutUint16(b[0x24C0+2*i:], 0xFFFF)
	}
	// (9, 2): tile 1, inside it x=1, y=2: Morton index 1 + 8 = 9.
	binary.LittleEndian.PutUint16(b[0x24C0+2*(64+9):], 0xF800)
	return b
}

// cart is an NCSD whose first partition (at 0x4000) is an NCCH with an
// ExeFS at 0x5000 holding the SMDH as "icon".
func cart(decrypted bool) []byte {
	img := make([]byte, 0x5200+gameart.SMDHSize+0x100)
	copy(img[0x100:], "NCSD")
	binary.LittleEndian.PutUint32(img[0x120:], 0x4000/0x200)
	n := img[0x4000:]
	copy(n[0x100:], "NCCH")
	copy(n[0x150:], "CTR-P-ATST")
	if decrypted {
		n[0x188+7] = 0x04
	}
	binary.LittleEndian.PutUint32(n[0x1A0:], 0x1000/0x200)
	copy(img[0x5000:], "icon")
	binary.LittleEndian.PutUint32(img[0x5000+12:], gameart.SMDHSize)
	copy(img[0x5200:], smdh("Test Game"))
	return img
}

func checkIcon(t *testing.T, b []byte) {
	t.Helper()
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds() != image.Rect(0, 0, 48, 48) {
		t.Fatalf("icon %v", img.Bounds())
	}
	red := color.NRGBAModel.Convert(img.At(9, 2)).(color.NRGBA)
	white := color.NRGBAModel.Convert(img.At(10, 2)).(color.NRGBA)
	if red != (color.NRGBA{255, 0, 0, 255}) || white != (color.NRGBA{255, 255, 255, 255}) {
		t.Errorf("pixels %v %v", red, white)
	}
}

func TestCart(t *testing.T) {
	img := cart(true)
	info, err := Read(bytes.NewReader(img), int64(len(img)), z3ds.NCSD)
	if err != nil || info.Code != "CTR-P-ATST" || info.Title != "Test Game" {
		t.Fatalf("%+v %v", info, err)
	}
	checkIcon(t, info.Icon)

	// Encrypted: the code only.
	img = cart(false)
	info, err = Read(bytes.NewReader(img), int64(len(img)), z3ds.NCSD)
	if err != nil || info.Code != "CTR-P-ATST" || info.Title != "" || info.Icon != nil {
		t.Fatalf("encrypted: %+v %v", info, err)
	}
}

// TestCompressedCart reads a .zcci without decompressing it to a file.
func TestCompressedCart(t *testing.T) {
	img := cart(true)
	p := filepath.Join(t.TempDir(), "game.zcci")
	f, _ := os.Create(p)
	if _, err := z3ds.Compress(context.Background(), f, bytes.NewReader(img), int64(len(img)), z3ds.NCSD, nil, nil); err != nil {
		t.Fatal(err)
	}
	f.Close()
	f, _ = os.Open(p)
	defer f.Close()
	st, _ := f.Stat()
	z, err := z3ds.NewReader(f, st.Size())
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	info, err := Read(z, z.Size(), z.Header().Type)
	if err != nil || info.Title != "Test Game" {
		t.Fatalf("%+v %v", info, err)
	}
	checkIcon(t, info.Icon)
}

func TestCIA(t *testing.T) {
	le := binary.LittleEndian
	// Sections: header 0x2020 → 0x2040, certificates 0xA00, ticket 0x350
	// (0x380), title metadata 0xB34 (0xB40): contents at 0x3900, 0x1000
	// of them, then the meta at 0x4900 with the SMDH at 0x400.
	img := make([]byte, 0x4900+0x3AC0)
	le.PutUint32(img, 0x2020)
	le.PutUint32(img[8:], 0xA00)
	le.PutUint32(img[0x0C:], 0x350)
	le.PutUint32(img[0x10:], 0xB34)
	le.PutUint32(img[0x14:], 0x3AC0)
	le.PutUint64(img[0x18:], 0x1000)
	copy(img[0x4900+0x400:], smdh("CIA Game"))
	if d, ok := z3ds.Detect(bytes.NewReader(img)); !ok || d.Type != z3ds.CIA {
		t.Fatalf("detect %+v", d)
	}
	info, err := Read(bytes.NewReader(img), int64(len(img)), z3ds.CIA)
	if err != nil || info.Title != "CIA Game" || info.Code != "" {
		t.Fatalf("%+v %v", info, err)
	}
	checkIcon(t, info.Icon)
}

func Test3DSX(t *testing.T) {
	img := make([]byte, 0x100+gameart.SMDHSize)
	copy(img, "3DSX")
	binary.LittleEndian.PutUint16(img[4:], 0x2C)
	binary.LittleEndian.PutUint32(img[0x20:], 0x100)
	binary.LittleEndian.PutUint32(img[0x24:], gameart.SMDHSize)
	copy(img[0x100:], smdh("Spider-Man\nEdge of  Time\n"))
	info, err := Read(bytes.NewReader(img), int64(len(img)), z3ds.DSX)
	if err != nil || info.Title != "Spider-Man - Edge of Time" {
		t.Fatalf("%+v %v", info, err)
	}
	checkIcon(t, info.Icon)
}
