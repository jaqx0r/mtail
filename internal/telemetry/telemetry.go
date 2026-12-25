// Copyright 2026 The mtail Authors. All Rights Reserved.
// This file is available under the Apache license.

// Package telemetry provides low-overhead atomic internal metrics that are
// exported via OpenTelemetry observable instruments, Prometheus, and /debug/vars.
package telemetry

import (
	"context"
	"encoding/json"
	"expvar"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/prometheus/client_golang/prometheus"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// IntMetric is implemented by Counter and Gauge.
type IntMetric interface {
	Value() int64
}

// Counter is an atomic int64 monotonic counter backed by sync/atomic so
// hot-path updates have no OpenTelemetry attribute-encoding overhead.
type Counter struct {
	name string
	desc string
	v    atomic.Int64
}

func (c *Counter) Add(delta int64) { c.v.Add(delta) }
func (c *Counter) Reset()          { c.v.Store(0) }
func (c *Counter) Value() int64    { return c.v.Load() }
func (c *Counter) String() string  { return strconv.FormatInt(c.v.Load(), 10) }

// Gauge is an atomic int64 gauge backed by sync/atomic so hot-path updates
// have no OpenTelemetry attribute-encoding overhead.
type Gauge struct {
	name string
	desc string
	v    atomic.Int64
}

func (g *Gauge) Add(delta int64) { g.v.Add(delta) }
func (g *Gauge) Set(val int64)   { g.v.Store(val) }
func (g *Gauge) Value() int64    { return g.v.Load() }
func (g *Gauge) String() string  { return strconv.FormatInt(g.v.Load(), 10) }

// LabeledCounter is a map of string label value to atomic int64 counter.
type LabeledCounter struct {
	name     string
	desc     string
	labelKey string
	m        sync.Map // map[string]*atomic.Int64
}

func (lc *LabeledCounter) Add(label string, delta int64) {
	if p, ok := lc.m.Load(label); ok {
		p.(*atomic.Int64).Add(delta)
		return
	}
	v := &atomic.Int64{}
	actual, _ := lc.m.LoadOrStore(label, v)
	actual.(*atomic.Int64).Add(delta)
}

func (lc *LabeledCounter) Get(label string) int64 {
	if p, ok := lc.m.Load(label); ok {
		return p.(*atomic.Int64).Load()
	}
	return 0
}

func (lc *LabeledCounter) Range(fn func(label string, value int64)) {
	lc.m.Range(func(k, v any) bool {
		fn(k.(string), v.(*atomic.Int64).Load())
		return true
	})
}

func (lc *LabeledCounter) Reset() {
	lc.m.Range(func(k, _ any) bool {
		lc.m.Delete(k)
		return true
	})
}

func (lc *LabeledCounter) String() string {
	var b strings.Builder
	b.WriteByte('{')
	first := true
	lc.Range(func(label string, val int64) {
		if !first {
			b.WriteString(", ")
		}
		first = false
		fmt.Fprintf(&b, "%q: %d", label, val)
	})
	b.WriteByte('}')
	return b.String()
}

var (
	regMu           sync.RWMutex
	counters        = map[string]*Counter{}
	gauges          = map[string]*Gauge{}
	labeledCounters = map[string]*LabeledCounter{}
)

// NewCounter registers and returns a monotonic Counter.
func NewCounter(name, desc string) *Counter {
	regMu.Lock()
	defer regMu.Unlock()
	if existing, ok := counters[name]; ok {
		return existing
	}
	c := &Counter{name: name, desc: desc}
	counters[name] = c
	return c
}

// NewGauge registers and returns a Gauge.
func NewGauge(name, desc string) *Gauge {
	regMu.Lock()
	defer regMu.Unlock()
	if existing, ok := gauges[name]; ok {
		return existing
	}
	g := &Gauge{name: name, desc: desc}
	gauges[name] = g
	return g
}

// NewLabeledCounter registers and returns a LabeledCounter keyed by labelKey.
func NewLabeledCounter(name, desc, labelKey string) *LabeledCounter {
	regMu.Lock()
	defer regMu.Unlock()
	if existing, ok := labeledCounters[name]; ok {
		return existing
	}
	lc := &LabeledCounter{name: name, desc: desc, labelKey: labelKey}
	labeledCounters[name] = lc
	return lc
}

// GetCounter looks up a registered Counter by name.
func GetCounter(name string) *Counter {
	regMu.RLock()
	defer regMu.RUnlock()
	return counters[name]
}

// GetGauge looks up a registered Gauge by name.
func GetGauge(name string) *Gauge {
	regMu.RLock()
	defer regMu.RUnlock()
	return gauges[name]
}

// GetLabeledCounter looks up a registered LabeledCounter by name.
func GetLabeledCounter(name string) *LabeledCounter {
	regMu.RLock()
	defer regMu.RUnlock()
	return labeledCounters[name]
}

// RegisterOTel registers all known internal metrics as OpenTelemetry observable
// instruments on meter.
func RegisterOTel(meter metric.Meter) (metric.Registration, error) {
	regMu.RLock()
	cs := make([]*Counter, 0, len(counters))
	for _, c := range counters {
		cs = append(cs, c)
	}
	gs := make([]*Gauge, 0, len(gauges))
	for _, g := range gauges {
		gs = append(gs, g)
	}
	lcs := make([]*LabeledCounter, 0, len(labeledCounters))
	for _, lc := range labeledCounters {
		lcs = append(lcs, lc)
	}
	regMu.RUnlock()

	obs := make([]metric.Observable, 0, len(cs)+len(gs)+len(lcs))
	type intBinding struct {
		m IntMetric
		i metric.Int64Observable
	}
	var bindings []intBinding
	for _, c := range cs {
		inst, err := meter.Int64ObservableCounter(c.name, metric.WithDescription(c.desc))
		if err != nil {
			return nil, err
		}
		obs = append(obs, inst)
		bindings = append(bindings, intBinding{m: c, i: inst})
	}
	for _, g := range gs {
		inst, err := meter.Int64ObservableGauge(g.name, metric.WithDescription(g.desc))
		if err != nil {
			return nil, err
		}
		obs = append(obs, inst)
		bindings = append(bindings, intBinding{m: g, i: inst})
	}

	type labeledBinding struct {
		lc *LabeledCounter
		i  metric.Int64ObservableCounter
	}
	var lcBindings []labeledBinding
	for _, lc := range lcs {
		inst, err := meter.Int64ObservableCounter(lc.name, metric.WithDescription(lc.desc))
		if err != nil {
			return nil, err
		}
		obs = append(obs, inst)
		lcBindings = append(lcBindings, labeledBinding{lc: lc, i: inst})
	}

	return meter.RegisterCallback(func(_ context.Context, o metric.Observer) error {
		for _, b := range bindings {
			o.ObserveInt64(b.i, b.m.Value())
		}
		for _, b := range lcBindings {
			b.lc.Range(func(label string, value int64) {
				o.ObserveInt64(b.i, value, metric.WithAttributes(attribute.String(b.lc.labelKey, label)))
			})
		}
		return nil
	}, obs...)
}

type prometheusCollector struct {
	names []string
}

// NewPrometheusCollector returns a prometheus.Collector exposing metrics from
// the telemetry registry. If names are provided, only those metrics are
// exported; otherwise all registered metrics are exported.
// Descriptions and label keys are derived directly from the registry.
func NewPrometheusCollector(names ...string) prometheus.Collector {
	if len(names) == 0 {
		return &prometheusCollector{}
	}
	cp := make([]string, len(names))
	copy(cp, names)
	return &prometheusCollector{names: cp}
}

func (p *prometheusCollector) Describe(ch chan<- *prometheus.Desc) {
	regMu.RLock()
	defer regMu.RUnlock()
	if len(p.names) == 0 {
		for _, c := range counters {
			ch <- prometheus.NewDesc(c.name, c.desc, nil, nil)
		}
		for _, g := range gauges {
			ch <- prometheus.NewDesc(g.name, g.desc, nil, nil)
		}
		for _, lc := range labeledCounters {
			ch <- prometheus.NewDesc(lc.name, lc.desc, []string{lc.labelKey}, nil)
		}
		return
	}
	for _, name := range p.names {
		if c, ok := counters[name]; ok {
			ch <- prometheus.NewDesc(c.name, c.desc, nil, nil)
			continue
		}
		if g, ok := gauges[name]; ok {
			ch <- prometheus.NewDesc(g.name, g.desc, nil, nil)
			continue
		}
		if lc, ok := labeledCounters[name]; ok {
			ch <- prometheus.NewDesc(lc.name, lc.desc, []string{lc.labelKey}, nil)
		}
	}
}

func (p *prometheusCollector) Collect(ch chan<- prometheus.Metric) {
	regMu.RLock()
	defer regMu.RUnlock()
	collectOne := func(name string) {
		if c, ok := counters[name]; ok {
			desc := prometheus.NewDesc(c.name, c.desc, nil, nil)
			ch <- prometheus.MustNewConstMetric(desc, prometheus.CounterValue, float64(c.Value()))
			return
		}
		if g, ok := gauges[name]; ok {
			desc := prometheus.NewDesc(g.name, g.desc, nil, nil)
			ch <- prometheus.MustNewConstMetric(desc, prometheus.GaugeValue, float64(g.Value()))
			return
		}
		if lc, ok := labeledCounters[name]; ok {
			desc := prometheus.NewDesc(lc.name, lc.desc, []string{lc.labelKey}, nil)
			lc.Range(func(label string, value int64) {
				ch <- prometheus.MustNewConstMetric(desc, prometheus.CounterValue, float64(value), label)
			})
		}
	}
	if len(p.names) == 0 {
		for name := range counters {
			collectOne(name)
		}
		for name := range gauges {
			collectOne(name)
		}
		for name := range labeledCounters {
			collectOne(name)
		}
		return
	}
	for _, name := range p.names {
		collectOne(name)
	}
}

// DebugVarsHandler serves /debug/vars as JSON containing both standard expvar
// runtime entries (cmdline, memstats) and all registered telemetry metrics.
func DebugVarsHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		entries := make(map[string]json.RawMessage)
		expvar.Do(func(kv expvar.KeyValue) {
			entries[kv.Key] = json.RawMessage(kv.Value.String())
		})
		regMu.RLock()
		for name, c := range counters {
			entries[name] = json.RawMessage(c.String())
		}
		for name, g := range gauges {
			entries[name] = json.RawMessage(g.String())
		}
		for name, lc := range labeledCounters {
			entries[name] = json.RawMessage(lc.String())
		}
		regMu.RUnlock()

		keys := make([]string, 0, len(entries))
		for k := range entries {
			keys = append(keys, k)
		}
		sort.Strings(keys)

		var b strings.Builder
		b.WriteString("{\n")
		for i, k := range keys {
			if i > 0 {
				b.WriteString(",\n")
			}
			fmt.Fprintf(&b, "%q: %s", k, entries[k])
		}
		b.WriteString("\n}\n")
		_, _ = w.Write([]byte(b.String()))
	})
}
