// Copyright 2024 Google Inc. All Rights Reserved.
// This file is available under the Apache license.

package logstream

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/jaqx0r/mtail/internal/logline"
	"github.com/jaqx0r/mtail/internal/testutil"
)

func TestReadAndSend(t *testing.T) {
	for _, tc := range []struct {
		name        string
		input       []byte
		wantOut     []string
		wantPartial string
	}{
		{
			name:        "char",
			input:       []byte("c"),
			wantPartial: "c",
		},
		{
			name:    "newline terminated",
			input:   []byte("line\n"),
			wantOut: []string{"line"},
		},
		{
			name:    "utf replacement char",
			input:   []byte("�\n"),
			wantOut: []string{"�"},
		},
		{
			name:    "non ascii",
			input:   []byte("えむてる\n"),
			wantOut: []string{"えむてる"},
		},
		{
			name:    "two lines",
			input:   []byte("line 1\nline 2\n"),
			wantOut: []string{"line 1", "line 2"},
		},
		{
			name:    "windows line ending",
			input:   []byte("line 1\r\nline \r2\n"),
			wantOut: []string{"line 1", "line \r2"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lines := make(chan *logline.LogLine, 5)

			lr := NewLineReader("testPath", lines, bytes.NewReader(tc.input), 4096, nil)

			_, err := lr.ReadAndSend(context.Background())
			if err != nil {
				t.Errorf("ReadAndSend(%v) -> %v", tc.input, err)
			}

			close(lines)
			var gotLines []string
			for _, l := range testutil.LinesReceived(lines) {
				gotLines = append(gotLines, string(l.Line))
			}

			if diff := cmp.Diff(tc.wantOut, gotLines); diff != "" {
				t.Errorf("ReadAndSend(%v) unexpected lines diff (-want +got):\n%s", tc.input, diff)
			}
			if diff := cmp.Diff(tc.wantPartial, string(lr.cur.Buf[lr.off:len(lr.cur.Buf)])); diff != "" {
				t.Errorf("ReadAndSend(%v) unexpected partials diff (-want +got):\n%s", tc.input, diff)
			}
		})
	}
}

func TestReadAndSendSplitBytes(t *testing.T) {
	// Make sure that the send works when a rune is split across multiple calls to ReadAndSend

	orig := "えむてる"
	origBytes := []byte(orig + "\n")

	for chunkSize := 1; chunkSize <= len(origBytes); chunkSize++ {
		t.Run(fmt.Sprintf("%d", chunkSize), func(t *testing.T) {
			lines := make(chan *logline.LogLine, 20)

			lr := NewLineReader("testPath", lines, bytes.NewReader(origBytes), chunkSize, nil)

			byteCount := 0
			for chunkOffset := 0; chunkOffset < len(origBytes); chunkOffset += chunkSize {
				chunkEnd := chunkOffset + chunkSize
				if chunkEnd > len(orig) {
					chunkEnd = len(orig)
				}

				count, err := lr.ReadAndSend(context.Background())
				if err != nil && !errors.Is(err, io.EOF) {
					t.Errorf("ReadAndSend(%v) -> %v", origBytes[chunkOffset:chunkEnd], err)
				}
				byteCount += count
			}

			if byteCount != len(origBytes) {
				t.Errorf("decodeAndSend(): bytes read -> %d, want %d", byteCount, len(origBytes))
			}

			close(lines)
			gotLines := testutil.LinesReceived(lines)
			if len(gotLines) != 1 {
				t.Fatalf("decodeAndSend() lines emitted -> %d, want %d", len(gotLines), 1)
			}
			if diff := cmp.Diff(orig, string(gotLines[0].Line), cmpopts.EquateComparable()); diff != "" {
				t.Errorf("decodeAndSend() line unexpected diff (-want +got):\n%s", diff)
			}
		})
	}
}

func TestLineReaderZeroCopyAndRotation(t *testing.T) {
	lines := make(chan *logline.LogLine, 10)
	// First read fills the 12-byte chunk with "aaaa\nbbbb\ncc" (partial "cc").
	// Second read appends "dd\n" into a rotated chunk.
	pr, pw := io.Pipe()
	lr := NewLineReader("testPath", lines, pr, 12, nil)

	go func() {
		_, _ = pw.Write([]byte("aaaa\nbbbb\ncc"))
		_, _ = pw.Write([]byte("dd\n"))
		_ = pw.Close()
	}()

	if _, err := lr.ReadAndSend(context.Background()); err != nil {
		t.Fatalf("first ReadAndSend: %v", err)
	}
	first1 := <-lines
	first2 := <-lines
	if string(first1.Line) != "aaaa" || string(first2.Line) != "bbbb" {
		t.Fatalf("first batch got %q, %q; want %q, %q", first1.Line, first2.Line, "aaaa", "bbbb")
	}
	// Both lines from the first read should share the exact same backing array.
	if &first1.Line[0] == &first2.Line[0] {
		t.Fatalf("expected distinct offsets for first1 and first2")
	}
	if cap(first1.Line) < len(first1.Line)+1+len(first2.Line) {
		t.Errorf("first1 and first2 do not appear to share a chunk backing array (cap=%d)", cap(first1.Line))
	}

	if _, err := lr.ReadAndSend(context.Background()); err != nil && !errors.Is(err, io.EOF) {
		t.Fatalf("second ReadAndSend: %v", err)
	}
	second := <-lines
	if string(second.Line) != "ccdd" {
		t.Fatalf("rotated line got %q, want %q", second.Line, "ccdd")
	}
	// Already-sent lines must remain uncorrupted after rotation.
	if string(first1.Line) != "aaaa" || string(first2.Line) != "bbbb" {
		t.Errorf("previously sent lines mutated after rotation: got %q, %q", first1.Line, first2.Line)
	}

	first1.Release()
	first2.Release()
	second.Release()

	// Finish twice must be safe and idempotent.
	lr.Finish(context.Background())
	lr.Finish(context.Background())
	close(lines)
}

func TestLineReaderOversizedLine(t *testing.T) {
	lines := make(chan *logline.LogLine, 5)
	long := bytes.Repeat([]byte("a"), 50)
	input := append(append([]byte{}, long...), '\n')
	lr := NewLineReader("testPath", lines, bytes.NewReader(input), 8, nil)

	for {
		_, err := lr.ReadAndSend(context.Background())
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("ReadAndSend: %v", err)
		}
	}
	lr.Finish(context.Background())
	close(lines)

	got := testutil.LinesReceived(lines)
	if len(got) != 1 {
		t.Fatalf("got %d lines, want 1", len(got))
	}
	if !bytes.Equal(got[0].Line, long) {
		t.Errorf("got len=%d, want len=%d", len(got[0].Line), len(long))
	}
	got[0].Release()
}
