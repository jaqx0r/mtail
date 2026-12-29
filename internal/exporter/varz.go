// Copyright 2015 Google Inc.  All Rights Reserved.
// This file is available under the Apache license.

package exporter

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"unicode"

	"github.com/jaqx0r/mtail/internal/metrics"
	"github.com/jaqx0r/mtail/internal/telemetry"
)

var exportVarzTotal = telemetry.NewCounter("exporter_varz_total", "Total number of varz metric exports.")

// varzLabelReplacer replaces the characters that structure a varz line
// (comma, equals, and braces) in label keys and values.
var varzLabelReplacer = strings.NewReplacer(",", "_", "=", "_", "{", "_", "}", "_")

const varzFormat = "%s{%s} %s\n"

// HandleVarz exports the metrics in Varz format via HTTP.
func (e *Exporter) HandleVarz(w http.ResponseWriter, r *http.Request) {
	w.Header().Add("Content-type", "text/plain")

	err := e.store.Range(func(m *metrics.Metric) error {
		select {
		case <-r.Context().Done():
			return r.Context().Err()
		default:
		}
		if m.Hidden {
			return nil
		}
		m.RLock()
		exportVarzTotal.Add(1)
		lc := make(chan *metrics.LabelSet)
		go m.EmitLabelSets(lc)
		for l := range lc {
			line := metricToVarz(m, l, e.omitProgLabel, e.hostname)
			fmt.Fprint(w, line)
		}
		m.RUnlock()
		return nil
	})
	if err != nil {
		http.Error(w, fmt.Sprintf("%s", err), http.StatusInternalServerError)
	}
}

// sanitizeVarzLabel replaces the characters that structure a varz line
// (comma, equals, and braces) in a label key or value, on top of the
// whitespace and control characters sanitizeLabel already handles for the
// socket exporters. Label values are derived from log line contents, so
// without this a crafted value could inject extra labels or, with an
// embedded newline, a whole extra record into the varz output.
func sanitizeVarzLabel(s string) string {
	s = varzLabelReplacer.Replace(s)
	return sanitizeLabel(s, "_")
}

// sanitizeVarzValue replaces control characters in a text metric value so
// an embedded newline cannot inject an extra varz record. Spaces are kept:
// the value is the rest of the line, so they carry no structure.
func sanitizeVarzValue(s string) string {
	if strings.IndexFunc(s, unicode.IsControl) < 0 {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		if unicode.IsControl(r) {
			b.WriteByte('_')
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func metricToVarz(m *metrics.Metric, l *metrics.LabelSet, omitProgLabel bool, hostname string) string {
	s := make([]string, 0, len(l.Labels)+2)
	for k, v := range l.Labels {
		s = append(s, fmt.Sprintf("%s=%s", sanitizeVarzLabel(k), sanitizeVarzLabel(v)))
	}
	sort.Strings(s)
	if !omitProgLabel {
		s = append(s, fmt.Sprintf("prog=%s", sanitizeVarzLabel(m.Program)))
	}
	s = append(s, fmt.Sprintf("instance=%s", sanitizeVarzLabel(hostname)))
	return fmt.Sprintf(varzFormat,
		m.Name,
		strings.Join(s, ","),
		sanitizeVarzValue(l.Datum.ValueString()))
}
