// Copyright 2020 Google Inc. All Rights Reserved.
// This file is available under the Apache license.

package logstream

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"sync"
	"syscall"
	"time"

	"github.com/jaqx0r/mtail/internal/logline"
	"github.com/jaqx0r/mtail/internal/telemetry"
	"github.com/jaqx0r/mtail/internal/waker"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
)

// fileTruncates counts the truncations of a file stream.
var fileTruncates = telemetry.NewLabeledCounter("file_truncates_total", "Number of truncations per log file.", "logfile")

// logRotations counts the rotations of a file stream.
var logRotations = telemetry.NewLabeledCounter("log_rotations_total", "Number of log rotation events per log file.", "logfile")

// fileStream streams log lines from a regular file on the file system.  These
// log files are appended to by another process, and are either rotated or
// truncated by that (or yet another) process.  Rotation implies that a new
// inode with the same name has been created, the old file descriptor will be
// valid until EOF at which point it's considered completed.  A truncation means
// the same file descriptor is used but the file offset will be reset to 0.
// The latter is potentially lossy as far as mtail is concerned, if the last
// logs are not read before truncation occurs.  When an EOF is read, the
// goroutine tests for both truncation and inode change and resets or spins off
// a new goroutine and closes itself down.  The shared context is used for
// cancellation.
type fileStream struct {
	streamBase

	cancel context.CancelFunc

	pathname string // Given name for the underlying file on the filesystem
}

// newFileStream creates a new log stream from a regular file.
func newFileStream(ctx context.Context, wg *sync.WaitGroup, waker waker.Waker, pathname string, fi os.FileInfo, oneShot OneShotMode) (LogStream, error) {
	ctx, cancel := context.WithCancel(ctx)
	fs := &fileStream{
		cancel:   cancel,
		pathname: pathname,
		streamBase: streamBase{
			sourcename: pathname,
			lines:      make(chan *logline.LogLine),
		},
	}
	// Stream from the start of the file when in one shot mode.
	streamFromStart := oneShot == OneShotEnabled
	if err := fs.stream(ctx, wg, waker, fi, oneShot, streamFromStart); err != nil {
		return nil, err
	}
	return fs, nil
}

func (fs *fileStream) stream(ctx context.Context, wg *sync.WaitGroup, waker waker.Waker, fi os.FileInfo, oneShot OneShotMode, streamFromStart bool) error {
	fd, err := openFile(fs.pathname)
	if err != nil {
		logErrors.Add(fs.sourcename, 1)
		return err
	}
	logOpens.Add(fs.sourcename, 1)
	slog.Debug("opened new file", "stream", fs.sourcename)
	if !streamFromStart {
		// Normal operation for first stream is to ignore the past, and seek to
		// EOF immediately to start tailing.
		if _, err := fd.Seek(0, io.SeekEnd); err != nil {
			logErrors.Add(fs.sourcename, 1)
			if cerr := fd.Close(); cerr != nil {
				logErrors.Add(fs.sourcename, 1)
				slog.Info("closing file failed", "stream", fs.sourcename, "err", cerr)
			}
			return err
		}
		slog.Debug("seeked to end", "stream", fs.sourcename)
	}

	lr := NewLineReader(fs.sourcename, fs.lines, fd, defaultReadBufferSize, fs.cancel)

	started := make(chan struct{})
	var total int
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer func() {
			slog.Debug("read total bytes", "stream", fs.sourcename, "total", total)
			slog.Debug("closing file descriptor", "stream", fs.sourcename)
			if err := fd.Close(); err != nil {
				logErrors.Add(fs.sourcename, 1)
				slog.Info("closing file failed", "stream", fs.sourcename, "err", err)
			}
			logCloses.Add(fs.sourcename, 1)
		}()
		close(started)
		for {
			// Blocking read but regular files will return EOF straight away.
			count, err := lr.ReadAndSend(ctx)
			slog.Debug("read from file", "stream", fs.sourcename, "bytes", count, "err", err)

			if count > 0 {
				total += count

				// No error implies there is more to read so restart the loop.
				if err == nil && ctx.Err() == nil {
					continue
				}
			}

			if err != nil && !errors.Is(err, io.EOF) {
				logErrors.Add(fs.sourcename, 1)
				if errors.Is(err, syscall.ESTALE) {
					slog.Info("reopening stream due to stale handle", "stream", fs.sourcename, "err", err)
					// Rate-limit ESTALE retries to prevent CPU thrashing
					// on NFS when the stale handle condition persists.
					time.Sleep(time.Second)
					newfi, serr := os.Stat(fs.pathname)
					if serr != nil {
						slog.Info("stat after ESTALE failed", "stream", fs.sourcename, "err", serr)
						close(fs.lines)
						return
					}
					if nerr := fs.stream(ctx, wg, waker, newfi, oneShot, true); nerr != nil {
						slog.Info("new stream failed", "stream", fs.sourcename, "err", nerr)
						close(fs.lines)
					}
					return
				}
				slog.Info("read error", "stream", fs.sourcename, "err", err)
			}

			// If we have read no bytes and are at EOF, check for truncation and rotation.
			if errors.Is(err, io.EOF) && count == 0 {
				slog.Debug("eof and no bytes", "stream", fs.sourcename)
				// Both rotation and truncation need to stat, so check for
				// rotation first.  It is assumed that rotation is the more
				// common change pattern anyway.
				newfi, serr := os.Stat(fs.pathname)
				if serr != nil {
					slog.Info("stat error", "stream", fs.sourcename, "err", serr)
					if errors.Is(serr, syscall.ESTALE) {
						slog.Debug("stale NFS handle on stat, exiting", "stream", fs.sourcename)
						lr.Finish(ctx)
						close(fs.lines)
						return
					}
					if os.IsNotExist(serr) {
						slog.Debug("source no longer exists, exiting", "stream", fs.sourcename)
						lr.Finish(ctx)
						close(fs.lines)
						return
					}
					logErrors.Add(fs.sourcename, 1)
					goto Sleep
				}
				if !os.SameFile(fi, newfi) {
					logRotations.Add(fs.sourcename, 1)
					slog.Debug("adding a new file routine", "stream", fs.sourcename)
					_, rspan := logstreamTracer.Start(ctx, "logstream.file.rotate")
					if rspan.IsRecording() {
						rspan.SetAttributes(attribute.String("log.path", fs.pathname))
					}
					// Stream from start always true on a stream reopen
					if nerr := fs.stream(ctx, wg, waker, newfi, oneShot, true); nerr != nil {
						rspan.RecordError(nerr)
						rspan.SetStatus(codes.Error, nerr.Error())
						slog.Info("new stream failed", "stream", fs.sourcename, "err", nerr)
						close(fs.lines)
					}
					rspan.End()
					// We're at EOF so there's nothing left to read here.
					return
				}
				currentOffset, serr := fd.Seek(0, io.SeekCurrent)
				if serr != nil {
					logErrors.Add(fs.sourcename, 1)
					slog.Info("seek failed", "stream", fs.sourcename, "err", serr)
					continue
				}
				slog.Debug("current seek offset", "stream", fs.sourcename, "offset", currentOffset)
				slog.Debug("new file size", "stream", fs.sourcename, "size", newfi.Size())
				// We know that newfi is from the current file.  Truncation can
				// only be detected if the new file is currently shorter than
				// the current seek offset.  In test this can be a race, but in
				// production it's unlikely that a new file writes more bytes
				// than the previous after rotation in the time it takes for
				// mtail to notice.
				if newfi.Size() < currentOffset {
					slog.Debug("truncate detected", "stream", fs.sourcename, "offset", currentOffset, "size", newfi.Size())
					_, tspan := logstreamTracer.Start(ctx, "logstream.file.truncate")
					if tspan.IsRecording() {
						tspan.SetAttributes(attribute.String("log.path", fs.pathname))
					}
					// About to lose all remaining data because of the truncate so flush the accumulator.
					lr.Finish(ctx)
					p, serr := fd.Seek(0, io.SeekStart)
					if serr != nil {
						tspan.RecordError(serr)
						tspan.SetStatus(codes.Error, serr.Error())
						logErrors.Add(fs.sourcename, 1)
						slog.Info("seek failed", "stream", fs.sourcename, "err", serr)
					}
					tspan.End()
					slog.Debug("seeked after truncate", "stream", fs.sourcename, "offset", p)
					fileTruncates.Add(fs.sourcename, 1)
					continue
				}
			}

		Sleep:
			// If we get here it's because we've stalled.  First test to see if it's
			// time to exit.
			if errors.Is(err, io.EOF) {
				if oneShot == OneShotEnabled {
					// Exit now, because oneShot means read only to EOF.
					slog.Debug("EOF in one shot mode, exiting", "stream", fs.sourcename)
					lr.Finish(ctx)
					close(fs.lines)
					return
				}
				select {
				case <-ctx.Done():
					slog.Debug("context has been cancelled, exiting", "stream", fs.sourcename)
					lr.Finish(ctx)
					close(fs.lines)
					return
				default:
					// keep going
				}
			}

			// Don't exit, instead yield and wait for a termination signal or
			// wakeup.
			slog.Debug("waiting", "stream", fs.sourcename)
			select {
			case <-ctx.Done():
				// Exit after next read attempt.
				// We may have started waiting here when the cancellation
				// arrives, but since that wait the file may have been
				// written to.  The file is not technically yet at EOF so
				// we need to go back and try one more read.  We'll exit
				// the stream in the select stanza above. This makes tests stable, but
				// could argue exiting immediately is less surprising.
				// Assumption is that this doesn't make a difference in
				// production.
				slog.Debug("context cancelled, exiting after next read timeout", "pathname", fs.pathname)
			case <-waker.Wake():
				// sleep until next Wake()
				slog.Debug("wake received", "stream", fs.sourcename)
			}
		}
	}()

	<-started
	return nil
}
