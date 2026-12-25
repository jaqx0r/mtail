// Copyright 2017 Google Inc. All Rights Reserved.
// This file is available under the Apache license.

package logline

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"sync"
	"sync/atomic"
)

// Chunk is a refcounted, pooled byte buffer shared by LogLines read from the
// same buffer read. A Chunk starts with refs=1 owned by the reader; each
// LogLine created from it retains a reference and releases it once VMs finish
// processing the line.
type Chunk struct {
	Buf    []byte
	refs   atomic.Int32
	pool   *sync.Pool
	maxCap int
}

// AcquireChunk returns a Chunk with at least size capacity and refs=1.
// If pool holds a sufficiently large chunk, it is reused; otherwise a new
// chunk is allocated.
func AcquireChunk(pool *sync.Pool, size int) *Chunk {
	if pool != nil {
		if v := pool.Get(); v != nil {
			c := v.(*Chunk)
			if cap(c.Buf) >= size {
				c.Buf = c.Buf[:0]
				c.refs.Store(1)
				return c
			}
		}
	}
	c := &Chunk{
		Buf:    make([]byte, 0, size),
		pool:   pool,
		maxCap: size,
	}
	c.refs.Store(1)
	return c
}

// Retain increments the chunk's reference count.
func (c *Chunk) Retain() {
	c.refs.Add(1)
}

// Release decrements the chunk's reference count and returns it to the pool
// when the count reaches zero and the buffer has not grown beyond maxCap.
func (c *Chunk) Release() {
	if c.refs.Add(-1) == 0 && c.pool != nil && cap(c.Buf) <= c.maxCap {
		c.Buf = c.Buf[:0]
		c.pool.Put(c)
	}
}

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
