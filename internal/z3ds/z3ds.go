// Package z3ds reads and writes Z3DS files (.zcci, .zcxi, .z3dsx, .zcia), the
// compressed Nintendo 3DS images the Azahar emulator plays directly.
//
// A Z3DS file is a 32-byte header, optional metadata, then the image as a
// Zstandard "seekable" stream: the image cut into blocks compressed one by
// one, and a table of their sizes at the end of the file, so that an
// emulator reads any part without decompressing the rest. Every number is
// little-endian.
//
//	0x00  "Z3DS"
//	0x04  the image's own type: "NCSD", "NCCH", "3DSX" or "CIA\0"
//	0x08  version (1), reserved byte
//	0x0A  header size (0x20)
//	0x0C  metadata size, a multiple of 16
//	0x10  size of the Zstandard stream, seek table included
//	0x18  size of the image
//
// The metadata is a version byte (1) and items: type (1 = binary, 0 = end),
// name length, data length (16 bits), name, data.
package z3ds

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"strconv"

	"github.com/klauspost/compress/zstd"
)

// The image types.
const (
	NCSD = "NCSD" // a cartridge image: .3ds, .cci
	NCCH = "NCCH" // a single content: .cxi
	DSX  = "3DSX" // a homebrew program: .3dsx
	CIA  = "CIA"  // an installable title: .cia (written "CIA\0")
)

// FrameSize is how much of the image each block holds, as Azahar writes
// cartridge images; CIAFrameSize for CIA files, which are installed, not
// read here and there.
const (
	FrameSize    = 256 << 10
	CIAFrameSize = 32 << 20
)

// frameSize is the block size Azahar uses for an image of type t.
func frameSize(t string) int {
	if t == CIA {
		return CIAFrameSize
	}
	return FrameSize
}

const (
	headerSize    = 0x20
	version       = 1
	skippableID   = 0x184D2A5E // a Zstandard frame decoders skip
	seekableMagic = 0x8F92EAB1
	footerSize    = 9
	maxFrames     = 1 << 27 // the limit of the reference decoder
)

var magic = [4]byte{'Z', '3', 'D', 'S'}

// ErrNotZ3DS is returned for a file that is not a Z3DS file.
var ErrNotZ3DS = errors.New("not a Z3DS file")

// Image is what Detect found in a 3DS image.
type Image struct {
	Type      string // NCSD, NCCH or DSX
	Encrypted bool   // the content is encrypted (an NCSD's first partition, or the NCCH; not told for CIA)
}

// Detect tells what kind of 3DS image r holds, from its header; ok is
// false for anything else.
func Detect(r io.ReaderAt) (img Image, ok bool) {
	var head [0x200]byte
	n, _ := r.ReadAt(head[:], 0)
	if n >= 4 && string(head[:4]) == DSX {
		return Image{Type: DSX}, true
	}
	if n >= 0x20 && isCIA(head[:0x20]) {
		return Image{Type: CIA}, true
	}
	if n < 0x190 {
		return img, false
	}
	switch string(head[0x100:0x104]) {
	case NCCH:
		return Image{Type: NCCH, Encrypted: encrypted(head[:n])}, true
	case NCSD:
		// The first partition, the game itself, says whether it is
		// encrypted. Offsets count media units of 0x200 << flags[6].
		img = Image{Type: NCSD}
		unit := int64(0x200) << min(head[0x188+6], 20)
		off := int64(binary.LittleEndian.Uint32(head[0x120:])) * unit
		var part [0x190]byte
		if off > 0 {
			if m, _ := r.ReadAt(part[:], off); m == len(part) && string(part[0x100:0x104]) == NCCH {
				img.Encrypted = encrypted(part[:])
			}
		}
		return img, true
	}
	return img, false
}

// isCIA tells a CIA header, which has no magic: its own size (0x2020),
// type 0, a certificate chain of 0xA00 bytes, and a ticket and a title
// metadata of sensible sizes.
func isCIA(h []byte) bool {
	le := binary.LittleEndian
	ticket, tmd := le.Uint32(h[0x0C:]), le.Uint32(h[0x10:])
	return le.Uint32(h) == 0x2020 && le.Uint16(h[4:]) == 0 && le.Uint32(h[8:]) == 0xA00 &&
		ticket > 0 && ticket < 1<<20 && tmd > 0 && tmd < 1<<20 && le.Uint32(h[0x14:]) < 1<<20
}

// encrypted reads the NoCrypto flag of an NCCH header (bit 2 of flags[7]).
func encrypted(ncch []byte) bool { return ncch[0x188+7]&0x04 == 0 }

// Ext is the extension of a Z3DS file holding an image of type t.
func Ext(t string) string {
	switch t {
	case NCSD:
		return ".zcci"
	case NCCH:
		return ".zcxi"
	case DSX:
		return ".z3dsx"
	case CIA:
		return ".zcia"
	}
	return ".z3ds"
}

// PlainExt is the extension an image of type t gets back when it is
// decompressed: .3ds for cartridges, the name most dumps have.
func PlainExt(t string) string {
	switch t {
	case NCSD:
		return ".3ds"
	case NCCH:
		return ".cxi"
	case DSX:
		return ".3dsx"
	case CIA:
		return ".cia"
	}
	return ".bin"
}

// Header is the start of a Z3DS file.
type Header struct {
	Type         string // the image's type, as written (NCSD, NCCH, 3DSX…)
	MetadataSize uint32
	Compressed   uint64 // the Zstandard stream, seek table included
	Size         uint64 // the image
}

// Item is a metadata entry.
type Item struct {
	Name string
	Data []byte
}

// ReadHeader reads and checks a Z3DS file's header.
func ReadHeader(r io.ReaderAt) (Header, error) {
	var b [headerSize]byte
	if _, err := r.ReadAt(b[:], 0); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return Header{}, ErrNotZ3DS
		}
		return Header{}, err
	}
	if [4]byte(b[:4]) != magic {
		return Header{}, ErrNotZ3DS
	}
	if b[8] != version {
		return Header{}, fmt.Errorf("Z3DS version %d is not supported", b[8])
	}
	if hs := binary.LittleEndian.Uint16(b[0x0A:]); hs != headerSize {
		return Header{}, fmt.Errorf("Z3DS header of %d bytes is not supported", hs)
	}
	t := string(bytes.TrimRight(b[4:8], "\x00"))
	return Header{
		Type:         t,
		MetadataSize: binary.LittleEndian.Uint32(b[0x0C:]),
		Compressed:   binary.LittleEndian.Uint64(b[0x10:]),
		Size:         binary.LittleEndian.Uint64(b[0x18:]),
	}, nil
}

// metadata encodes the items, padded with zeros to a multiple of 16.
func metadata(items []Item) []byte {
	if len(items) == 0 {
		return nil
	}
	b := []byte{1}
	for _, it := range items {
		name, data := it.Name[:min(len(it.Name), 0xFF)], it.Data[:min(len(it.Data), 0xFFFF)]
		b = append(b, 1, byte(len(name)))
		b = binary.LittleEndian.AppendUint16(b, uint16(len(data)))
		b = append(b, name...)
		b = append(b, data...)
	}
	b = append(b, 0, 0, 0, 0) // end
	return append(b, make([]byte, (16-len(b)%16)%16)...)
}

// DefaultItems are the metadata Azahar writes for an image of type t: the
// program that compressed it, when (UTC, as in 2026-12-15T10:00:00Z) and
// the block size. (Azahar also stores the title's ID and icon, but reads
// them from the image itself.)
func DefaultItems(t, compressor, date string) []Item {
	return []Item{
		{"compressor", []byte(compressor)},
		{"date", []byte(date)},
		{"maxframesize", []byte(strconv.Itoa(frameSize(t)))},
	}
}

// Compress writes the Z3DS form of size bytes read from src to dst, which
// must be empty, and returns the CRC-32 of what it read. progress, if set,
// gets the bytes read so far.
func Compress(ctx context.Context, dst io.WriteSeeker, src io.Reader, size int64, imageType string,
	items []Item, progress func(done, total int64)) (uint32, error) {
	enc, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedDefault), zstd.WithEncoderConcurrency(1))
	if err != nil {
		return 0, err
	}
	defer enc.Close()
	meta := metadata(items)
	var head [headerSize]byte
	if _, err := dst.Write(head[:]); err != nil { // written again at the end
		return 0, err
	}
	if _, err := dst.Write(meta); err != nil {
		return 0, err
	}
	crc := crc32.NewIEEE()
	buf := make([]byte, frameSize(imageType))
	var out []byte
	var table []byte // compressed and decompressed size of each frame
	var read, written int64
	for {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		n, err := io.ReadFull(src, buf)
		if n > 0 {
			crc.Write(buf[:n])
			out = enc.EncodeAll(buf[:n], out[:0])
			if _, err := dst.Write(out); err != nil {
				return 0, err
			}
			table = binary.LittleEndian.AppendUint32(table, uint32(len(out)))
			table = binary.LittleEndian.AppendUint32(table, uint32(n))
			read += int64(n)
			written += int64(len(out))
			if progress != nil {
				progress(read, size)
			}
		}
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			break
		}
		if err != nil {
			return 0, err
		}
	}
	if read != size {
		return 0, fmt.Errorf("read %d bytes instead of %d", read, size)
	}
	frames := len(table) / 8
	if frames > maxFrames {
		return 0, errors.New("the image is too big for a Z3DS file")
	}
	// The seek table: a skippable frame holding the sizes and a footer.
	seek := binary.LittleEndian.AppendUint32(nil, skippableID)
	seek = binary.LittleEndian.AppendUint32(seek, uint32(len(table)+footerSize))
	seek = append(seek, table...)
	seek = binary.LittleEndian.AppendUint32(seek, uint32(frames))
	seek = append(seek, 0) // no checksums in the table
	seek = binary.LittleEndian.AppendUint32(seek, seekableMagic)
	if _, err := dst.Write(seek); err != nil {
		return 0, err
	}
	written += int64(len(seek))

	copy(head[:], magic[:])
	copy(head[4:8], imageType)
	head[8] = version
	binary.LittleEndian.PutUint16(head[0x0A:], headerSize)
	binary.LittleEndian.PutUint32(head[0x0C:], uint32(len(meta)))
	binary.LittleEndian.PutUint64(head[0x10:], uint64(written))
	binary.LittleEndian.PutUint64(head[0x18:], uint64(read))
	if _, err := dst.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	if _, err := dst.Write(head[:]); err != nil {
		return 0, err
	}
	_, err = dst.Seek(0, io.SeekEnd)
	return crc.Sum32(), err
}

// frame is a block of the stream: where it starts in the file and its sizes.
type frame struct {
	off          int64
	csize, dsize uint32
}

// frames reads the seek table at the end of a Z3DS file of fileSize bytes.
func frames(r io.ReaderAt, h Header, fileSize int64) ([]frame, error) {
	start := int64(headerSize) + int64(h.MetadataSize)
	if start+int64(h.Compressed) != fileSize {
		return nil, fmt.Errorf("the file has %d bytes instead of %d", fileSize, start+int64(h.Compressed))
	}
	var foot [footerSize]byte
	if fileSize < start+8+footerSize {
		return nil, errors.New("no seek table")
	}
	if _, err := r.ReadAt(foot[:], fileSize-footerSize); err != nil {
		return nil, err
	}
	if binary.LittleEndian.Uint32(foot[5:]) != seekableMagic {
		return nil, errors.New("no seek table")
	}
	n := int64(binary.LittleEndian.Uint32(foot[:4]))
	entry := int64(8)
	if foot[4]&0x80 != 0 {
		entry = 12 // with checksums
	}
	if foot[4]&0x7C != 0 || n > maxFrames {
		return nil, errors.New("damaged seek table")
	}
	tableStart := fileSize - footerSize - n*entry
	if tableStart-8 < start {
		return nil, errors.New("damaged seek table")
	}
	var skip [8]byte
	if _, err := r.ReadAt(skip[:], tableStart-8); err != nil {
		return nil, err
	}
	if binary.LittleEndian.Uint32(skip[:])&0xFFFFFFF0 != skippableID&0xFFFFFFF0 ||
		int64(binary.LittleEndian.Uint32(skip[4:])) != n*entry+footerSize {
		return nil, errors.New("damaged seek table")
	}
	table := make([]byte, n*entry)
	if _, err := r.ReadAt(table, tableStart); err != nil {
		return nil, err
	}
	fs := make([]frame, n)
	off, total := start, uint64(0)
	for i := range fs {
		e := table[int64(i)*entry:]
		fs[i] = frame{off, binary.LittleEndian.Uint32(e), binary.LittleEndian.Uint32(e[4:])}
		off += int64(fs[i].csize)
		total += uint64(fs[i].dsize)
	}
	if off != tableStart-8 || total != h.Size {
		return nil, errors.New("the seek table does not match the file")
	}
	return fs, nil
}

// Decompress writes the image held in the Z3DS file f to dst and returns
// its header and the image's CRC-32. progress, if set, gets the bytes of
// the image written so far.
func Decompress(ctx context.Context, dst io.Writer, f *os.File, progress func(done, total int64)) (Header, uint32, error) {
	h, err := ReadHeader(f)
	if err != nil {
		return h, 0, err
	}
	st, err := f.Stat()
	if err != nil {
		return h, 0, err
	}
	fs, err := frames(f, h, st.Size())
	if err != nil {
		return h, 0, err
	}
	dec, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(1<<31))
	if err != nil {
		return h, 0, err
	}
	defer dec.Close()
	crc := crc32.NewIEEE()
	var in, out []byte
	var done int64
	for _, fr := range fs {
		if err := ctx.Err(); err != nil {
			return h, 0, err
		}
		if cap(in) < int(fr.csize) {
			in = make([]byte, fr.csize)
		}
		in = in[:fr.csize]
		if _, err := f.ReadAt(in, fr.off); err != nil {
			return h, 0, err
		}
		out, err = dec.DecodeAll(in, out[:0])
		if err != nil {
			return h, 0, fmt.Errorf("block at %d: %w", fr.off, err)
		}
		if len(out) != int(fr.dsize) {
			return h, 0, fmt.Errorf("block at %d: %d bytes instead of %d", fr.off, len(out), fr.dsize)
		}
		crc.Write(out)
		if _, err := dst.Write(out); err != nil {
			return h, 0, err
		}
		done += int64(len(out))
		if progress != nil {
			progress(done, int64(h.Size))
		}
	}
	return h, crc.Sum32(), nil
}

// Metadata reads the metadata items of a Z3DS file.
func Metadata(r io.ReaderAt) ([]Item, error) {
	h, err := ReadHeader(r)
	if err != nil || h.MetadataSize == 0 {
		return nil, err
	}
	b := make([]byte, min(h.MetadataSize, 1<<20))
	if _, err := r.ReadAt(b, headerSize); err != nil {
		return nil, err
	}
	if b[0] != 1 {
		return nil, nil
	}
	var items []Item
	for p := 1; p+4 <= len(b) && b[p] != 0; {
		nl, dl := int(b[p+1]), int(binary.LittleEndian.Uint16(b[p+2:]))
		p += 4
		if p+nl+dl > len(b) {
			return items, errors.New("damaged metadata")
		}
		if b[p-4] == 1 {
			items = append(items, Item{string(b[p : p+nl]), bytes.Clone(b[p+nl : p+nl+dl])})
		}
		p += nl + dl
	}
	return items, nil
}

// Reader reads the image held in a Z3DS file at any offset, decompressing
// only the blocks it needs. It keeps the last block it decompressed, so
// that small reads near each other decompress it once. It is not safe for
// use by several goroutines.
type Reader struct {
	r      io.ReaderAt
	h      Header
	frames []frame
	starts []int64 // where each block starts in the image
	dec    *zstd.Decoder
	cur    int // the block in buf, -1 if none
	buf    []byte
}

// NewReader opens the Z3DS file r of size bytes. Close releases it.
func NewReader(r io.ReaderAt, size int64) (*Reader, error) {
	h, err := ReadHeader(r)
	if err != nil {
		return nil, err
	}
	fs, err := frames(r, h, size)
	if err != nil {
		return nil, err
	}
	dec, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(1<<31))
	if err != nil {
		return nil, err
	}
	starts := make([]int64, len(fs))
	var at int64
	for i, f := range fs {
		starts[i] = at
		at += int64(f.dsize)
	}
	return &Reader{r: r, h: h, frames: fs, starts: starts, dec: dec, cur: -1}, nil
}

// Header is the file's header.
func (z *Reader) Header() Header { return z.h }

// Size is the size of the image.
func (z *Reader) Size() int64 { return int64(z.h.Size) }

// Close releases the decoder.
func (z *Reader) Close() { z.dec.Close() }

// ReadAt reads the image at off.
func (z *Reader) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("negative offset")
	}
	n := 0
	for n < len(p) {
		at := off + int64(n)
		if at >= z.Size() {
			return n, io.EOF
		}
		// The last block starting at or before at.
		lo, hi := 0, len(z.starts)
		for hi-lo > 1 {
			if mid := (lo + hi) / 2; z.starts[mid] <= at {
				lo = mid
			} else {
				hi = mid
			}
		}
		if z.cur != lo {
			f := z.frames[lo]
			in := make([]byte, f.csize)
			if _, err := z.r.ReadAt(in, f.off); err != nil {
				return n, err
			}
			out, err := z.dec.DecodeAll(in, z.buf[:0])
			if err != nil {
				z.cur = -1
				return n, err
			}
			if len(out) != int(f.dsize) {
				z.cur = -1
				return n, fmt.Errorf("block at %d: %d bytes instead of %d", f.off, len(out), f.dsize)
			}
			z.buf, z.cur = out, lo
		}
		n += copy(p[n:], z.buf[at-z.starts[lo]:])
	}
	return n, nil
}
