package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gameforge/internal/config"
	"gameforge/internal/nointro"
	"gameforge/internal/z3ds"
)

// fake3DS is a small decrypted cartridge image: an NCSD header, its first
// partition (an NCCH) at 0x4000, then data.
func fake3DS() []byte {
	img := make([]byte, 600<<10)
	copy(img[0x100:], "NCSD")
	binary.LittleEndian.PutUint32(img[0x120:], 0x4000/0x200)
	copy(img[0x4100:], "NCCH")
	img[0x4188+7] = 0x04 // NoCrypto
	for i := 0x5000; i < len(img); i++ {
		img[i] = byte(i / 1000)
	}
	return img
}

// Test3DSInROMsTab: a .3ds becomes a .zcci whichever archive is chosen, is
// verified and its original removed; a .zcci is listed as it is, and the
// Tools entry turns it back into the same .3ds.
func Test3DSInROMsTab(t *testing.T) {
	dir := t.TempDir()
	img := fake3DS()
	src := filepath.Join(dir, "Game (USA).3ds")
	os.WriteFile(src, img, 0o644)
	os.WriteFile(filepath.Join(dir, "Other.3ds"), []byte("not a 3DS image"), 0o644)

	u := &ui{cfg: &config.Config{SevenZipDelete: true, ROMArchive: "zip"}}
	sevenZip.ui = u
	removed := map[string]bool{}
	removeFile = func(p string) error { removed[filepath.Base(p)] = true; return os.Remove(p) }
	defer func() { removeFile, sevenZip.ui = removeOriginal, nil }()

	tab := &convTab{conv: sevenZipConverter, checked: map[string]bool{}}
	tab.add(u, []string{dir})
	if len(tab.items) != 2 {
		t.Fatalf("%d files listed", len(tab.items))
	}
	var game *convItem
	for _, it := range tab.items {
		if filepath.Base(it.path) == "Other.3ds" {
			if it.ok {
				t.Error("a file without a 3DS header can be compressed")
			}
			continue
		}
		game = it
	}
	if !game.ok || game.kind != z3ds.NCSD || game.platform != "Nintendo 3DS" || !strings.Contains(game.detail.String(), "Z3DS") {
		t.Fatalf("game: %+v %v", game, game.detail)
	}
	out := filepath.Join(dir, sevenZipConverter.outName(game))
	if filepath.Base(out) != "Game (USA).zcci" {
		t.Fatalf("output %s", out)
	}
	in, size, err := sevenZipConverter.run(context.Background(), u, game, out, false, func(bool, int64, int64) {})
	if err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(out)
	if in != int64(len(img)) || size != st.Size() || size >= in {
		t.Errorf("sizes %d -> %d (file %d)", in, size, st.Size())
	}
	if !removed["Game (USA).3ds"] {
		t.Error("original not removed")
	}
	if _, err := os.Stat(out + ".part"); err == nil {
		t.Error(".part left")
	}

	// Listed again: a Z3DS file is listed for what it is.
	it := &convItem{path: out}
	describeROM(it)
	if it.ok || !it.infoOnly || it.kind != "z3ds" {
		t.Fatalf("zcci: %+v", it)
	}

	// Back to .3ds with the Tools entry's job.
	if !z3dsJob.pick(out) || z3dsJob.target(out) != src {
		t.Fatalf("target %s", z3dsJob.target(out))
	}
	if err := z3dsJob.write(context.Background(), out, src, nil); err != nil {
		t.Fatal(err)
	}
	if back, _ := os.ReadFile(src); !bytes.Equal(back, img) {
		t.Fatal("the decompressed image differs")
	}
	// It never overwrites a file.
	if err := z3dsJob.write(context.Background(), out, src, nil); err == nil {
		t.Error("an existing file was overwritten")
	}
}

// TestCIAInROMsTab: a .cia becomes a .zcia and decompresses back to a .cia.
func TestCIAInROMsTab(t *testing.T) {
	dir := t.TempDir()
	img := make([]byte, 300<<10)
	binary.LittleEndian.PutUint32(img, 0x2020)
	binary.LittleEndian.PutUint32(img[8:], 0xA00)
	binary.LittleEndian.PutUint32(img[0x0C:], 0x350)
	binary.LittleEndian.PutUint32(img[0x10:], 0xB34)
	src := filepath.Join(dir, "Game (USA).cia")
	os.WriteFile(src, img, 0o644)

	u := &ui{cfg: &config.Config{}}
	sevenZip.ui = u
	defer func() { sevenZip.ui = nil }()
	it := &convItem{path: src}
	describeROM(it)
	if !it.ok || it.kind != z3ds.CIA {
		t.Fatalf("cia: %+v", it)
	}
	out := filepath.Join(dir, sevenZipConverter.outName(it))
	if filepath.Base(out) != "Game (USA).zcia" {
		t.Fatal(out)
	}
	if _, _, err := sevenZipConverter.run(context.Background(), u, it, out, true, func(bool, int64, int64) {}); err != nil {
		t.Fatal(err)
	}
	os.Remove(src)
	if z3dsJob.target(out) != src {
		t.Fatalf("target %s", z3dsJob.target(out))
	}
	if err := z3dsJob.write(context.Background(), out, src, nil); err != nil {
		t.Fatal(err)
	}
	if back, _ := os.ReadFile(src); !bytes.Equal(back, img) {
		t.Fatal("the decompressed CIA differs")
	}
}

// TestRename3DS: a 3DS image is named by its product code; of two
// revisions, the one the file's name starts with wins.
func TestRename3DS(t *testing.T) {
	dir := t.TempDir()
	img := fake3DS()
	copy(img[0x4150:], "CTR-P-AREE")
	list := &nointro.List{Games: []nointro.Game{
		{Name: "Super Mario 3D Land (USA) (En,Fr,Es)", Serial: "CTR-P-AREE"},
		{Name: "Super Mario 3D Land (USA) (En,Fr,Es) (Rev 1)", Serial: "CTR-P-AREE"},
		{Name: "Metroid - Samus Returns (USA) (En,Fr,Es)", Serial: "CTR-P-A9AE"},
	}}
	eshop := &nointro.List{Games: []nointro.Game{
		{Name: "Super Mario 3D Land (USA) (Legit CIA)", Serial: "CTR-P-AREE"},
		{Name: "10-in-1 - Arcade Collection (USA) (eShop)", Serial: "CTR-N-JAQE"},
	}}
	db := nointro.New(map[string]*nointro.List{"Nintendo 3DS": list, "Nintendo 3DS (Digital)": eshop})
	for _, c := range []struct{ file, want string }{
		{"Super Mario 3D Land (USA) (En,Fr,Es) (Rev 1)-decrypted.3ds", "Super Mario 3D Land (USA) (En,Fr,Es) (Rev 1)"},
		{"Super Mario 3D Land (USA) (En,Fr,Es)-decrypted.3ds", "Super Mario 3D Land (USA) (En,Fr,Es)"},
		{"sm3dl.3ds", ""}, // two revisions, nothing to choose by
	} {
		p := filepath.Join(dir, c.file)
		os.WriteFile(p, img, 0o644)
		m, skip := game3DS(db, p)
		if m.Name != c.want || (c.want == "") != (skip != nil) {
			t.Errorf("%s: %q, %v", c.file, m.Name, skip)
		}
	}
	// A game sold only on the eShop.
	copy(img[0x4150:], "CTR-N-JAQE")
	p := filepath.Join(dir, "arcade.cia")
	os.WriteFile(p, img, 0o644)
	if m, skip := game3DS(db, p); m.Name != "10-in-1 - Arcade Collection (USA) (eShop)" {
		t.Errorf("eShop: %q, %v", m.Name, skip)
	}
	// Through a .zcci.
	copy(img[0x4150:], "CTR-P-A9AE")
	src := filepath.Join(dir, "metroid.3ds")
	os.WriteFile(src, img, 0o644)
	out := filepath.Join(dir, "metroid.zcci")
	if _, _, err := writeZ3DS(context.Background(), src, z3ds.NCSD, out, func(bool, int64, int64) {}); err != nil {
		t.Fatal(err)
	}
	if m, skip := game3DS(db, out); m.Name != "Metroid - Samus Returns (USA) (En,Fr,Es)" {
		t.Errorf("zcci: %q, %v", m.Name, skip)
	}
	// Not in the lists, and no lists.
	copy(img[0x4150:], "CTR-P-ZZZZ")
	os.WriteFile(src, img, 0o644)
	if m, skip := game3DS(db, src); m.Name != "" || skip == nil || !strings.Contains(skip.String(), "CTR-P-ZZZZ") {
		t.Errorf("unknown: %q, %v", m.Name, skip)
	}
	if _, skip := game3DS(nil, src); skip == nil || !strings.Contains(skip.String(), "Nintendo 3DS") {
		t.Errorf("no lists: %v", skip)
	}
}
