// Copyright 2017 Google Inc. All Rights Reserved.
// This file is available under the Apache license.

package logline

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
)

// LogLine contains all the information about a line just read from a log.
type LogLine struct {
	Context context.Context

	Filename     string // The log filename that this line was read from
	Filenamehash uint32 // stored for efficient key lookup
	Line         []byte // The text of the log line itself up to the newline.
	chunk        *Chunk // optional backing chunk; nil for standalone allocations
}

// New creates a new standalone LogLine object.
func New(ctx context.Context, filename string, filenamehash uint32, line []byte) *LogLine {
	return &LogLine{
		Context:      ctx,
		Filename:     filename,
		Filenamehash: filenamehash,
		Line:         line,
	}
}

// NewWithChunk creates a new LogLine backed by chunk c and retains a reference
// on c until Release is called.
func NewWithChunk(ctx context.Context, filename string, filenamehash uint32, line []byte, c *Chunk) *LogLine {
	if c != nil {
		c.Retain()
	}
	return &LogLine{
		Context:      ctx,
		Filename:     filename,
		Filenamehash: filenamehash,
		Line:         line,
		chunk:        c,
	}
}

// Retain increments the reference count of the backing chunk, if any.
func (l *LogLine) Retain() {
	if l != nil && l.chunk != nil {
		l.chunk.Retain()
	}
}

// Release decrements the reference count of the backing chunk, if any.
func (l *LogLine) Release() {
	if l != nil && l.chunk != nil {
		l.chunk.Release()
	}
}

// External as unit tests need it
func GetHash(filename string) uint32 {
	hash := sha256.Sum256([]byte(filename))
	return binary.BigEndian.Uint32(hash[:8])
}
