// Copyright 2019 Google Inc. All Rights Reserved.
// This file is available under the Apache license.

package mtail

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/jaqx0r/mtail/internal/metrics"
	"github.com/jaqx0r/mtail/internal/metrics/datum"
	"github.com/jaqx0r/mtail/internal/telemetry"
	"github.com/jaqx0r/mtail/internal/testutil"
	"github.com/jaqx0r/mtail/internal/waker"
)

const defaultDoOrTimeoutDeadline = 10 * time.Second

type TestServer struct {
	*Server

	streamWaker waker.Waker // for idle logstreams; others are polled explicitly in PollWatched
	// AwakenLogStreams wakes n log streams.  This acts as a barrier method,
	// synchronising the logstreams and the test.
	AwakenLogStreams waker.WakeFunc

	patternWaker waker.Waker // polling for new glob pattern matches
	// AwakenPatternPollers wakes n pattern pollers.  This acts as a barrier
	// method, synchronising the pattern poll with the test.
	AwakenPatternPollers waker.WakeFunc // the glob awakens

	tb testing.TB

	cancel context.CancelFunc

	// Set this to change the poll deadline when using DoOrTimeout within this TestServer.
	DoOrTimeoutDeadline time.Duration
}

// TestMakeServer makes a new TestServer for use in tests, but does not start
// the server.  If an error occurs during creation, a testing.Fatal is issued.
func TestMakeServer(tb testing.TB, patternWakers int, streamWakers int, options ...Option) *TestServer {
	tb.Helper()

	// Reset counters when running multiple tests.  Tests that use telemetry
	// helpers cannot be made parallel.
	slog.Info("resetting counters")
	telemetry.GetCounter("lines_total").Reset()
	telemetry.GetGauge("log_count").Set(0)
	telemetry.GetLabeledCounter("log_lines_total").Reset()
	telemetry.GetLabeledCounter("log_opens_total").Reset()
	telemetry.GetLabeledCounter("log_closes_total").Reset()
	telemetry.GetLabeledCounter("file_truncates_total").Reset()
	telemetry.GetLabeledCounter("prog_loads_total").Reset()
	telemetry.GetLabeledCounter("prog_lines_total").Reset()

	ctx, cancel := context.WithCancel(context.Background())
	ts := &TestServer{
		tb:     tb,
		cancel: cancel,
	}
	if streamWakers == 0 {
		ts.streamWaker = waker.NewTestAlways()
		ts.AwakenLogStreams = func(int, int) {}
	} else {
		ts.streamWaker, ts.AwakenLogStreams = waker.NewTest(ctx, streamWakers, "streams")
	}
	ts.patternWaker, ts.AwakenPatternPollers = waker.NewTest(ctx, patternWakers, "patterns")
	options = append(options,
		LogstreamPollWaker(ts.streamWaker),
		LogPatternPollWaker(ts.patternWaker),
	)
	var err error
	ts.Server, err = New(ctx, metrics.NewStore(), options...)
	testutil.FatalIfErr(tb, err)
	return ts
}

// TestStartServer creates a new TestServer and starts it running, registering
// its shutdown with tb.Cleanup.  `patternWakers` indicates the number of
// expected pattern wakers to wait for at this moment; usually 1 because the
// test server is started with a `LogPathPattern`.  `streamWakers` indicates
// the number of expected stream wakers to wait for at this moment.  The value
// of this parameter should be the number of log files created in test
// (e.g. with `testutil.TestOpenFile`) before invoking this function.
func TestStartServer(tb testing.TB, patternWakers int, streamWakers int, options ...Option) *TestServer {
	tb.Helper()
	ts := TestMakeServer(tb, patternWakers, streamWakers, options...)
	ts.tb.Cleanup(ts.Start())
	return ts
}

// Start starts the TestServer and returns a stop function.
func (ts *TestServer) Start() func() {
	ts.tb.Helper()
	errc := make(chan error, 1)
	go func() {
		err := ts.Run()
		errc <- err
	}()
	select {
	case err := <-errc:
		testutil.FatalIfErr(ts.tb, err)
		return func() {
			ts.cancel()
		}
	case <-ts.ready:
	}

	return func() {
		ts.cancel()

		select {
		case err := <-errc:
			testutil.FatalIfErr(ts.tb, err)
		case <-time.After(6 * time.Second):
			buf := make([]byte, 1<<16)
			n := runtime.Stack(buf, true)
			fmt.Fprintf(os.Stderr, "%s", buf[0:n])
			ts.tb.Fatal("timeout waiting for shutdown")
		}
	}
}

func (ts *TestServer) LoadAllPrograms() {
	ts.tb.Helper()
	slog.Info("TestServer reloading programs")
	if err := ts.r.LoadAllPrograms(); err != nil {
		slog.Info("failed to reload programs", "err", err)
		ts.tb.Log(err)
	}
}

// GetTelemetry is a helper function on TestServer that acts like TestGetTelemetry.
func (ts *TestServer) GetTelemetry(name string) telemetry.IntMetric {
	ts.tb.Helper()
	return testutil.TestGetTelemetry(ts.tb, name)
}

// ExpectTelemetryDeltaWithDeadline returns a deferrable function which tests if the telemetry metric with name has changed by delta within the given deadline, once the function begins.  Before returning, it fetches the original value for comparison.
func (ts *TestServer) ExpectTelemetryDeltaWithDeadline(name string, want int64) func() {
	ts.tb.Helper()
	return testutil.ExpectTelemetryDeltaWithDeadline(ts.tb, name, want)
}

// ExpectMapTelemetryDeltaWithDeadline returns a deferrable function which tests if the telemetry labeled counter with name and key has changed by delta within the given deadline, once the function begins.  Before returning, it fetches the original value for comparison.
func (ts *TestServer) ExpectMapTelemetryDeltaWithDeadline(name, key string, want int64) func() {
	ts.tb.Helper()
	return testutil.ExpectMapTelemetryDeltaWithDeadline(ts.tb, name, key, want)
}

// GetProgramMetric fetches the datum of the program metric name.
func (ts *TestServer) GetProgramMetric(name, prog string) datum.Datum {
	ts.tb.Helper()
	m := ts.store.FindMetricOrNil(name, prog)
	if m == nil {
		ts.tb.Fatalf("Unexpected metric store content, got nil instead of %s %s", name, prog)
		return nil
	}
	d, derr := m.GetDatum()
	testutil.FatalIfErr(ts.tb, derr)
	return d
}

// ExpectProgMetricDeltaWithDeadline tests that a given program metric increases by want within the deadline.  It assumes that the named metric is an Int type datum.Datum.
func (ts *TestServer) ExpectProgMetricDeltaWithDeadline(name, prog string, want int64) func() {
	ts.tb.Helper()
	deadline := ts.DoOrTimeoutDeadline
	if deadline == 0 {
		deadline = defaultDoOrTimeoutDeadline
	}
	start := datum.GetInt(ts.GetProgramMetric(name, prog))
	check := func() (bool, error) {
		ts.tb.Helper()
		now := datum.GetInt(ts.GetProgramMetric(name, prog))
		return now-start == want, nil
	}
	return func() {
		ts.tb.Helper()
		ok, err := testutil.DoOrTimeout(check, deadline, 10*time.Millisecond)
		if err != nil {
			ts.tb.Fatal(err)
		}
		if !ok {
			now := datum.GetInt(ts.GetProgramMetric(name, prog))
			delta := now - start
			ts.tb.Errorf("Did not see %s have delta by deadline: got %v - %v = %d, want %d", name, now, start, delta, want)
		}
	}
}
