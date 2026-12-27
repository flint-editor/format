package main

import (
	"bytes"

	"github.com/flint-editor/extension-protocol/go/flintext"
)

// replacement is the one edit that turns old into new, as small as whole lines allow: the lines
// both share at the start and at the end stay untouched, so the cursor and the marks outside the
// changed part stay where they are. ok is false when the texts are equal.
func replacement(old, new []byte) (e flintext.TextEdit, ok bool) {
	if bytes.Equal(old, new) {
		return e, false
	}
	a := 0 // the shared start, back to a line's start
	for a < len(old) && a < len(new) && old[a] == new[a] {
		a++
	}
	for a > 0 && old[a-1] != '\n' {
		a--
	}
	b := 0 // the shared end, forward to a line's start
	for b < len(old)-a && b < len(new)-a && old[len(old)-1-b] == new[len(new)-1-b] {
		b++
	}
	for b > 0 && len(old)-b > 0 && old[len(old)-b-1] != '\n' {
		b--
	}
	return flintext.TextEdit{Range: flintext.Range{Start: posAt(old, a), End: posAt(old, len(old)-b)}, Text: string(new[a : len(new)-b])}, true
}

// posAt is a byte offset as flint counts positions: 1-based line, 1-based byte column.
func posAt(text []byte, off int) flintext.Pos {
	line := 1 + bytes.Count(text[:off], []byte{'\n'})
	start := bytes.LastIndexByte(text[:off], '\n') + 1
	return flintext.Pos{Line: line, Col: 1 + off - start}
}
