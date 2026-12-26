// Copyright 2020 Google Inc. All Rights Reserved.
// This file is available under the Apache license.

// Package logstream provides an interface and implementations of log source
// streaming. Each log streaming implementation provides an abstraction that
// makes one pathname look like one perpetual source of logs, even though the
// underlying file objects might be truncated or rotated, or in the case of
// pipes have different open/close semantics.
package logstream

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"sync"

	"github.com/jaqx0r/mtail/internal/logline"
	"github.com/jaqx0r/mtail/internal/telemetry"
	"github.com/jaqx0r/mtail/internal/waker"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
)

var (
	// logErrors counts the IO errors encountered per log.
	logErrors = telemetry.NewLabeledCounter("log_errors_total", "Number of IO errors encountered per log file.", "logfile")
	// logOpens counts the opens of new log file descriptors/sockets.
	logOpens = telemetry.NewLabeledCounter("log_opens_total", "Number of opens of new log file descriptors/sockets.", "logfile")
	// logCloses counts the closes of old log file descriptors/sockets.
	logCloses       = telemetry.NewLabeledCounter("log_closes_total", "Number of closes of old log file descriptors/sockets.", "logfile")
	logstreamTracer = otel.Tracer("github.com/jaqx0r/mtail/internal/tailer/logstream")
)

// LogStream.
type LogStream interface {
	Lines() <-chan *logline.LogLine // Returns the output channel of this LogStream.
}

// defaultReadBufferSize the size of the buffer for reading bytes for files.
//
// Anecdotally the maximum file read buffer is 4GiB, but thats way too massive.
const defaultReadBufferSize = 131072

const stdinPattern = "-"

var (
	ErrUnsupportedURLScheme = errors.New("unsupported URL scheme")
	ErrUnsupportedFileType  = errors.New("unsupported file type")
	ErrEmptySocketAddress   = errors.New("socket address cannot be empty, please provide a unix domain socket filename or host:port")
	ErrNeedsWaitgroup       = errors.New("logstream needs a waitgroup")
)

type OneShotMode bool

const (
	OneShotDisabled OneShotMode = false
	OneShotEnabled  OneShotMode = true
)

// New creates a LogStream from the file object located at the absolute path
// `pathname`.  The LogStream will watch `ctx` for a cancellation signal, and
// notify the `wg` when it is Done.  `oneShot` is used for testing and only
// works for regular files that can be seeked.
func New(ctx context.Context, wg *sync.WaitGroup, waker waker.Waker, pathname string, oneShot OneShotMode) (ls LogStream, err error) {
	_, span := logstreamTracer.Start(ctx, "logstream.New")
	defer func() {
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
		}
		span.End()
	}()
	if span.IsRecording() {
		span.SetAttributes(attribute.String("log.path", pathname))
	}
	if wg == nil {
		return nil, ErrNeedsWaitgroup
	}
	u, err := url.Parse(pathname)
	if err != nil {
		return nil, err
	}
	slog.Info("Parsed url", "url", u)

	path := pathname
	switch u.Scheme {
	default:
		slog.Debug("unsupported URL scheme in path pattern, treating as path", "err", ErrUnsupportedURLScheme, "scheme", u.Scheme, "pattern", pathname)
	case "unixgram":
		return newDgramStream(ctx, wg, waker, u.Scheme, u.Path, oneShot)
	case "unix":
		return newSocketStream(ctx, wg, waker, u.Scheme, u.Path, oneShot)
	case "tcp":
		return newSocketStream(ctx, wg, waker, u.Scheme, u.Host, oneShot)
	case "udp":
		return newDgramStream(ctx, wg, waker, u.Scheme, u.Host, oneShot)
	case "", "file":
		path = u.Path
		if u.RawFragment != "" {
			path += "#" + u.RawFragment
		}
	}
	var fi os.FileInfo
	if IsStdinPattern(path) {
		fi, err = os.Stdin.Stat()
		if err != nil {
			logErrors.Add(path, 1)
			return nil, err
		}
		return newFifoStream(ctx, wg, waker, path, fi)
	}
	fi, err = os.Stat(path)
	if err != nil {
		logErrors.Add(path, 1)
		return nil, err
	}
	switch m := fi.Mode(); {
	case m.IsRegular():
		return newFileStream(ctx, wg, waker, path, fi, oneShot)
	case m&os.ModeType == os.ModeNamedPipe:
		return newFifoStream(ctx, wg, waker, path, fi)
	// TODO(jaq): in order to listen on an existing socket filepath, we must unlink and recreate it
	// case m&os.ModeType == os.ModeSocket:
	// 	return newSocketStream(ctx, wg, waker, pathname)
	default:
		return nil, fmt.Errorf("%w: %q", ErrUnsupportedFileType, pathname)
	}
}

func IsStdinPattern(pattern string) bool {
	if pattern == stdinPattern {
		return true
	}
	if pattern == "/dev/stdin" {
		return true
	}
	return false
}
