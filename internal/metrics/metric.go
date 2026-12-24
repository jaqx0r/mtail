// Copyright 2011 Google Inc. All Rights Reserved.
// This file is available under the Apache license.

// Package metrics provides storage for metrics being recorded by mtail
// programs.
package metrics

import (
	"container/heap"
	"encoding/json"
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/golang/glog"
	"github.com/jaqx0r/mtail/internal/metrics/datum"
	"github.com/pkg/errors"
)

// Kind enumerates the types of metrics supported.
type Kind int

const (
	_ Kind = iota

	// Counter is a monotonically nondecreasing metric.
	Counter

	// Gauge is a Kind that can take on any value, and may be set
	// discontinuously from its previous value.
	Gauge

	// Timer is a specialisation of Gauge that can be used to store time
	// intervals, such as latency and durations.  It enables certain behaviour
	// in exporters that handle time intervals such as StatsD.
	Timer

	// Text is a special metric type for free text, usually for operating as a 'hidden' metric, as often these values cannot be exported.
	Text

	// Histogram is a Kind that observes a value and stores the value
	// in a bucket.
	Histogram

	endKind // end of enumeration for testing
)

func (m Kind) String() string {
	switch m {
	case Counter:
		return "Counter"
	case Gauge:
		return "Gauge"
	case Timer:
		return "Timer"
	case Text:
		return "Text"
	case Histogram:
		return "Histogram"
	}
	return "Unknown"
}

// Generate implements the quick.Generator interface for Kind.
func (Kind) Generate(rand *rand.Rand, _ int) reflect.Value {
	return reflect.ValueOf(Kind(rand.Intn(int(endKind))))
}

// LabelValue is an object that names a Datum value with a list of label
// strings.
type LabelValue struct {
	Labels []string `json:",omitempty"`
	Value  datum.Datum
	// After this time of inactivity, the LabelValue is removed from the metric.
	Expiry time.Duration `json:",omitempty"`

	sliceIdx int   // 0-based index in Metric.LabelValues
	heapPos  int   // 1-based index in Metric.oldestHeap (0 = not in heap)
	heapTS   int64 // datum timestamp (UnixNano) recorded in Metric.oldestHeap
}

type backwardTimeFlagger interface {
	SetBackwardTimeFlag(*atomic.Bool)
}

// oldestHeap is a min-heap of *LabelValue ordered by heapTS (Unix nanoseconds).
type oldestHeap []*LabelValue

func (h oldestHeap) Len() int           { return len(h) }
func (h oldestHeap) Less(i, j int) bool { return h[i].heapTS < h[j].heapTS }
func (h oldestHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].heapPos = i + 1
	h[j].heapPos = j + 1
}

func (h *oldestHeap) Push(x any) {
	lv := x.(*LabelValue)
	lv.heapPos = len(*h) + 1
	*h = append(*h, lv)
}

func (h *oldestHeap) Pop() any {
	old := *h
	n := len(old)
	lv := old[n-1]
	old[n-1] = nil
	lv.heapPos = 0
	*h = old[:n-1]
	return lv
}

// Metric is an object that describes a metric, with its name, the creator and
// owner program name, its Kind, a sequence of Keys that may be used to
// add dimension to the metric, and a list of LabelValues that contain data for
// labels in each dimension of the Keys.
type Metric struct {
	sync.RWMutex
	Name           string // Name
	Program        string // Instantiating program
	Kind           Kind
	Type           Type
	Hidden         bool          `json:",omitempty"`
	Keys           []string      `json:",omitempty"`
	LabelValues    []*LabelValue `json:",omitempty"`
	labelValuesMap map[string]*LabelValue
	oldestHeap     oldestHeap
	heapDirty      atomic.Bool
	Source         string        `json:",omitempty"`
	Buckets        []datum.Range `json:",omitempty"`
	Limit          int           `json:",omitempty"`
}

// NewMetric returns a new empty metric of dimension len(keys).
func NewMetric(name string, prog string, kind Kind, typ Type, keys ...string) *Metric {
	m := newMetric(len(keys))
	m.Name = name
	m.Program = prog
	m.Kind = kind
	m.Type = typ
	copy(m.Keys, keys)
	return m
}

// newMetric returns a new empty Metric.
func newMetric(keyLen int) *Metric {
	return &Metric{
		Keys:           make([]string, keyLen),
		LabelValues:    make([]*LabelValue, 0),
		labelValuesMap: make(map[string]*LabelValue),
	}
}

// MarshalJSON returns a JSON encoding of the Metric.  It holds the read lock so
// that the LabelValues slice is read consistently while another goroutine may
// be appending a new label value under the write lock.
func (m *Metric) MarshalJSON() ([]byte, error) {
	m.RLock()
	defer m.RUnlock()
	// alias drops Metric's methods (including this one) to avoid recursion while
	// keeping the exact same field layout and json tags.
	type alias Metric
	return json.Marshal((*alias)(m))
}

// buildLabelValueKey returns a unique key for the given labels.
func buildLabelValueKey(labels []string) string {
	var buf strings.Builder
	for i := 0; i < len(labels); i++ {
		rs := strings.ReplaceAll(labels[i], "-", "\\-")
		buf.WriteString(rs)
		buf.WriteString("-")
	}
	return buf.String()
}

func (m *Metric) AppendLabelValue(lv *LabelValue) error {
	if len(lv.Labels) != len(m.Keys) {
		return errors.Errorf("Label values requested (%q) not same length as keys for metric %v", lv.Labels, m)
	}
	lv.sliceIdx = len(m.LabelValues)
	m.LabelValues = append(m.LabelValues, lv)
	k := buildLabelValueKey(lv.Labels)
	m.labelValuesMap[k] = lv
	if m.Limit > 0 {
		if lv.Value != nil {
			if f, ok := lv.Value.(backwardTimeFlagger); ok {
				f.SetBackwardTimeFlag(&m.heapDirty)
			}
			lv.heapTS = lv.Value.TimeUTC().UnixNano()
		}
		if len(m.oldestHeap) == len(m.LabelValues)-1 {
			heap.Push(&m.oldestHeap, lv)
		}
	}
	return nil
}

func (m *Metric) FindLabelValueOrNil(labelvalues []string) *LabelValue {
	k := buildLabelValueKey(labelvalues)
	lv, ok := m.labelValuesMap[k]
	if ok {
		return lv
	}
	return nil
}

// GetDatum returns the datum named by a sequence of string label values from a
// Metric.  If the sequence of label values does not yet exist, it is created.
func (m *Metric) GetDatum(labelvalues ...string) (d datum.Datum, err error) {
	if len(labelvalues) != len(m.Keys) {
		return nil, errors.Errorf("Label values requested (%q) not same length as keys for metric %v", labelvalues, m)
	}
	m.Lock()
	defer m.Unlock()
	if lv := m.FindLabelValueOrNil(labelvalues); lv != nil {
		d = lv.Value
	} else {
		// Enforce the per-metric cardinality Limit before creating a new
		// series.  Limit == 0 means unbounded (the default, unchanged).  This
		// mirrors Store.Gc's evict-oldest policy so the cap is also honoured
		// between GC cycles, not just at GC time -- otherwise a program that
		// labels a metric by a high-cardinality field (request path,
		// User-Agent, ...) can grow without bound until the next Gc tick.
		// Refs google/mtail#1006, #61.
		if m.Limit > 0 {
			for len(m.LabelValues) >= m.Limit {
				if !m.removeOldestDatumLocked() {
					break
				}
			}
		}
		switch m.Type {
		case Int:
			d = datum.NewInt()
		case Float:
			d = datum.NewFloat()
		case String:
			d = datum.NewString()
		case Buckets:
			buckets := m.Buckets
			if buckets == nil {
				buckets = make([]datum.Range, 0)
			}
			d = datum.NewBuckets(buckets)
		}
		var labelsCopy []string
		if labelvalues != nil {
			labelsCopy = make([]string, len(labelvalues))
			for i, s := range labelvalues {
				labelsCopy[i] = strings.Clone(s)
			}
		}
		lv := &LabelValue{Labels: labelsCopy, Value: d}
		if err := m.AppendLabelValue(lv); err != nil {
			return nil, err
		}
	}
	return d, nil
}

// RemoveOldestDatum scans the Metric's LabelValues for the Datum with the oldest timestamp, and removes it.
func (m *Metric) RemoveOldestDatum() {
	m.Lock()
	defer m.Unlock()
	m.removeOldestDatumLocked()
}

// syncOldestHeapLocked ensures m.oldestHeap contains every current LabelValue
// and reflects any backward timestamp update signaled via m.heapDirty.  The
// caller must hold m's lock.
func (m *Metric) syncOldestHeapLocked() {
	dirty := m.heapDirty.Swap(false)
	if !dirty && len(m.oldestHeap) == len(m.LabelValues) {
		return
	}
	m.oldestHeap = m.oldestHeap[:0]
	for _, lv := range m.LabelValues {
		if lv.Value != nil {
			if f, ok := lv.Value.(backwardTimeFlagger); ok {
				f.SetBackwardTimeFlag(&m.heapDirty)
			}
			lv.heapTS = lv.Value.TimeUTC().UnixNano()
		}
		m.oldestHeap = append(m.oldestHeap, lv)
		lv.heapPos = len(m.oldestHeap)
	}
	heap.Init(&m.oldestHeap)
}

// removeOldestDatumLocked removes the LabelValue whose Datum has the oldest
// timestamp.  The caller must hold m's lock.  It reports whether a datum was
// removed (false only when the metric has no LabelValues left).  For metrics
// with Limit > 0 it uses m.oldestHeap (a lazy min-heap indexed by datum
// timestamp, rebuilt only when a backward timestamp update is signaled).
func (m *Metric) removeOldestDatumLocked() bool {
	if len(m.LabelValues) == 0 {
		return false
	}
	if m.Limit <= 0 && len(m.oldestHeap) == 0 {
		var oldestLV *LabelValue
		for _, lv := range m.LabelValues {
			if oldestLV == nil || lv.Value.TimeUTC().Before(oldestLV.Value.TimeUTC()) {
				oldestLV = lv
			}
		}
		glog.V(1).Infof("removeOldest: removing oldest LV: %v", oldestLV)
		m.removeDatumLocked(oldestLV.Labels...)
		return true
	}
	m.syncOldestHeapLocked()
	for len(m.oldestHeap) > 0 {
		lv := m.oldestHeap[0]
		cur := lv.Value.TimeUTC().UnixNano()
		if cur > lv.heapTS {
			lv.heapTS = cur
			heap.Fix(&m.oldestHeap, 0)
			continue
		}
		if cur < lv.heapTS {
			// A concurrent backward timestamp update raced ahead of heapDirty.
			m.heapDirty.Store(true)
			m.syncOldestHeapLocked()
			continue
		}
		glog.V(1).Infof("removeOldest: removing oldest LV: %v", lv)
		m.removeDatumLocked(lv.Labels...)
		return true
	}
	return false
}

// RemoveDatum removes the Datum described by labelvalues from the Metric m.
func (m *Metric) RemoveDatum(labelvalues ...string) error {
	if len(labelvalues) != len(m.Keys) {
		return errors.Errorf("Label values requested (%q) not same length as keys for metric %v", labelvalues, m)
	}
	m.Lock()
	defer m.Unlock()
	m.removeDatumLocked(labelvalues...)
	return nil
}

// removeDatumLocked removes the LabelValue keyed by labelvalues.  The caller
// must hold m's lock.
func (m *Metric) removeDatumLocked(labelvalues ...string) {
	k := buildLabelValueKey(labelvalues)
	olv, ok := m.labelValuesMap[k]
	if !ok {
		return
	}
	delete(m.labelValuesMap, k)
	if olv.heapPos > 0 {
		heap.Remove(&m.oldestHeap, olv.heapPos-1)
	}
	idx := olv.sliceIdx
	if idx < 0 || idx >= len(m.LabelValues) || m.LabelValues[idx] != olv {
		idx = -1
		for i := 0; i < len(m.LabelValues); i++ {
			if m.LabelValues[i] == olv {
				idx = i
				break
			}
		}
	}
	if idx >= 0 {
		last := len(m.LabelValues) - 1
		if idx != last {
			m.LabelValues[idx] = m.LabelValues[last]
			m.LabelValues[idx].sliceIdx = idx
		}
		m.LabelValues[last] = nil
		m.LabelValues = m.LabelValues[:last]
	}
}

func (m *Metric) ExpireDatum(expiry time.Duration, labelvalues ...string) error {
	if len(labelvalues) != len(m.Keys) {
		return errors.Errorf("Label values requested (%q) not same length as keys for metric %v", labelvalues, m)
	}
	m.Lock()
	defer m.Unlock()
	if lv := m.FindLabelValueOrNil(labelvalues); lv != nil {
		lv.Expiry = expiry
		return nil
	}
	return errors.Errorf("No datum for given labelvalues %q", labelvalues)
}

// LabelSet is an object that maps the keys of a Metric to the labels naming a
// Datum, for use when enumerating Datums from a Metric.
type LabelSet struct {
	Labels map[string]string
	Datum  datum.Datum
}

func zip(keys []string, values []string) map[string]string {
	r := make(map[string]string)
	for i, v := range values {
		r[keys[i]] = v
	}
	return r
}

// EmitLabelSets enumerates the LabelSets corresponding to the LabelValues of a
// Metric.  It emits them onto the provided channel, then closes the channel to
// signal completion.
func (m *Metric) EmitLabelSets(c chan *LabelSet) {
	for _, lv := range m.LabelValues {
		ls := &LabelSet{zip(m.Keys, lv.Labels), lv.Value}
		c <- ls
	}
	close(c)
}

// UnmarshalJSON converts a JSON byte string into a LabelValue.
func (lv *LabelValue) UnmarshalJSON(b []byte) error {
	var obj map[string]*json.RawMessage
	err := json.Unmarshal(b, &obj)
	if err != nil {
		return err
	}

	labels := make([]string, 0)
	if _, ok := obj["Labels"]; ok {
		err = json.Unmarshal(*obj["Labels"], &labels)
		if err != nil {
			return err
		}
	}
	lv.Labels = labels

	var valObj map[string]*json.RawMessage
	err = json.Unmarshal(*obj["Value"], &valObj)
	if err != nil {
		return err
	}
	var t int64
	err = json.Unmarshal(*valObj["Time"], &t)
	if err != nil {
		return err
	}
	var i int64
	err = json.Unmarshal(*valObj["Value"], &i)
	if err != nil {
		return err
	}
	lv.Value = datum.MakeInt(i, time.Unix(t/1e9, t%1e9))
	return nil
}

func (m *Metric) String() string {
	m.RLock()
	defer m.RUnlock()
	return fmt.Sprintf("Metric: name=%s program=%s kind=%v type=%s hidden=%v keys=%v labelvalues=%v source=%s buckets=%v", m.Name, m.Program, m.Kind, m.Type, m.Hidden, m.Keys, m.LabelValues, m.Source, m.Buckets)
}

// SetSource sets the source of a metric, describing where in user programmes it was defined.
func (m *Metric) SetSource(source string) {
	m.Lock()
	defer m.Unlock()
	m.Source = source
}
