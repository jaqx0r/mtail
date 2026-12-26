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

type dgramStream struct {
	streamBase

	cancel context.CancelFunc

	scheme  string // Datagram scheme, either "unixgram" or "udp".
	address string // Given name for the underlying socket path on the filesystem or hostport.
}

func newDgramStream(ctx context.Context, wg *sync.WaitGroup, waker waker.Waker, scheme, address string, oneShot OneShotMode) (LogStream, error) {
	if address == "" {
		return nil, ErrEmptySocketAddress
	}
	ctx, cancel := context.WithCancel(ctx)
	ss := &dgramStream{
		cancel:  cancel,
		scheme:  scheme,
		address: address,
		streamBase: streamBase{
			sourcename: fmt.Sprintf("%s://%s", scheme, address),
			lines:      make(chan *logline.LogLine),
		},
	}
	if err := ss.stream(ctx, wg, waker, oneShot); err != nil {
		return nil, err
	}
	return ss, nil
}

// The read buffer size for datagrams.
const datagramReadBufferSize = 131072

func (ds *dgramStream) stream(ctx context.Context, wg *sync.WaitGroup, waker waker.Waker, oneShot OneShotMode) error {
	var lc net.ListenConfig
	c, err := lc.ListenPacket(ctx, ds.scheme, ds.address)
	if err != nil {
		logErrors.Add(ds.address, 1)
		return err
	}
	slog.Debug("opened new datagram socket", "stream", ds.sourcename, "conn", c)
	lr := NewLineReader(ds.sourcename, ds.lines, &dgramConn{c}, datagramReadBufferSize, ds.cancel)
	var total int
	wg.Add(1)
	go func() {
		defer wg.Done()
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		defer cancel()
		defer func() {
			slog.Debug("read total bytes", "stream", ds.sourcename, "total", total)
			slog.Debug("closing connection", "stream", ds.sourcename)
			err := c.Close()
			if err != nil {
				logErrors.Add(ds.address, 1)
				slog.Info("failed to close connection", "stream", ds.sourcename, "err", err)
			}
			logCloses.Add(ds.address, 1)
			lr.Finish(ctx)
			close(ds.lines)
			ds.cancel()
		}()
		SetReadDeadlineOnDone(ctx, c)

		for {
			n, err := lr.ReadAndSend(ctx)
			slog.Debug("read from datagram socket", "stream", ds.sourcename, "bytes", n, "err", err)

			// This is a test-only trick that says if we've already put this
			// logstream in graceful shutdown, then a zero-byte read is
			// equivalent to an "EOF" in connection and file oriented streams.
			if n == 0 {
				if oneShot {
					slog.Debug("exiting because zero byte read and one shot", "stream", ds.sourcename)
					return
				}
				select {
				case <-ctx.Done():
					slog.Debug("exiting because zero byte read after cancellation", "stream", ds.sourcename)
					return
				default:
				}
			}

			if n > 0 {
				total += n

				// No error implies more to read, so restart the loop.
				if err == nil && ctx.Err() == nil {
					continue
				}
			}

			if IsExitableError(err) {
				slog.Debug("exiting, stream has error", "stream", ds.sourcename, "err", err)
				return
			}

			// Yield and wait
			slog.Debug("waiting", "stream", ds.sourcename)
			select {
			case <-ctx.Done():
				// Exit after next read attempt.
				// We may have started waiting here when the stop signal
				// arrives, but since that wait the file may have been
				// written to.  The file is not technically yet at EOF so
				// we need to go back and try one more read.  We'll exit
				// the stream in the zero byte handler above.
				slog.Debug("context cancelled, exiting after next zero byte read", "scheme", ds.scheme, "address", ds.address)
			case <-waker.Wake():
				// sleep until next Wake()
				slog.Debug("wake received", "stream", ds.sourcename)
			}
		}
	}()
	return nil
}

// dgramConn wraps a PacketConn to add a Read method.
type dgramConn struct {
	net.PacketConn
}

// Read satisfies io.Reader
func (d *dgramConn) Read(p []byte) (count int, err error) {
	count, _, err = d.ReadFrom(p)
	return
}
