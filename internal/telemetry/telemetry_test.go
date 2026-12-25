// Copyright 2026 The mtail Authors. All Rights Reserved.
// This file is available under the Apache license.

package telemetry

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
)

func TestCounterAndLabeledCounter(t *testing.T) {
	c := NewCounter("test_telemetry_counter", "test counter")
	c.Reset()
	c.Add(3)
	if got := c.Value(); got != 3 {
		t.Fatalf("Counter.Value() = %d, want 3", got)
	}
	if got := GetCounter("test_telemetry_counter"); got != c {
		t.Fatalf("GetCounter returned unexpected counter")
	}

	g := NewGauge("test_telemetry_gauge", "test gauge")
	g.Set(5)
	g.Add(-2)
	if got := g.Value(); got != 3 {
		t.Fatalf("Gauge.Value() = %d, want 3", got)
	}
	if got := GetGauge("test_telemetry_gauge"); got != g {
		t.Fatalf("GetGauge returned unexpected gauge")
	}

	lc := NewLabeledCounter("test_telemetry_labeled", "test labeled", "label")
	lc.Reset()
	lc.Add("a", 2)
	lc.Add("a", 5)
	lc.Add("b", 1)
	if got := lc.Get("a"); got != 7 {
		t.Fatalf("LabeledCounter.Get(a) = %d, want 7", got)
	}
	if got := lc.Get("missing"); got != 0 {
		t.Fatalf("LabeledCounter.Get(missing) = %d, want 0", got)
	}

	// Verify DebugVarsHandler emits valid JSON containing our counters.
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/debug/vars", nil)
	DebugVarsHandler().ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("DebugVarsHandler status = %d, want 200", rr.Code)
	}
	var parsed map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &parsed); err != nil {
		t.Fatalf("DebugVarsHandler produced invalid JSON: %v", err)
	}
	if parsed["test_telemetry_counter"] != float64(3) {
		t.Fatalf("debug/vars test_telemetry_counter = %v, want 3", parsed["test_telemetry_counter"])
	}

	// Verify Prometheus collector exports the counter with derived desc.
	reg := prometheus.NewRegistry()
	reg.MustRegister(NewPrometheusCollector("test_telemetry_counter", "test_telemetry_gauge", "test_telemetry_labeled"))
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatalf("Gather failed: %v", err)
	}
	if len(mfs) != 3 {
		t.Fatalf("got %d metric families, want 3: %+v", len(mfs), mfs)
	}
	gotNames := make(map[string]string, len(mfs))
	for _, mf := range mfs {
		gotNames[mf.GetName()] = mf.GetHelp()
	}
	for name, wantHelp := range map[string]string{
		"test_telemetry_counter": "test counter",
		"test_telemetry_gauge":   "test gauge",
		"test_telemetry_labeled": "test labeled",
	} {
		if gotHelp, ok := gotNames[name]; !ok {
			t.Fatalf("missing metric family %q in %+v", name, mfs)
		} else if gotHelp != wantHelp {
			t.Fatalf("metric %q help = %q, want %q", name, gotHelp, wantHelp)
		}
	}

	// Verify zero-arg NewPrometheusCollector exports all registered metrics.
	allReg := prometheus.NewRegistry()
	allReg.MustRegister(NewPrometheusCollector())
	allMFs, err := allReg.Gather()
	if err != nil {
		t.Fatalf("allReg.Gather failed: %v", err)
	}
	if len(allMFs) < 3 {
		t.Fatalf("got %d metric families from zero-arg collector, want at least 3", len(allMFs))
	}
}
