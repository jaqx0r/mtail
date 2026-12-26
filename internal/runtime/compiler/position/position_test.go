// Copyright 2024 Google Inc. All Rights Reserved.
// This file is available under the Apache license.

package position

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestPositionString(t *testing.T) {
	tests := []struct {
		name string
		pos  Position
		want string
	}{
		{
			name: "single char",
			pos:  Position{Filename: "foo.mtail", Line: 0, Startcol: 2, Endcol: 2, Endline: 0},
			want: "foo.mtail:1:3",
		},
		{
			name: "single line span",
			pos:  Position{Filename: "foo.mtail", Line: 0, Startcol: 2, Endcol: 5, Endline: 0},
			want: "foo.mtail:1:3-6",
		},
		{
			name: "single line span with unset Endline",
			pos:  Position{Filename: "foo.mtail", Line: 2, Startcol: 1, Endcol: 4},
			want: "foo.mtail:3:2-5",
		},
		{
			name: "multi-line span",
			pos:  Position{Filename: "foo.mtail", Line: 0, Startcol: 2, Endcol: 5, Endline: 2},
			want: "foo.mtail:1:3-3:6",
		},
		{
			name: "multi-line span where endcol < startcol",
			pos:  Position{Filename: "foo.mtail", Line: 1, Startcol: 10, Endcol: 2, Endline: 3},
			want: "foo.mtail:2:11-4:3",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.pos.String(); got != tc.want {
				t.Errorf("String() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestMerge(t *testing.T) {
	tests := []struct {
		name string
		a, b *Position
		want *Position
	}{
		{
			name: "both nil",
			a:    nil,
			b:    nil,
			want: nil,
		},
		{
			name: "a nil",
			a:    nil,
			b:    &Position{Filename: "f", Line: 1, Startcol: 2, Endcol: 4, Endline: 1},
			want: &Position{Filename: "f", Line: 1, Startcol: 2, Endcol: 4, Endline: 1},
		},
		{
			name: "b nil",
			a:    &Position{Filename: "f", Line: 1, Startcol: 2, Endcol: 4, Endline: 1},
			b:    nil,
			want: &Position{Filename: "f", Line: 1, Startcol: 2, Endcol: 4, Endline: 1},
		},
		{
			name: "different filenames",
			a:    &Position{Filename: "a", Line: 1, Startcol: 2, Endcol: 4, Endline: 1},
			b:    &Position{Filename: "b", Line: 1, Startcol: 0, Endcol: 10, Endline: 2},
			want: &Position{Filename: "a", Line: 1, Startcol: 2, Endcol: 4, Endline: 1},
		},
		{
			name: "same line",
			a:    &Position{Filename: "f", Line: 1, Startcol: 2, Endcol: 4, Endline: 1},
			b:    &Position{Filename: "f", Line: 1, Startcol: 6, Endcol: 10, Endline: 1},
			want: &Position{Filename: "f", Line: 1, Startcol: 2, Endcol: 10, Endline: 1},
		},
		{
			name: "multi-line forward",
			a:    &Position{Filename: "f", Line: 1, Startcol: 5, Endcol: 8, Endline: 1},
			b:    &Position{Filename: "f", Line: 3, Startcol: 0, Endcol: 4, Endline: 3},
			want: &Position{Filename: "f", Line: 1, Startcol: 5, Endcol: 4, Endline: 3},
		},
		{
			name: "multi-line reversed",
			a:    &Position{Filename: "f", Line: 3, Startcol: 0, Endcol: 4, Endline: 3},
			b:    &Position{Filename: "f", Line: 1, Startcol: 5, Endcol: 8, Endline: 1},
			want: &Position{Filename: "f", Line: 1, Startcol: 5, Endcol: 4, Endline: 3},
		},
		{
			name: "overlapping multi-line",
			a:    &Position{Filename: "f", Line: 0, Startcol: 5, Endcol: 3, Endline: 2},
			b:    &Position{Filename: "f", Line: 1, Startcol: 0, Endcol: 10, Endline: 3},
			want: &Position{Filename: "f", Line: 0, Startcol: 5, Endcol: 10, Endline: 3},
		},
		{
			name: "contained multi-line",
			a:    &Position{Filename: "f", Line: 0, Startcol: 0, Endcol: 10, Endline: 5},
			b:    &Position{Filename: "f", Line: 2, Startcol: 3, Endcol: 8, Endline: 3},
			want: &Position{Filename: "f", Line: 0, Startcol: 0, Endcol: 10, Endline: 5},
		},
		{
			name: "unset Endline defaults to Line",
			a:    &Position{Filename: "f", Line: 2, Startcol: 1, Endcol: 3},
			b:    &Position{Filename: "f", Line: 4, Startcol: 0, Endcol: 5},
			want: &Position{Filename: "f", Line: 2, Startcol: 1, Endcol: 5, Endline: 4},
		},
		{
			name: "same start line picks earlier Startcol",
			a:    &Position{Filename: "f", Line: 1, Startcol: 5, Endcol: 8, Endline: 2},
			b:    &Position{Filename: "f", Line: 1, Startcol: 2, Endcol: 4, Endline: 1},
			want: &Position{Filename: "f", Line: 1, Startcol: 2, Endcol: 8, Endline: 2},
		},
		{
			name: "same end line picks later Endcol",
			a:    &Position{Filename: "f", Line: 1, Startcol: 5, Endcol: 4, Endline: 3},
			b:    &Position{Filename: "f", Line: 2, Startcol: 0, Endcol: 9, Endline: 3},
			want: &Position{Filename: "f", Line: 1, Startcol: 5, Endcol: 9, Endline: 3},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := Merge(tc.a, tc.b)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("Merge() unexpected diff (-want +got):\n%s", diff)
			}
		})
	}
}

func TestPositionEqual(t *testing.T) {
	base := Position{Filename: "f", Line: 1, Startcol: 2, Endcol: 4, Endline: 3}
	if !base.Equal(base) {
		t.Errorf("expected position to equal itself")
	}
	diffEndline := base
	diffEndline.Endline = 4
	if base.Equal(diffEndline) {
		t.Errorf("expected positions with different Endline to not be equal")
	}
}
