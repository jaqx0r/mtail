// Copyright 2021 Google Inc. All Rights Reserved.
// This file is available under the Apache license.

package testutil

import (
	"log/slog"
	"testing"
	"time"

	"github.com/jaqx0r/mtail/internal/telemetry"
)

// TestGetTelemetry fetches the telemetry counter or gauge `name`.
func TestGetTelemetry(tb testing.TB, name string) telemetry.IntMetric {
	tb.Helper()
	if c := telemetry.GetCounter(name); c != nil {
		slog.Info("Var", "name", name, "value", c)
		return c
	}
	g := telemetry.GetGauge(name)
	slog.Info("Var", "name", name, "value", g)
	return g
}

const defaultDoOrTimeoutDeadline = 10 * time.Second

// ExpectTelemetryDeltaWithDeadline returns a deferrable function which tests if the telemetry counter with name has changed by delta within the given deadline, once the function begins. Before returning, it fetches the original value for comparison.
func ExpectTelemetryDeltaWithDeadline(tb testing.TB, name string, want int64) func() {
	tb.Helper()
	deadline := defaultDoOrTimeoutDeadline
	start := TestGetTelemetry(tb, name).Value()
	check := func() (bool, error) {
		tb.Helper()
		now := TestGetTelemetry(tb, name).Value()
		slog.Info("now", "time", now)
		return now-start == want, nil
	}
	return func() {
		tb.Helper()
		ok, err := DoOrTimeout(check, deadline, 10*time.Millisecond)
		FatalIfErr(tb, err)
		if !ok {
			now := TestGetTelemetry(tb, name).Value()
			tb.Errorf("Did not see %s have delta by deadline: got %v - %v = %d, want %d", name, now, start, now-start, want)
		}
	}
}

// ExpectMapTelemetryDeltaWithDeadline returns a deferrable function which tests if the telemetry labeled counter with name and key has changed by delta within the given deadline, once the function begins. Before returning, it fetches the original value for comparison.
func ExpectMapTelemetryDeltaWithDeadline(tb testing.TB, name, key string, want int64) func() {
	tb.Helper()
	deadline := defaultDoOrTimeoutDeadline
	lc := telemetry.GetLabeledCounter(name)
	start := lc.Get(key)
	check := func() (bool, error) {
		tb.Helper()
		now := lc.Get(key)
		return now-start == want, nil
	}
	return func() {
		tb.Helper()
		ok, err := DoOrTimeout(check, deadline, 10*time.Millisecond)
		FatalIfErr(tb, err)
		if !ok {
			now := lc.Get(key)
			tb.Errorf("Did not see %s[%s] have delta by deadline: got %v - %v = %d, want %d", name, key, now, start, now-start, want)
		}
	}
}
