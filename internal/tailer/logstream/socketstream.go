// Copyright 2020 Google Inc. All Rights Reserved.
// This file is available under the Apache license.

package logstream

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"sync"

	"github.com/jaqx0r/mtail/internal/logline"
	"github.com/jaqx0r/mtail/internal/waker"
)

type socketStream struct {
	streamBase

	cancel context.CancelFunc

	oneShot OneShotMode
	scheme  string // URL Scheme to listen with, either tcp or unix
	address string // Given name for the underlying socket path on the filesystem or host/port.
}

func newSocketStream(ctx context.Context, wg *sync.WaitGroup, waker waker.Waker, scheme, address string, oneShot OneShotMode) (LogStream, error) {
	if address == "" {
		return nil, ErrEmptySocketAddress
	}
	ctx, cancel := context.WithCancel(ctx)
	ss := &socketStream{
		cancel:  cancel,
		oneShot: oneShot,
		scheme:  scheme,
		address: address,
		streamBase: streamBase{
			sourcename: fmt.Sprintf("%s://%s", scheme, address),
			lines:      make(chan *logline.LogLine),
		},
	}

	if err := ss.stream(ctx, wg, waker); err != nil {
		return nil, err
	}
	return ss, nil
}

// stream starts goroutines to read data from the stream socket, until Stop is called or the context is cancelled.
func (ss *socketStream) stream(ctx context.Context, wg *sync.WaitGroup, waker waker.Waker) error {
	var lc net.ListenConfig
	l, err := lc.Listen(ctx, ss.scheme, ss.address)
	if err != nil {
		logErrors.Add(ss.address, 1)
		return err
	}
	slog.Debug("opened new socket listener", "stream", ss.sourcename, "listener", l)

	// signals when a connection has been opened
	started := make(chan struct{})
	// tracks connection handling routines
	var connWg sync.WaitGroup

	// Set up for shutdown
	wg.Add(1)
	go func() {
		defer wg.Done()
		// If oneshot, wait only for the one conn handler to start, otherwise
		// wait for context Done or stopChan.
		<-started
		if !ss.oneShot {
			<-ctx.Done()
		}
		slog.Debug("closing listener", "stream", ss.sourcename)
		err := l.Close()
		if err != nil {
			slog.Info("failed to close listener", "stream", ss.sourcename, "err", err)
		}
		connWg.Wait()
		close(ss.lines)
	}()

	var connOnce sync.Once

	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			c, err := l.Accept()
			if err != nil {
				slog.Info("accept error", "stream", ss.sourcename, "err", err)
				return
			}
			slog.Debug("got new conn", "stream", ss.sourcename, "conn", c)
			connWg.Add(1)
			go ss.handleConn(ctx, &connWg, waker, c)
			connOnce.Do(func() { close(started) })
			if ss.oneShot {
				slog.Info("oneshot mode, exiting accept loop", "stream", ss.sourcename)
				return
			}
		}
	}()

	return nil
}

func (ss *socketStream) handleConn(ctx context.Context, wg *sync.WaitGroup, waker waker.Waker, c net.Conn) {
	defer wg.Done()

	lr := NewLineReader(ss.sourcename, ss.lines, c, defaultReadBufferSize, ss.cancel)
	var total int
	defer func() {
		slog.Debug("read total bytes from conn", "stream", ss.sourcename, "total", total, "conn", c)
		slog.Debug("closing connection", "stream", ss.sourcename, "conn", c)
		err := c.Close()
		if err != nil {
			logErrors.Add(ss.address, 1)
			slog.Info("failed to close connection", "stream", ss.sourcename, "err", err)
		}
		lr.Finish(ctx)
		logCloses.Add(ss.address, 1)
	}()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	SetReadDeadlineOnDone(ctx, c)

	for {
		n, err := lr.ReadAndSend(ctx)
		slog.Debug("read from socket", "stream", ss.sourcename, "bytes", n, "err", err)

		if n > 0 {
			total += n

			// No error implies more to read, so restart the loop.
			if err == nil && ctx.Err() == nil {
				continue
			}
		}

		if IsExitableError(err) {
			slog.Debug("exiting, conn has error", "stream", ss.sourcename, "err", err)
			return
		}

		// Yield and wait
		slog.Debug("waiting", "stream", ss.sourcename)
		select {
		case <-ctx.Done():
			// Exit after next read attempt.
			slog.Debug("context cancelled, exiting after next read timeout", "scheme", ss.scheme, "address", ss.address)
		case <-waker.Wake():
			// sleep until next Wake()
			slog.Debug("wake received", "stream", ss.sourcename)
		}
	}
}
