package z3ds

import (
	"bytes"
	"context"
	"encoding/binary"
	"hash/crc32"
	"io"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// fakeCart is a small NCSD image: a header whose first partition is an
// NCCH at 0x4000, with the NoCrypto flag set or not, then mixed data.
func fakeCart(size int, decrypted bool) []byte {
	img := make([]byte, size)
	copy(img[0x100:], NCSD)
	binary.LittleEndian.PutUint32(img[0x120:], 0x4000/0x200)
	copy(img[0x4100:], NCCH)
	if decrypted {
		img[0x4188+7] = 0x04
	}
	r := rand.New(rand.NewPCG(1, 2))
	data := img[0x5000:]
	n := len(data)
	for i := range data[:n/2] {
		data[i] = byte(r.IntN(4)) // compressible
	}
	for i := n / 2; i < n*3/4; i++ {
		data[i] = byte(r.Uint32()) // not compressible
	}
	for i := n * 3 / 4; i < n; i++ {
		data[i] = 0xFF // padding, as in untrimmed dumps
	}
	return img
}

// fakeCIA is a CIA header (0x2020 bytes, certificates of 0xA00, a ticket
// and a title metadata) followed by data.
func fakeCIA(size int) []byte {
	img := make([]byte, size)
	le := binary.LittleEndian
	le.PutUint32(img, 0x2020)
	le.PutUint32(img[8:], 0xA00)
	le.PutUint32(img[0x0C:], 0x350)
	le.PutUint32(img[0x10:], 0xB34)
	le.PutUint64(img[0x18:], uint64(size-0x4000))
	for i := 0x4000; i < size; i++ {
		img[i] = byte(i >> 12)
	}
	return img
}

func compress(t *testing.T, img []byte, imageType string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "game"+Ext(imageType))
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	crc, err := Compress(context.Background(), f, bytes.NewReader(img), int64(len(img)), imageType,
		DefaultItems(imageType, "test", "2026-12-15T10:00:00Z"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if crc != crc32.ChecksumIEEE(img) {
		t.Fatal("wrong CRC of the input")
	}
	return p
}

func TestRoundTrip(t *testing.T) {
	// Sizes: empty, less than one block, exactly blocks, blocks and a bit.
	for _, size := range []int{0, 0x8000, 3 * FrameSize, 5*FrameSize + 1234} {
		var img []byte
		if size >= 0x5000 {
			img = fakeCart(size, true)
		}
		p := compress(t, img, NCSD)
		f, err := os.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		h, crc, err := Decompress(context.Background(), &out, f, nil)
		f.Close()
		if err != nil {
			t.Fatalf("%d bytes: %v", size, err)
		}
		if h.Type != NCSD || h.Size != uint64(size) || !bytes.Equal(out.Bytes(), img) || crc != crc32.ChecksumIEEE(img) {
			t.Fatalf("%d bytes: image differs (%+v)", size, h)
		}
	}
}

// TestCIA: a CIA is written with 32 MiB blocks, as Azahar does, and its
// type as "CIA\0".
func TestCIA(t *testing.T) {
	img := fakeCIA(CIAFrameSize + 5000)
	p := compress(t, img, CIA)
	if filepath.Ext(p) != ".zcia" {
		t.Fatal(p)
	}
	b, _ := os.ReadFile(p)
	if string(b[4:8]) != "CIA\x00" {
		t.Fatalf("type % x", b[4:8])
	}
	f, _ := os.Open(p)
	defer f.Close()
	h, err := ReadHeader(f)
	if err != nil || h.Type != CIA || PlainExt(h.Type) != ".cia" {
		t.Fatalf("%+v %v", h, err)
	}
	fs, err := frames(f, h, int64(len(b)))
	if err != nil || len(fs) != 2 || fs[0].dsize != CIAFrameSize || fs[1].dsize != 5000 {
		t.Fatalf("frames %+v, %v", fs, err)
	}
	items, _ := Metadata(f)
	if string(items[2].Data) != "33554432" {
		t.Errorf("maxframesize %s", items[2].Data)
	}
	var out bytes.Buffer
	if _, _, err := Decompress(context.Background(), &out, f, nil); err != nil || !bytes.Equal(out.Bytes(), img) {
		t.Fatalf("round trip: %v", err)
	}
}

func TestLayout(t *testing.T) {
	img := fakeCart(4*FrameSize, true)
	p := compress(t, img, NCSD)
	b, _ := os.ReadFile(p)
	if string(b[:4]) != "Z3DS" || string(b[4:8]) != "NCSD" || b[8] != 1 || binary.LittleEndian.Uint16(b[0x0A:]) != 0x20 {
		t.Fatalf("header % x", b[:0x20])
	}
	meta := binary.LittleEndian.Uint32(b[0x0C:])
	if meta%16 != 0 || 0x20+int(meta)+int(binary.LittleEndian.Uint64(b[0x10:])) != len(b) {
		t.Fatal("sizes in the header do not add up")
	}
	if len(b) >= len(img)/2 {
		t.Errorf("%d bytes from %d: not compressed", len(b), len(img))
	}
	f, _ := os.Open(p)
	defer f.Close()
	items, err := Metadata(f)
	if err != nil || len(items) != 3 || items[0].Name != "compressor" || string(items[2].Data) != "262144" {
		t.Fatalf("metadata %+v, %v", items, err)
	}
	// One block per 256 KiB.
	h, _ := ReadHeader(f)
	fs, err := frames(f, h, int64(len(b)))
	if err != nil || len(fs) != 4 || fs[0].dsize != FrameSize {
		t.Fatalf("frames %+v, %v", fs, err)
	}
}

// TestZstdTool: the stream after the header and metadata is plain
// Zstandard (blocks, then a frame decoders skip), so the zstd tool, an
// independent decoder, gets the image back.
func TestZstdTool(t *testing.T) {
	tool, err := exec.LookPath("zstd")
	if err != nil {
		t.Skip("zstd is not installed")
	}
	img := fakeCart(3*FrameSize+77, true)
	p := compress(t, img, NCSD)
	b, _ := os.ReadFile(p)
	stream := filepath.Join(t.TempDir(), "stream.zst")
	os.WriteFile(stream, b[0x20+binary.LittleEndian.Uint32(b[0x0C:]):], 0o644)
	out, err := exec.Command(tool, "-d", "-c", "-q", stream).Output()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out, img) {
		t.Fatal("zstd decoded something else")
	}
}

func TestDamaged(t *testing.T) {
	img := fakeCart(2*FrameSize, true)
	p := compress(t, img, NCSD)
	b, _ := os.ReadFile(p)
	for name, change := range map[string]func([]byte) []byte{
		"cut":       func(b []byte) []byte { return b[:len(b)-100] },
		"block":     func(b []byte) []byte { b[0x80] ^= 0xFF; return b },
		"table":     func(b []byte) []byte { b[len(b)-12] ^= 0x01; return b },
		"magic":     func(b []byte) []byte { b[0] = 'X'; return b },
		"extra end": func(b []byte) []byte { return append(b, 0) },
	} {
		q := filepath.Join(t.TempDir(), "bad.zcci")
		os.WriteFile(q, change(bytes.Clone(b)), 0o644)
		f, _ := os.Open(q)
		var out bytes.Buffer
		_, crc, err := Decompress(context.Background(), &out, f, nil)
		f.Close()
		if err == nil && crc == crc32.ChecksumIEEE(img) {
			t.Errorf("%s: damage not found", name)
		}
	}
}

func TestDetect(t *testing.T) {
	for _, c := range []struct {
		img       []byte
		ok        bool
		typ       string
		encrypted bool
	}{
		{fakeCart(0x8000, true), true, NCSD, false},
		{fakeCart(0x8000, false), true, NCSD, true},
		{append([]byte("3DSX"), make([]byte, 60)...), true, DSX, false},
		{fakeCIA(0x5000), true, CIA, false},
		{make([]byte, 0x400), false, "", false},
		{[]byte("short"), false, "", false},
	} {
		img, ok := Detect(bytes.NewReader(c.img))
		if ok != c.ok || img.Type != c.typ || img.Encrypted != c.encrypted {
			t.Errorf("got %+v %v, want %s %v %v", img, ok, c.typ, c.encrypted, c.ok)
		}
	}
	// A loose NCCH.
	ncch := make([]byte, 0x400)
	copy(ncch[0x100:], NCCH)
	ncch[0x188+7] = 0x04
	if img, ok := Detect(bytes.NewReader(ncch)); !ok || img.Type != NCCH || img.Encrypted {
		t.Errorf("NCCH: %+v %v", img, ok)
	}
}

func TestReader(t *testing.T) {
	img := fakeCart(5*FrameSize+999, true)
	p := compress(t, img, NCSD)
	f, _ := os.Open(p)
	defer f.Close()
	st, _ := f.Stat()
	z, err := NewReader(f, st.Size())
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	r := rand.New(rand.NewPCG(5, 6))
	for range 200 {
		off := r.IntN(len(img))
		n := r.IntN(3 * FrameSize)
		buf := make([]byte, n)
		got, err := z.ReadAt(buf, int64(off))
		want := min(n, len(img)-off)
		if got != want || !bytes.Equal(buf[:got], img[off:off+got]) {
			t.Fatalf("ReadAt(%d, %d) = %d, %v", n, off, got, err)
		}
		if want < n && err != io.EOF {
			t.Fatalf("no EOF at the end: %v", err)
		}
	}
	if img, ok := Detect(z); !ok || img.Type != NCSD {
		t.Errorf("Detect through the reader: %+v", img)
	}
}
