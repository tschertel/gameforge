package main

import (
	"context"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"gameforge/internal/brand"
	"gameforge/internal/ctr"
	"gameforge/internal/i18n"
	"gameforge/internal/nointro"
	"gameforge/internal/z3ds"
)

// Nintendo 3DS images go to Z3DS (.zcci, .zcxi, .z3dsx, .zcia), which Azahar plays
// as they are, not to 7z or ZIP, which it cannot open.
var (
	plain3DSExts = []string{".3ds", ".cci", ".cxi", ".3dsx", ".cia"}
	z3dsExts     = []string{".zcci", ".zcxi", ".z3dsx", ".zcia"}
)

// is3DS tells whether a file of the ROMs tab is a Nintendo 3DS image,
// compressed or not.
func is3DS(path string) bool { return hasExt(path, plain3DSExts) || hasExt(path, z3dsExts) }

// describe3DS tells what a 3DS image is. A plain image can be compressed
// (it.kind is its type); a Z3DS file is listed for what it is (it.kind is
// "z3ds").
func describe3DS(it *convItem, size string) {
	it.platform = "Nintendo 3DS"
	f, err := os.Open(it.path)
	if err != nil {
		it.detail = lazyf("⚠ %v", err)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		it.detail = lazyf("⚠ %v", err)
		return
	}
	if hasExt(it.path, z3dsExts) {
		it.kind, it.infoOnly = "z3ds", true
		z, err := z3ds.NewReader(f, st.Size())
		if err != nil {
			it.detail = lazyf("%s · ⚠ %v", size, err)
			return
		}
		defer z.Close()
		h := z.Header()
		it.detail = with3DSGame(it, z, z.Size(), h.Type, msg("z3ds.row", size, humanSize(int64(h.Size))))
		return
	}
	img, ok := z3ds.Detect(f)
	if !ok {
		it.detail = msg("z3ds.not_3ds", size)
		return
	}
	it.kind, it.ok = img.Type, true
	detail := msg("sz.row", size)
	if img.Encrypted {
		detail = msg("z3ds.encrypted", size)
	}
	it.detail = with3DSGame(it, f, st.Size(), img.Type, detail)
}

// with3DSGame reads the code, title and icon of a 3DS image of type t: the
// icon goes next to the row, the code and title before detail.
func with3DSGame(it *convItem, r io.ReaderAt, size int64, t string, detail fmt.Stringer) fmt.Stringer {
	info, _ := ctr.Read(r, size, t)
	it.icon = info.Icon
	var game []string
	for _, s := range []string{info.Code, info.Title} {
		if s != "" {
			game = append(game, s)
		}
	}
	if len(game) == 0 {
		return detail
	}
	return lazyf("%s · %s", strings.Join(game, " · "), detail)
}

// z3dsName is the name of the Z3DS file of a 3DS image of type t.
func z3dsName(path, t string) string {
	return strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)) + z3ds.Ext(t)
}

// writeZ3DS compresses a 3DS image of type t to out and returns the size
// written and the image's CRC-32.
func writeZ3DS(ctx context.Context, path, t, out string, progress func(bool, int64, int64)) (int64, uint32, error) {
	src, err := os.Open(path)
	if err != nil {
		return 0, 0, err
	}
	defer src.Close()
	st, err := src.Stat()
	if err != nil {
		return 0, 0, err
	}
	dst, err := os.OpenFile(out, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return 0, 0, err
	}
	items := z3ds.DefaultItems(t, brand.Name+" "+appVersion, time.Now().UTC().Format("2006-01-02T15:04:05Z"))
	crc, err := z3ds.Compress(ctx, dst, src, st.Size(), t, items, func(done, total int64) { progress(false, done, total) })
	if err == nil {
		err = dst.Sync()
	}
	size, _ := dst.Seek(0, io.SeekCurrent)
	if cerr := dst.Close(); err == nil {
		err = cerr
	}
	return size, crc, err
}

// checkZ3DS decompresses a Z3DS file and compares the image's CRC-32 with
// want.
func checkZ3DS(ctx context.Context, path string, want uint32, progress func(bool, int64, int64)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	_, crc, err := z3ds.Decompress(ctx, io.Discard, f, func(done, total int64) { progress(true, done, total) })
	if err != nil {
		return err
	}
	if crc != want {
		return i18n.Errorf("err.written_differs")
	}
	return nil
}

// z3dsJob decompresses Z3DS files back to plain images (.3ds, .cxi, .3dsx, .cia),
// for emulators other than Azahar.
var z3dsJob = romJob{
	pick: func(path string) bool { return hasExt(path, z3dsExts) },
	target: func(path string) string {
		f, err := os.Open(path)
		if err != nil {
			return withExt(path, ".3ds")
		}
		defer f.Close()
		h, _ := z3ds.ReadHeader(f)
		return withExt(path, z3ds.PlainExt(h.Type))
	},
	write: func(ctx context.Context, src, dst string, progress func(done, total int64)) error {
		in, err := os.Open(src)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(dst, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			return err
		}
		ok := false
		defer func() {
			out.Close()
			if !ok {
				os.Remove(dst)
			}
		}()
		_, crc, err := z3ds.Decompress(ctx, out, in, progress)
		if err != nil {
			return err
		}
		if err := out.Sync(); err != nil {
			return err
		}
		// Read back what was written.
		if _, err := out.Seek(0, io.SeekStart); err != nil {
			return err
		}
		h := crc32.NewIEEE()
		if _, err := io.Copy(h, out); err != nil {
			return err
		}
		if h.Sum32() != crc {
			return i18n.Errorf("err.written_differs")
		}
		if err := out.Close(); err != nil {
			return err
		}
		ok = true
		return nil
	},
	empty: "z3ds.empty", confirm: "z3ds.confirm", detail: "z3ds.confirm.detail", done: "n64.converted", summary: "z3ds.summary",
}

// code3DS reads the product code of a 3DS image or Z3DS file.
func code3DS(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	var r io.ReaderAt = f
	size := st.Size()
	if hasExt(path, z3dsExts) {
		z, err := z3ds.NewReader(f, size)
		if err != nil {
			return "", err
		}
		defer z.Close()
		r, size = z, z.Size()
	}
	img, ok := z3ds.Detect(r)
	if !ok {
		return "", nil
	}
	info, err := ctr.Read(r, size, img.Type)
	return info.Code, err
}

// game3DS finds a 3DS image in the No-Intro lists by its product code.
// The lists hash encrypted, untrimmed dumps, so the CRC of a decrypted or
// trimmed one (or of a Z3DS file) would never match. A retail game is
// also in the eShop list, as "(Legit CIA)": the cartridge lists come
// first, the eShop one is for games sold only there. When a code still has
// several games (revisions), the one whose name the file's starts with
// wins: "Game (USA) (Rev 1)-decrypted.3ds" is Rev 1.
func game3DS(db *nointro.DB, path string) (nointro.Match, fmt.Stringer) {
	base := filepath.Base(path)
	code, err := code3DS(path)
	switch {
	case err != nil:
		return nointro.Match{}, i18n.M("drename.skip_error", base, err)
	case code == "":
		return nointro.Match{}, i18n.M("rrename.skip_nocode", base)
	}
	matches := db.BySerial(code)
	if len(matches) == 0 {
		if !db.Has(nointro.ThreeDS[0]) {
			return nointro.Match{}, i18n.M("rrename.skip_nodb", base, nointro.ThreeDS[0])
		}
		return nointro.Match{}, i18n.M("rrename.skip_code", base, code)
	}
	if cart := slices.DeleteFunc(slices.Clone(matches), func(m nointro.Match) bool {
		return m.System == nointro.ThreeDS[1]
	}); len(cart) > 0 {
		matches = cart
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	best := -1
	for i, m := range matches {
		if strings.HasPrefix(stem, fileSafe(m.Name)) && (best < 0 || len(m.Name) > len(matches[best].Name)) {
			best = i
		}
	}
	if best >= 0 {
		return matches[best], nil
	}
	var names []string
	for _, m := range matches {
		names = append(names, m.Name)
	}
	return nointro.Match{}, i18n.M("rrename.skip_ambiguous", base, strings.Join(names, " / "))
}
