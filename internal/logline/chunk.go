// Copyright 2026 Google Inc. All Rights Reserved.
// This file is available under the Apache license.

package logline

import (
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
