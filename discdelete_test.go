package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"gameforge/internal/config"
	"gameforge/internal/i18n"
)

// TestDiscDelete checks that "delete the originals" in the Discs tab
// removes a CUE sheet with all its track files, and only after a
// conversion that worked.
func TestDiscDelete(t *testing.T) {
	i18n.Set("en")
	data := make([]byte, 50*2352)
	for s := 0; s < len(data); s += 2352 { // Mode 1 sectors
		copy(data[s:], []byte{0, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0})
		data[s+15] = 1
	}
	audio := make([]byte, 30*2352)
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "Game (Track 1).bin"), data, 0o644)
	os.WriteFile(filepath.Join(dir, "Game (Track 2).bin"), audio, 0o644)
	cue := filepath.Join(dir, "Game.cue")
	os.WriteFile(cue, []byte("FILE \"Game (Track 1).bin\" BINARY\n  TRACK 01 MODE1/2352\n    INDEX 01 00:00:00\n"+
		"FILE \"Game (Track 2).bin\" BINARY\n  TRACK 02 AUDIO\n    INDEX 00 00:00:00\n    INDEX 01 00:02:00\n"), 0o644)

	u := &ui{cfg: &config.Config{DiscDelete: true}}
	var removed []string
	removeFile = func(p string) error { removed = append(removed, filepath.Base(p)); return nil }
	defer func() { removeFile = removeOriginal }()

	it := &convItem{path: cue}
	describeDisc(it)
	if !it.ok {
		t.Fatalf("CUE not convertible: %v", it.detail)
	}
	// A conversion that fails removes nothing.
	bad := filepath.Join(dir, "missing", "Game.chd")
	if _, _, err := chdConverter.run(context.Background(), u, it, bad, false, func(bool, int64, int64) {}); err == nil || len(removed) > 0 {
		t.Fatalf("failed conversion: err %v, removed %v", err, removed)
	}
	out := filepath.Join(dir, chdConverter.outName(it))
	if _, _, err := chdConverter.run(context.Background(), u, it, out, false, func(bool, int64, int64) {}); err != nil {
		t.Fatal(err)
	}
	slices.Sort(removed)
	if want := []string{"Game (Track 1).bin", "Game (Track 2).bin", "Game.cue"}; !slices.Equal(removed, want) {
		t.Errorf("removed %v, want %v", removed, want)
	}
}
