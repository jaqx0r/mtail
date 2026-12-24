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

// Counter is an atomic int64 metric backed by sync/atomic so hot-path updates
// have no OpenTelemetry attribute-encoding overhead.
type Counter struct {
	name   string
	desc   string
	upDown bool
	v      atomic.Int64
}

func (c *Counter) Add(delta int64) { c.v.Add(delta) }
func (c *Counter) Set(val int64)   { c.v.Store(val) }
func (c *Counter) Value() int64    { return c.v.Load() }
func (c *Counter) String() string  { return strconv.FormatInt(c.v.Load(), 10) }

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

// NewUpDownCounter registers and returns a non-monotonic Counter (gauge-like).
func NewUpDownCounter(name, desc string) *Counter {
	regMu.Lock()
	defer regMu.Unlock()
	if existing, ok := counters[name]; ok {
		return existing
	}
	c := &Counter{name: name, desc: desc, upDown: true}
	counters[name] = c
	return c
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
	lcs := make([]*LabeledCounter, 0, len(labeledCounters))
	for _, lc := range labeledCounters {
		lcs = append(lcs, lc)
	}
	regMu.RUnlock()

	obs := make([]metric.Observable, 0, len(cs)+len(lcs))
	type counterBinding struct {
		c *Counter
		i metric.Int64Observable
	}
	var cBindings []counterBinding
	for _, c := range cs {
		if c.upDown {
			inst, err := meter.Int64ObservableUpDownCounter(c.name, metric.WithDescription(c.desc))
			if err != nil {
				return nil, err
			}
			obs = append(obs, inst)
			cBindings = append(cBindings, counterBinding{c: c, i: inst})
		} else {
			inst, err := meter.Int64ObservableCounter(c.name, metric.WithDescription(c.desc))
			if err != nil {
				return nil, err
			}
			obs = append(obs, inst)
			cBindings = append(cBindings, counterBinding{c: c, i: inst})
		}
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
		for _, b := range cBindings {
			o.ObserveInt64(b.i, b.c.Value())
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
	descs map[string]*prometheus.Desc
}

// NewPrometheusCollector returns a prometheus.Collector exposing the metrics
// listed in descs from the telemetry registry.
func NewPrometheusCollector(descs map[string]*prometheus.Desc) prometheus.Collector {
	return &prometheusCollector{descs: descs}
}

func (p *prometheusCollector) Describe(ch chan<- *prometheus.Desc) {
	for _, d := range p.descs {
		ch <- d
	}
}

func (p *prometheusCollector) Collect(ch chan<- prometheus.Metric) {
	regMu.RLock()
	defer regMu.RUnlock()
	for name, desc := range p.descs {
		if c, ok := counters[name]; ok {
			ch <- prometheus.MustNewConstMetric(desc, prometheus.CounterValue, float64(c.Value()))
			continue
		}
		if lc, ok := labeledCounters[name]; ok {
			lc.Range(func(label string, value int64) {
				ch <- prometheus.MustNewConstMetric(desc, prometheus.CounterValue, float64(value), label)
			})
		}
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
