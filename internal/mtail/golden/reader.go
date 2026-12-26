// Copyright 2016 Google Inc. All Rights Reserved.
// This file is available under the Apache license.

package golden

import (
	"bufio"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jaqx0r/mtail/internal/metrics"
	"github.com/jaqx0r/mtail/internal/metrics/datum"
)

var varRe = regexp.MustCompile(`^(counter|gauge|timer|text|histogram) ([^ ]+)(?: {([^}]+)})?(?: (\S+))?(?: (.+))?`)

// ReadTestData loads a "golden" test data file from a programfile and returns as a slice of Metrics.
func ReadTestData(file io.Reader, programfile string) metrics.MetricSlice {
	store := metrics.NewStore()
	prog := filepath.Base(programfile)
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		slog.Debug("golden line", "line", scanner.Text())
		match := varRe.FindStringSubmatch(scanner.Text())
		slog.Debug("match length", "len", len(match))
		if len(match) == 0 {
			continue
		}
		keys := make([]string, 0)
		vals := make([]string, 0)
		if match[3] != "" {
			for _, pair := range strings.Split(match[3], ",") {
				slog.Debug("pair", "pair", pair)
				kv := strings.Split(pair, "=")
				keys = append(keys, kv[0])
				if kv[1] != "" {
					if kv[1] == `""` {
						vals = append(vals, "")
					} else {
						vals = append(vals, kv[1])
					}
				}
			}
		}
		var kind metrics.Kind
		switch match[1] {
		case "counter":
			kind = metrics.Counter
		case "gauge":
			kind = metrics.Gauge
		case "timer":
			kind = metrics.Timer
		case "text":
			kind = metrics.Text
		case "histogram":
			kind = metrics.Histogram
		}
		slog.Debug("match[4]", "value", match[4])
		typ := metrics.Int
		var (
			ival int64
			fval float64
			sval string
			err  error
		)
		if match[4] != "" {
			ival, err = strconv.ParseInt(match[4], 10, 64)
			if err != nil {
				fval, err = strconv.ParseFloat(match[4], 64)
				typ = metrics.Float
				if err != nil || fval == 0.0 {
					sval = match[4]
					typ = metrics.String
				}
			}
			slog.Debug("type", "type", typ)
		}
		var timestamp time.Time
		slog.Debug("match[5]", "value", match[5])
		if match[5] != "" {
			timestamp, err = time.Parse(time.RFC3339, match[5])
			if err != nil {
				j, err := strconv.ParseInt(match[5], 10, 64)
				if err == nil {
					timestamp = time.Unix(j/1000000000, j%1000000000)
				} else {
					slog.Debug("golden parse error", "err", err)
				}
			}
		}
		slog.Debug("timestamp", "rfc3339", timestamp.Format(time.RFC3339), "unix", timestamp.Unix())

		// Now we have enough information to get or create a metric.
		m := store.FindMetricOrNil(match[2], prog)
		if m != nil {
			if m.Type != typ {
				slog.Debug("The type of the fetched metric does not match", "expected", typ, "metric", m)
				continue
			}
		} else {
			m = metrics.NewMetric(match[2], prog, kind, typ, keys...)
			if kind == metrics.Counter && len(keys) == 0 {
				d, err := m.GetDatum()
				if err != nil {
					slog.Error("failed to add golden metric", "err", err)
					os.Exit(1)
				}
				// Initialize to zero at the zero time.
				switch typ {
				case metrics.Int:
					datum.SetInt(d, 0, time.Unix(0, 0))
				case metrics.Float:
					datum.SetFloat(d, 0, time.Unix(0, 0))
				}
			}
			slog.Debug("making a new metric", "metric", m)
			if err := store.Add(m); err != nil {
				slog.Info("Failed to add metric to store", "metric", m, "err", err)
			}
		}

		if match[4] != "" {
			d, err := m.GetDatum(vals...)
			if err != nil {
				slog.Debug("Failed to get datum", "err", err)
				continue
			}
			slog.Debug("got datum", "datum", d)

			switch typ {
			case metrics.Int:
				slog.Debug("setting int datum", "datum", d, "vals", vals, "val", ival, "timestamp", timestamp)
				datum.SetInt(d, ival, timestamp)
			case metrics.Float:
				slog.Debug("setting float datum", "datum", d, "vals", vals, "val", fval, "timestamp", timestamp)
				datum.SetFloat(d, fval, timestamp)
			case metrics.String:
				slog.Debug("setting string datum", "datum", d, "vals", vals, "val", sval, "timestamp", timestamp)
				datum.SetString(d, sval, timestamp)
			}
		}
		slog.Debug("Metric is now", "metric", m)
	}
	if err := scanner.Err(); err != nil {
		slog.Info("golden reader scanner error", "err", err)
	}

	storeList := make([]*metrics.Metric, 0)
	/* #nosec G104 -- Always returns nil. nolint:errcheck */
	store.Range(func(m *metrics.Metric) error {
		storeList = append(storeList, m)
		return nil
	})
	return storeList
}
