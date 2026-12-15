// Package ctr reads what a Nintendo 3DS image tells about its game: the
// product code from the header, and the title and icon from the SMDH,
// which is in a different place in each kind of file:
//
//   - a cartridge image (NCSD) or a content (NCCH): the file "icon" in the
//     ExeFS of the content (an NCSD's first partition), readable only when
//     the content is not encrypted;
//   - a CIA: its meta section, after the contents, which is never
//     encrypted; without one, the first content's ExeFS, as above;
//   - a 3DSX: the extended header tells where the SMDH is.
//
// Every number is little-endian; NCSD and NCCH offsets count media units
// of 0x200 << flags[6].
package ctr

import (
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"unicode/utf16"

	"gameforge/internal/gameart"
	"gameforge/internal/z3ds"
)

// Info is what Read found.
type Info struct {
	Code  string // product code, e.g. CTR-P-AREE; "" for a 3DSX
	Title string // the English title (another language if there is none)
	Icon  []byte // PNG, nil if none could be read
}

// languages is the order in which titles are tried: English first, then
// the others in the SMDH's order (Japanese, French, German, Italian…).
var languages = []int{1, 0, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11}

// Read reads the code, title and icon of a 3DS image of type t (a
// z3ds type) from r, which holds size bytes.
func Read(r io.ReaderAt, size int64, t string) (Info, error) {
	switch t {
	case z3ds.NCSD:
		off, err := firstPartition(r)
		if err != nil {
			return Info{}, err
		}
		return readNCCH(r, off)
	case z3ds.NCCH:
		return readNCCH(r, 0)
	case z3ds.CIA:
		return readCIA(r, size)
	case z3ds.DSX:
		return read3DSX(r)
	}
	return Info{}, errors.New("not a 3DS image")
}

func readAt(r io.ReaderAt, n int, off int64) ([]byte, error) {
	b := make([]byte, n)
	if got, err := r.ReadAt(b, off); got < n {
		if err == nil || errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return nil, err
	}
	return b, nil
}

// firstPartition is where an NCSD's first partition, the game, starts.
func firstPartition(r io.ReaderAt) (int64, error) {
	h, err := readAt(r, 0x190, 0)
	if err != nil {
		return 0, err
	}
	unit := int64(0x200) << min(h[0x188+6], 20)
	return int64(binary.LittleEndian.Uint32(h[0x120:])) * unit, nil
}

// readNCCH reads the NCCH content that starts at base.
func readNCCH(r io.ReaderAt, base int64) (Info, error) {
	h, err := readAt(r, 0x200, base)
	if err != nil {
		return Info{}, err
	}
	if string(h[0x100:0x104]) != "NCCH" {
		return Info{}, errors.New("no NCCH header")
	}
	info := Info{Code: ascii(h[0x150:0x160])}
	if h[0x188+7]&0x04 == 0 {
		return info, nil // encrypted: the ExeFS cannot be read
	}
	unit := int64(0x200) << min(h[0x188+6], 20)
	exefs := base + int64(binary.LittleEndian.Uint32(h[0x1A0:]))*unit
	if exefs == base {
		return info, nil // no ExeFS
	}
	eh, err := readAt(r, 0x200, exefs)
	if err != nil {
		return info, nil
	}
	// Ten entries of 16 bytes: name, offset after the header, size.
	for i := range 10 {
		e := eh[i*16:]
		if strings.TrimRight(string(e[:8]), "\x00") != "icon" {
			continue
		}
		off, n := binary.LittleEndian.Uint32(e[8:]), binary.LittleEndian.Uint32(e[12:])
		if n < gameart.SMDHSize {
			break
		}
		if smdh, err := readAt(r, gameart.SMDHSize, exefs+0x200+int64(off)); err == nil {
			info.fromSMDH(smdh)
		}
		break
	}
	return info, nil
}

// readCIA reads a CIA: sections of the sizes its header gives, each
// starting on a multiple of 64 bytes (header, certificates, ticket, title
// metadata, contents, meta). The meta holds the SMDH at 0x400.
func readCIA(r io.ReaderAt, size int64) (Info, error) {
	h, err := readAt(r, 0x20, 0)
	if err != nil {
		return Info{}, err
	}
	le := binary.LittleEndian
	align := func(n int64) int64 { return (n + 63) &^ 63 }
	at := align(int64(le.Uint32(h)))
	at += align(int64(le.Uint32(h[8:])))    // certificates
	at += align(int64(le.Uint32(h[0x0C:]))) // ticket
	at += align(int64(le.Uint32(h[0x10:]))) // title metadata
	content := at                           // the first content starts here
	at += align(int64(le.Uint64(h[0x18:]))) // contents
	var info Info
	if c, err := readNCCH(r, content); err == nil {
		info = c // a CIA whose contents are encrypted gives nothing here
	}
	if meta := int64(le.Uint32(h[0x14:])); meta >= 0x400+gameart.SMDHSize && at+meta <= size {
		if smdh, err := readAt(r, gameart.SMDHSize, at+0x400); err == nil {
			info.fromSMDH(smdh)
		}
	}
	return info, nil
}

// read3DSX reads a homebrew program: after its 0x20-byte header, a longer
// header holds the SMDH's offset and size.
func read3DSX(r io.ReaderAt) (Info, error) {
	h, err := readAt(r, 0x2C, 0)
	if err != nil || binary.LittleEndian.Uint16(h[4:]) <= 0x20 {
		return Info{}, nil
	}
	off, n := binary.LittleEndian.Uint32(h[0x20:]), binary.LittleEndian.Uint32(h[0x24:])
	var info Info
	if n >= gameart.SMDHSize {
		if smdh, err := readAt(r, gameart.SMDHSize, int64(off)); err == nil {
			info.fromSMDH(smdh)
		}
	}
	return info, nil
}

// fromSMDH takes the title and the icon from an SMDH.
func (info *Info) fromSMDH(b []byte) {
	if len(b) < gameart.SMDHSize || string(b[:4]) != "SMDH" {
		return
	}
	for _, lang := range languages {
		t := b[8+lang*0x200:]
		// The long title, its lines joined by " - " as for the DS; the short
		// one, which some games abbreviate ("SM: EOT"), if it is empty.
		title := lines(utf16le(t[0x80:0x180]), " - ")
		if title == "" {
			title = lines(utf16le(t[:0x80]), " ")
		}
		if title != "" {
			info.Title = title
			break
		}
	}
	info.Icon, _ = gameart.SMDH(b)
}

// lines joins the non-empty lines of s with sep, each with its spaces
// tidied.
func lines(s, sep string) string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.Join(strings.Fields(l), " "); l != "" {
			out = append(out, l)
		}
	}
	return strings.Join(out, sep)
}

// utf16le decodes a zero-ended UTF-16LE string.
func utf16le(b []byte) string {
	u := make([]uint16, 0, len(b)/2)
	for i := 0; i+1 < len(b); i += 2 {
		c := binary.LittleEndian.Uint16(b[i:])
		if c == 0 {
			break
		}
		u = append(u, c)
	}
	return strings.TrimSpace(string(utf16.Decode(u)))
}

// ascii is a zero-padded ASCII field, without what is not printable.
func ascii(b []byte) string {
	var s strings.Builder
	for _, c := range b {
		if c == 0 {
			break
		}
		if c >= 0x20 && c < 0x7F {
			s.WriteByte(c)
		}
	}
	return strings.TrimSpace(s.String())
}
