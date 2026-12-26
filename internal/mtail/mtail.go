// Copyright 2011 Google Inc. All Rights Reserved.
// This file is available under the Apache license.

package mtail

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/pprof"
	"sync"
	"time"

	"github.com/jaqx0r/mtail/internal/exporter"
	"github.com/jaqx0r/mtail/internal/logline"
	"github.com/jaqx0r/mtail/internal/metrics"
	"github.com/jaqx0r/mtail/internal/runtime"
	"github.com/jaqx0r/mtail/internal/tailer"
	"github.com/jaqx0r/mtail/internal/telemetry"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	vc "github.com/prometheus/client_golang/prometheus/collectors/version"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/prometheus/common/version"
)

// Server contains the state of the main mtail program.
type Server struct {
	ctx    context.Context
	cancel context.CancelFunc

	wg sync.WaitGroup // wait for main processes to shutdown

	ready chan struct{} // closed once all components are initialized in Run

	store *metrics.Store // Metrics storage

	tOpts []tailer.Option    // options for constructing `t`
	t     *tailer.Tailer     // t manages log patterns and log streams, which sends lines to the VMs
	rOpts []runtime.Option   // options for constructing `r`
	r     *runtime.Runtime   // r loads programs and manages the VM lifecycle
	eOpts []exporter.Option  // options for constructing `e`
	e     *exporter.Exporter // e manages the export of metrics from the store

	lines chan *logline.LogLine // primary communication channel, owned by Tailer.

	reg *prometheus.Registry

	listener net.Listener // Configured with bind address.

	buildInfo BuildInfo // go build information

	programPath        string // path to programs to load
	oneShot            bool   // if set, mtail reads log files from the beginning, once, then exits
	compileOnly        bool   // if set, mtail compiles programs then exit
	httpDebugEndpoints bool   // if set, mtail will enable debug endpoints
	httpInfoEndpoints  bool   // if set, mtail will enable info endpoints for progz and varz

	logger *slog.Logger
}

// We can only copy the build info once to the version library.  Protects tests from data races.
var buildInfoOnce sync.Once

// initRuntime constructs a new runtime and performs the initial load of program files in the program directory.
func (m *Server) initRuntime() (err error) {
	m.r, err = runtime.New(m.lines, &m.wg, m.programPath, m.store, m.rOpts...)
	return
}

// initExporter sets up an Exporter for this Server.
func (m *Server) initExporter() (err error) {
	m.eOpts = append(m.eOpts, exporter.Version(m.buildInfo.Version))
	m.e, err = exporter.New(m.ctx, m.store, m.eOpts...)
	if err != nil {
		return err
	}
	m.reg.MustRegister(m.e)

	// Create mtail_build_info metric.
	buildInfoOnce.Do(func() {
		version.Branch = m.buildInfo.Branch
		version.Version = m.buildInfo.Version
		version.Revision = m.buildInfo.Revision
	})
	m.reg.MustRegister(
		vc.NewCollector("mtail"),
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	// Prefix all internal telemetry metrics with 'mtail_'
	prometheus.WrapRegistererWithPrefix("mtail_", m.reg).MustRegister(
		telemetry.NewPrometheusCollector(
			"log_errors_total",
			"log_rotations_total",
			"file_truncates_total",
			"log_lines_total",
			"lines_total",
			"prog_lines_total",
			"prog_loads_total",
			"prog_load_errors_total",
			"prog_runtime_errors_total",
		))

	return nil
}

// initTailer sets up and starts a Tailer for this Server.
func (m *Server) initTailer() (err error) {
	m.t, err = tailer.New(m.ctx, &m.wg, m.lines, m.tOpts...)
	return
}

// initHTTPServer begins the http server.
func (m *Server) initHTTPServer() error {
	initDone := make(chan struct{})
	defer close(initDone)

	if m.listener == nil {
		m.logger.Info("no listen address configured, not starting http server")
		return nil
	}

	mux := http.NewServeMux()
	if m.httpDebugEndpoints {
		mux.Handle("/debug/vars", telemetry.DebugVarsHandler())
		mux.HandleFunc("/debug/pprof/", pprof.Index)
		mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
		mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
		mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
		mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	}
	if m.httpInfoEndpoints {
		mux.HandleFunc("/favicon.ico", FaviconHandler)
		mux.HandleFunc("/varz", http.HandlerFunc(m.e.HandleVarz))
		mux.Handle("/progz", http.HandlerFunc(m.r.ProgzHandler))
	}
	mux.Handle("/", m)
	mux.Handle("/metrics", promhttp.HandlerFor(m.reg, promhttp.HandlerOpts{}))
	mux.HandleFunc("/json", http.HandlerFunc(m.e.HandleJSON))
	mux.HandleFunc("/graphite", http.HandlerFunc(m.e.HandleGraphite))

	srv := &http.Server{
		ReadTimeout:       1 * time.Second,
		WriteTimeout:      5 * time.Second,
		IdleTimeout:       30 * time.Second,
		ReadHeaderTimeout: 2 * time.Second,
		Handler:           mux,
	}

	var wg sync.WaitGroup
	errc := make(chan error, 1)

	// This goroutine runs the http server.
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-initDone
		m.logger.Info("Listening", "addr", m.listener.Addr())
		if err := srv.Serve(m.listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errc <- err
		}
	}()

	// This goroutine manages http server shutdown.
	go func() {
		<-initDone
		select {
		case err := <-errc:
			m.logger.Info("http server error", "err", err)
		case <-m.ctx.Done():
			m.logger.Info("Shutdown requested.")
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			srv.SetKeepAlivesEnabled(false)
			if err := srv.Shutdown(ctx); err != nil {
				m.logger.Info("http server shutdown error", "err", err)
			}
		}
		// Wait for the Serve routine to exit.
		wg.Wait()
	}()

	return nil
}

// New creates a Server from the supplied Options. Call Run to start the
// Server and block until shutdown.
func New(ctx context.Context, store *metrics.Store, options ...Option) (*Server, error) {
	m := &Server{
		store: store,
		lines: make(chan *logline.LogLine),
		ready: make(chan struct{}),
		// Using a non-pedantic registry means we can be looser with metrics that
		// are not fully specified at startup.
		reg:    prometheus.NewRegistry(),
		logger: slog.Default(),
	}
	m.ctx, m.cancel = context.WithCancel(ctx)
	m.rOpts = append(m.rOpts, runtime.PrometheusRegisterer(m.reg))

	if err := m.SetOption(options...); err != nil {
		return nil, err
	}
	m.tOpts = append(m.tOpts, tailer.Logger(m.logger))
	m.rOpts = append(m.rOpts, runtime.Logger(m.logger))
	return m, nil
}

// SetOption takes one or more option functions and applies them in order to MtailServer.
func (m *Server) SetOption(options ...Option) error {
	for _, option := range options {
		if err := option.apply(m); err != nil {
			return err
		}
	}
	return nil
}

// Run starts mtail's components and awaits shutdown.
func (m *Server) Run() error {
	defer m.cancel()
	if err := m.initExporter(); err != nil {
		return err
	}
	//nolint:contextcheck // TODO
	if err := m.initRuntime(); err != nil {
		return err
	}
	if err := m.initTailer(); err != nil {
		return err
	}
	//nolint:contextcheck // TODO
	if err := m.initHTTPServer(); err != nil {
		return err
	}
	close(m.ready)
	m.wg.Wait()
	if m.compileOnly {
		m.logger.Info("compile-only is set, exiting")
		return nil
	}
	return nil
}
