// Copyright 2024 Google Inc. All Rights Reserved.
// This file is available under the Apache license.

package logstream

import (
	"bytes"
	"context"
	"io"
	"sync"
	"time"

	"github.com/jaqx0r/mtail/internal/logline"
	"github.com/jaqx0r/mtail/internal/telemetry"
)

// sharedChunkPool holds reusable read buffers shared across all LineReaders.
var sharedChunkPool sync.Pool

// logLines counts the number of lines read per log file.
var logLines = telemetry.NewLabeledCounter("log_lines_total", "Number of lines read per log file.", "logfile")

// LineReader reads lines from input and sends lines through the channel
type LineReader struct {
	sourcename     string                  // name of owner, for sending loglines
	sourcenamehash uint32                  // a hash of the sourcename for efficient lookup
	lines          chan<- *logline.LogLine // not owned
	f              io.Reader               // not owned
	cancel         context.CancelFunc
	staleTimer     *time.Timer // call CancelFunc if no read in 24h

	size int
	cur  *logline.Chunk
	off  int // tracks the start of the next line in cur.Buf
}

// NewLineReader creates a new LineReader
func NewLineReader(sourcename string, lines chan<- *logline.LogLine, f io.Reader, size int, cancel context.CancelFunc) *LineReader {
	return &LineReader{
		sourcename:     sourcename,
		sourcenamehash: logline.GetHash(sourcename),
		lines:          lines,
		f:              f,
		cancel:         cancel,
		size:           size,
		cur:            logline.AcquireChunk(&sharedChunkPool, size),
	}
}

// ReadAndSend reads bytes from f, attempts to find line endings in the bytes read, and sends them to the lines channel.  It manages pooled chunks so lines can share backing storage until processed by VMs.
func (lr *LineReader) ReadAndSend(ctx context.Context) (count int, err error) {
	if lr.cur == nil {
		lr.cur = logline.AcquireChunk(&sharedChunkPool, lr.size)
		lr.off = 0
	}
	if cap(lr.cur.Buf)-len(lr.cur.Buf) < lr.size {
		// Copy only the trailing partial line into a new chunk and release the
		// old chunk so already-sent lines keep it alive until VMs finish.
		partial := lr.cur.Buf[lr.off:]
		need := len(partial) + lr.size
		var next *logline.Chunk
		if need > lr.size && lr.off == 0 {
			// Single line larger than lr.size: allocate an unpooled oversized chunk.
			newCap := max(need, cap(lr.cur.Buf)*2)
			next = logline.AcquireChunk(nil, newCap)
		} else if need > lr.size {
			next = logline.AcquireChunk(nil, need)
		} else {
			next = logline.AcquireChunk(&sharedChunkPool, lr.size)
		}
		next.Buf = append(next.Buf, partial...)
		lr.cur.Release()
		lr.cur = next
		lr.off = 0
	}
	count, err = lr.f.Read(lr.cur.Buf[len(lr.cur.Buf):cap(lr.cur.Buf)])
	if lr.staleTimer != nil {
		lr.staleTimer.Stop()
	}
	lr.cur.Buf = lr.cur.Buf[:len(lr.cur.Buf)+count] // reslice to set len
	if count > 0 {
		lr.staleTimer = time.AfterFunc(time.Hour*24, lr.cancel)
		ok := true
		for ok {
			ok = lr.send(ctx)
		}
	}
	return
}

// send sends the line and advances the buffer offset
func (lr *LineReader) send(ctx context.Context) bool {
	lim := min(len(lr.cur.Buf), cap(lr.cur.Buf))
	i := bytes.IndexByte(lr.cur.Buf[lr.off:lim], '\n')
	// No newlines in the latest bytes, wait for next read
	if i < 0 {
		return false
	}
	end := lr.off + i // excluding delim
	skip := 1         // len of delim char

	// Most file-based log sources will end with \n on Unixlike systems.  On
	// Windows they appear to be both \r\n.  syslog disallows \r (and \t and
	// others) and writes them escaped, per syslog(7).  [RFC
	// 3164](https://www.ietf.org/rfc/rfc3164.txt) disallows newlines in the
	// message: "The MSG part of the syslog packet MUST contain visible
	// (printing) characters."  Thus if the previous char was a \r then ignore
	// it as well.
	if end > 0 && lr.cur.Buf[end-1] == '\r' {
		end--
		skip = 2
	}

	line := lr.cur.Buf[lr.off:end]
	logLines.Add(lr.sourcename, 1)
	lr.lines <- logline.NewWithChunk(ctx, lr.sourcename, lr.sourcenamehash, line, lr.cur)
	lr.off = end + skip // move past delim
	return true
}

// Finish sends the current accumulated line to the end of the buffer, despite
// there being no closing newline.
func (lr *LineReader) Finish(ctx context.Context) {
	if lr.cur == nil {
		return
	}
	line := lr.cur.Buf[lr.off:]
	if len(line) > 0 {
		logLines.Add(lr.sourcename, 1)
		lr.lines <- logline.NewWithChunk(ctx, lr.sourcename, lr.sourcenamehash, line, lr.cur)
		lr.off = len(lr.cur.Buf)
	}
	lr.cur.Release()
	lr.cur = nil
}
