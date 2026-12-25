// Copyright 2026 Google Inc. All Rights Reserved.
// This file is available under the Apache license.

package logline

import (
	"context"
	"sync"
	"testing"
)

func TestChunkRefCountAndPool(t *testing.T) {
	var pool sync.Pool

	c := AcquireChunk(&pool, 64)
	if cap(c.Buf) < 64 {
		t.Fatalf("AcquireChunk cap = %d, want >= 64", cap(c.Buf))
	}
	c.Buf = append(c.Buf, "hello\nworld\n"...)

	l1 := NewWithChunk(context.Background(), "f", 1, c.Buf[:5], c)
	l2 := NewWithChunk(context.Background(), "f", 1, c.Buf[6:11], c)

	// Drop reader ref; chunk must stay out of pool while l1 and l2 live.
	c.Release()
	if got := pool.Get(); got != nil {
		t.Fatalf("chunk returned to pool early while 2 lines still hold refs")
	}

	// Drop l1; l2 still holds a ref.
	l1.Release()
	if got := pool.Get(); got != nil {
		t.Fatalf("chunk returned to pool early while l2 still holds ref")
	}

	// Drop l2; chunk must be returned to pool with len reset to 0.
	l2.Release()
	reused := AcquireChunk(&pool, 64)
	if reused != c {
		t.Errorf("AcquireChunk did not reuse released chunk")
	}
	if len(reused.Buf) != 0 {
		t.Errorf("reused chunk len = %d, want 0", len(reused.Buf))
	}
	reused.Release()
}

func TestChunkOversizedNotPooled(t *testing.T) {
	var pool sync.Pool

	c := AcquireChunk(&pool, 16)
	// Grow beyond maxCap (16).
	c.Buf = append(c.Buf, make([]byte, 128)...)
	c.Release()

	if got := pool.Get(); got != nil {
		t.Errorf("oversized chunk (cap=%d, maxCap=%d) was returned to pool", cap(c.Buf), c.maxCap)
	}
}

func TestLogLineNilSafe(t *testing.T) {
	var nilLine *LogLine
	nilLine.Retain()
	nilLine.Release()

	standalone := New(context.Background(), "f", 1, []byte("abc"))
	standalone.Retain()
	standalone.Release()
}

func TestChunkConcurrentRetainRelease(t *testing.T) {
	var pool sync.Pool
	c := AcquireChunk(&pool, 32)
	c.Buf = append(c.Buf, "shared line"...)

	const workers = 32
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		l := NewWithChunk(context.Background(), "f", 1, c.Buf, c)
		go func() {
			defer wg.Done()
			l.Retain()
			l.Release()
			l.Release()
		}()
	}

	c.Release()
	wg.Wait()

	if got := pool.Get(); got != c {
		t.Errorf("expected chunk %p to be returned to pool once all workers finished, got %v", c, got)
	}
}
