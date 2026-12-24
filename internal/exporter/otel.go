// Copyright 2025 The mtail Authors.  All Rights Reserved
// This file is available under the Apache license.

package exporter

import (
	"context"
	"fmt"
	"maps"
	"math"
	"slices"
	"time"

	"github.com/jaqx0r/mtail/internal/metrics"
	"github.com/jaqx0r/mtail/internal/metrics/datum"
	"github.com/jaqx0r/mtail/internal/telemetry"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/instrumentation"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

var (
	processStartTime = time.Now()
	exporterTracer   = otel.Tracer("github.com/jaqx0r/mtail/internal/exporter")
)

// Produce implements the opentelemetry Producer.Produce method.
func (e *Exporter) Produce(ctx context.Context) ([]metricdata.ScopeMetrics, error) {
	_, span := exporterTracer.Start(ctx, "exporter.Produce")
	defer span.End()

	scopedOtelMetrics := make(map[string][]metricdata.Metrics)

	e.store.Range(func(m *metrics.Metric) error {
		if m.Hidden {
			return nil
		}
		m.RLock()
		defer m.RUnlock()

		newMetric := metricdata.Metrics{
			Name:        m.Name,
			Description: fmt.Sprintf("%s defined at %s", m.Name, m.Source),
		}
		switch m.Kind {
		case metrics.Counter:
			switch m.Type {
			case metrics.Int:
				newMetric.Data = otelIntCounter(m)
			default:
				return nil
			}
		case metrics.Gauge:
			switch m.Type {
			case metrics.Int:
				newMetric.Data = otelIntGauge(m)
			case metrics.Float:
				newMetric.Data = otelFloatGauge(m)
			case metrics.Time:
				newMetric.Data = otelTimeGauge(m)
			case metrics.Duration:
				newMetric.Data = otelDurationGauge(m)
			default:
				return nil
			}
		case metrics.Timer:
			switch m.Type {
			case metrics.Float:
				newMetric.Data = otelFloatGauge(m)
			case metrics.Duration:
				newMetric.Data = otelDurationGauge(m)
			default:
				return nil
			}
		case metrics.Histogram:
			switch m.Type {
			case metrics.Buckets:
				newMetric.Data = otelHisto(m)
			default:
				return nil
			}
		default:
			return nil
		}
		scopedOtelMetrics[m.Program] = append(scopedOtelMetrics[m.Program], newMetric)
		return nil
	})

	if len(scopedOtelMetrics) == 0 {
		return nil, nil
	}

	otelMetrics := make([]metricdata.ScopeMetrics, 0, len(scopedOtelMetrics))
	for _, prog := range slices.Sorted(maps.Keys(scopedOtelMetrics)) {
		otelMetrics = append(otelMetrics, metricdata.ScopeMetrics{Scope: instrumentation.Scope{Name: prog},
			Metrics: scopedOtelMetrics[prog],
		})
	}
	if span.IsRecording() {
		span.SetAttributes(attribute.Int("mtail.scopes", len(otelMetrics)))
	}
	return otelMetrics, nil
}

func otelIntCounter(m *metrics.Metric) metricdata.Sum[int64] {
	counter := metricdata.Sum[int64]{
		DataPoints:  make([]metricdata.DataPoint[int64], 0, len(m.LabelValues)),
		Temporality: metricdata.CumulativeTemporality,
		IsMonotonic: true,
	}
	lsc := make(chan *metrics.LabelSet)
	go m.EmitLabelSets(lsc)
	for ls := range lsc {
		dp := metricdata.DataPoint[int64]{
			Attributes: otelLabels(ls.Labels),
			StartTime:  processStartTime,
			Time:       ls.Datum.TimeUTC(),
			Value:      datum.GetInt(ls.Datum),
		}
		counter.DataPoints = append(counter.DataPoints, dp)
	}
	return counter
}

func otelIntGauge(m *metrics.Metric) metricdata.Gauge[int64] {
	gauge := metricdata.Gauge[int64]{
		DataPoints: make([]metricdata.DataPoint[int64], 0, len(m.LabelValues)),
	}
	lsc := make(chan *metrics.LabelSet)
	go m.EmitLabelSets(lsc)
	for ls := range lsc {
		dp := metricdata.DataPoint[int64]{
			Attributes: otelLabels(ls.Labels),
			StartTime:  processStartTime,
			Time:       ls.Datum.TimeUTC(),
			Value:      datum.GetInt(ls.Datum),
		}
		gauge.DataPoints = append(gauge.DataPoints, dp)
	}
	return gauge
}

func otelFloatGauge(m *metrics.Metric) metricdata.Gauge[float64] {
	gauge := metricdata.Gauge[float64]{
		DataPoints: make([]metricdata.DataPoint[float64], 0, len(m.LabelValues)),
	}
	lsc := make(chan *metrics.LabelSet)
	go m.EmitLabelSets(lsc)
	for ls := range lsc {
		dp := metricdata.DataPoint[float64]{
			Attributes: otelLabels(ls.Labels),
			StartTime:  processStartTime,
			Time:       ls.Datum.TimeUTC(),
			Value:      datum.GetFloat(ls.Datum),
		}
		gauge.DataPoints = append(gauge.DataPoints, dp)
	}
	return gauge
}

func otelTimeGauge(m *metrics.Metric) metricdata.Gauge[float64] {
	gauge := metricdata.Gauge[float64]{
		DataPoints: make([]metricdata.DataPoint[float64], 0, len(m.LabelValues)),
	}
	lsc := make(chan *metrics.LabelSet)
	go m.EmitLabelSets(lsc)
	for ls := range lsc {
		t := datum.GetTime(ls.Datum)
		val := float64(t.Unix()) + float64(t.Nanosecond())/1e9
		dp := metricdata.DataPoint[float64]{
			Attributes: otelLabels(ls.Labels),
			StartTime:  processStartTime,
			Time:       ls.Datum.TimeUTC(),
			Value:      val,
		}
		gauge.DataPoints = append(gauge.DataPoints, dp)
	}
	return gauge
}

func otelDurationGauge(m *metrics.Metric) metricdata.Gauge[float64] {
	gauge := metricdata.Gauge[float64]{
		DataPoints: make([]metricdata.DataPoint[float64], 0, len(m.LabelValues)),
	}
	lsc := make(chan *metrics.LabelSet)
	go m.EmitLabelSets(lsc)
	for ls := range lsc {
		dp := metricdata.DataPoint[float64]{
			Attributes: otelLabels(ls.Labels),
			StartTime:  processStartTime,
			Time:       ls.Datum.TimeUTC(),
			Value:      datum.GetDuration(ls.Datum).Seconds(),
		}
		gauge.DataPoints = append(gauge.DataPoints, dp)
	}
	return gauge
}

func otelHisto(m *metrics.Metric) metricdata.Histogram[float64] {
	histo := metricdata.Histogram[float64]{
		DataPoints:  make([]metricdata.HistogramDataPoint[float64], 0, len(m.LabelValues)),
		Temporality: metricdata.CumulativeTemporality,
	}
	lsc := make(chan *metrics.LabelSet)
	go m.EmitLabelSets(lsc)
	for ls := range lsc {
		bounds, counts := otelConvertBuckets(datum.GetBuckets(ls.Datum))
		dp := metricdata.HistogramDataPoint[float64]{
			Attributes:   otelLabels(ls.Labels),
			StartTime:    processStartTime,
			Time:         ls.Datum.TimeUTC(),
			Count:        datum.GetBucketsCount(ls.Datum),
			Sum:          datum.GetBucketsSum(ls.Datum),
			Bounds:       bounds,
			BucketCounts: counts,
		}
		histo.DataPoints = append(histo.DataPoints, dp)
	}
	return histo
}

func otelConvertBuckets(d *datum.Buckets) (bounds []float64, counts []uint64) {
	if len(d.Buckets) == 0 {
		// Should never happen?
		return nil, nil
	}
	// The last bucket may be the +Inf bucket, which is implied in OTel, but explicit in mtail.
	if math.IsInf(d.Buckets[len(d.Buckets)-1].Range.Max, +1) {
		bounds = make([]float64, len(d.Buckets)-1)
	} else {
		bounds = make([]float64, len(d.Buckets))
	}
	counts = make([]uint64, len(d.Buckets))
	for i, bucket := range d.Buckets {
		if bound := bucket.Range.Max; !math.IsInf(bound, +1) {
			bounds[i] = bound
		}
		counts[i] = bucket.Count
	}
	return
}

func otelLabels(labels map[string]string) attribute.Set {
	l := len(labels)
	kvs := make([]attribute.KeyValue, l)
	i := 0
	for k, v := range labels {
		kvs[i] = attribute.String(k, v)
		i++
	}
	return attribute.NewSet(kvs...)
}

func (e *Exporter) otelResource(ctx context.Context) (*resource.Resource, error) {
	return resource.New(ctx,
		resource.WithHost(),
		resource.WithAttributes(
			attribute.String("service.name", "mtail"),
			attribute.String("service.version", e.version),
		))
}

func (e *Exporter) InitOtel(ctx context.Context) error {
	res, err := e.otelResource(ctx)
	if err != nil {
		return err
	}
	otlpexp, err := otlpmetricgrpc.New(ctx, otlpmetricgrpc.WithInsecure(), otlpmetricgrpc.WithTimeout(*writeDeadline))
	if err != nil {
		return err
	}
	reader := metric.NewPeriodicReader(otlpexp, metric.WithInterval(e.pushInterval), metric.WithProducer(e))
	meterProvider := metric.NewMeterProvider(metric.WithReader(reader), metric.WithResource(res))
	otel.SetMeterProvider(meterProvider)
	if _, err := telemetry.RegisterOTel(meterProvider.Meter("github.com/jaqx0r/mtail")); err != nil {
		return err
	}

	e.wg.Add(1)
	// Shut down the otel meter provider at exit
	go func() {
		defer e.wg.Done()
		<-e.ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), *writeDeadline)
		defer cancel()
		_ = meterProvider.Shutdown(shutdownCtx)
	}()

	return nil
}

// InitOtelTracing initializes the global OpenTelemetry TracerProvider using an
// OTLP gRPC exporter configured from standard OTEL_EXPORTER_OTLP_* env vars.
func (e *Exporter) InitOtelTracing(ctx context.Context) error {
	res, err := e.otelResource(ctx)
	if err != nil {
		return err
	}
	traceExp, err := otlptracegrpc.New(ctx, otlptracegrpc.WithInsecure(), otlptracegrpc.WithTimeout(*writeDeadline))
	if err != nil {
		return err
	}
	opts := []sdktrace.TracerProviderOption{
		sdktrace.WithBatcher(traceExp),
		sdktrace.WithResource(res),
	}
	if e.traceSamplePeriod > 0 {
		opts = append(opts, sdktrace.WithSampler(
			sdktrace.ParentBased(sdktrace.TraceIDRatioBased(1/float64(e.traceSamplePeriod))),
		))
	}
	tracerProvider := sdktrace.NewTracerProvider(opts...)
	otel.SetTracerProvider(tracerProvider)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))

	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		<-e.ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), *writeDeadline)
		defer cancel()
		_ = tracerProvider.Shutdown(shutdownCtx)
	}()

	return nil
}
