// Copyright 2016 Google Inc. All Rights Reserved.
// This file is available under the Apache license.

// Package position implements a data structure for storing source code positions.
package position

import "fmt"

// A Position is the location in the source program that a token appears.  It
// can specify a single character in the input, in which case the start and
// end lines and columns are the same, or a span across one or more lines.
type Position struct {
	Filename string // Source filename in which this token appears.
	Line     int    // Starting line in the source for this token.
	Startcol int    // Starting and ending columns in the source for this token.
	Endcol   int
	Endline  int // Ending line in the source for this token.
}

// String formats a position to be useful for printing messages associated with
// this position, e.g. compiler errors.
func (p Position) String() string {
	r := fmt.Sprintf("%s:%d:%d", p.Filename, p.Line+1, p.Startcol+1)
	if p.Endline > p.Line {
		r += fmt.Sprintf("-%d:%d", p.Endline+1, p.Endcol+1)
	} else if p.Endcol > p.Startcol {
		r += fmt.Sprintf("-%d", p.Endcol+1)
	}
	return r
}

// Merge returns the union of two positions such that the result contains both inputs.
func Merge(a, b *Position) *Position {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	if a.Filename != b.Filename {
		return a
	}
	aEndline := a.Endline
	if aEndline < a.Line {
		aEndline = a.Line
	}
	bEndline := b.Endline
	if bEndline < b.Line {
		bEndline = b.Line
	}
	r := Position{
		Filename: a.Filename,
		Line:     a.Line,
		Startcol: a.Startcol,
		Endline:  aEndline,
		Endcol:   a.Endcol,
	}
	if b.Line < r.Line || (b.Line == r.Line && b.Startcol < r.Startcol) {
		r.Line = b.Line
		r.Startcol = b.Startcol
	}
	if bEndline > r.Endline || (bEndline == r.Endline && b.Endcol > r.Endcol) {
		r.Endline = bEndline
		r.Endcol = b.Endcol
	}
	return &r
}

func (p Position) Equal(q Position) bool {
	if p.Line != q.Line {
		return false
	}
	if p.Endline != q.Endline {
		return false
	}
	if p.Startcol != q.Startcol {
		return false
	}
	if p.Endcol != q.Endcol {
		return false
	}
	return p.Filename == q.Filename
}
