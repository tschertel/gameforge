package main

import (
	"testing"

	"gameforge/internal/merge"
)

// TestMergeLabel checks that the Switch tab's run button says what it does.
func TestMergeLabel(t *testing.T) {
	g1, g2 := &merge.Game{}, &merge.Game{}
	nsp, nsz, upd := &merge.NSP{Path: "a.nsp"}, &merge.NSP{Path: "b.NSZ"}, &merge.NSP{Path: "a-upd.nsp"}
	for _, c := range []struct {
		sel      map[*merge.Game][]*merge.NSP
		compress bool
		want     string
	}{
		{nil, true, "btn.merge"},
		{map[*merge.Game][]*merge.NSP{g1: {nsp, upd}}, true, "btn.merge"},
		{map[*merge.Game][]*merge.NSP{g1: {nsp}, g2: {nsz}}, true, "btn.compress_sel"},
		{map[*merge.Game][]*merge.NSP{g2: {nsz}}, false, "btn.decompress_sel"},
		{map[*merge.Game][]*merge.NSP{g1: {nsp}, g2: {nsz}}, false, "btn.merge"},
		{map[*merge.Game][]*merge.NSP{g1: {nsp, upd}, g2: {nsz}}, false, "btn.merge"},
	} {
		if got := mergeLabel(c.sel, c.compress); got != c.want {
			t.Errorf("%v, compress %v: %s, want %s", c.sel, c.compress, got, c.want)
		}
	}
}
