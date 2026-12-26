// Copyright 2015 Google Inc. All Rights Reserved.
// This file is available under the Apache license.

package runtime

// mtail programs may be created, updated, and deleted while mtail is running, and they will be
// reloaded without having to restart the mtail process -- mtail will handle these on a HUP signal.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jaqx0r/mtail/internal/logline"
	"github.com/jaqx0r/mtail/internal/metrics"
	"github.com/jaqx0r/mtail/internal/runtime/compiler"
	"github.com/jaqx0r/mtail/internal/runtime/vm"
	"github.com/jaqx0r/mtail/internal/telemetry"
	"github.com/pkg/errors"
	"github.com/prometheus/client_golang/prometheus"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
)

var runtimeTracer = otel.Tracer("github.com/jaqx0r/mtail/internal/runtime")

var (
	// LineCount counts the number of lines received by the program loader.
	LineCount = telemetry.NewCounter("lines_total", "Number of lines received by the program loader.")
	// ProgLinesCount counts the number of lines read by a program.
	ProgLinesCount = telemetry.NewLabeledCounter("prog_lines_total", "Number of lines read per program.", "prog")
	// ProgLoads counts the number of program load events.
	ProgLoads = telemetry.NewLabeledCounter("prog_loads_total", "Number of program load events by program source filename.", "prog")
	// ProgUnloads counts the number of program unload events.
	ProgUnloads = telemetry.NewLabeledCounter("prog_unloads_total", "Number of program unload events by program source filename.", "prog")
	// ProgLoadErrors counts the number of program load errors.
	ProgLoadErrors = telemetry.NewLabeledCounter("prog_load_errors_total", "Number of errors encountered when loading per program source filename.", "prog")
)

const (
	fileExt = ".mtail"
)

// LoadAllPrograms loads all programs in a directory and starts watching the
// directory for filesystem changes.  Any compile errors are stored for later retrieival.
// This function returns an error if an internal error occurs.
func (r *Runtime) LoadAllPrograms() error {
	if r.programPath == "" {
		r.logger.Debug("Programpath is empty, loading nothing")
		return nil
	}
	s, err := os.Stat(r.programPath)
	if err != nil {
		return errors.Wrapf(err, "failed to stat %q", r.programPath)
	}
	switch {
	case s.IsDir():
		dirents, rerr := os.ReadDir(r.programPath)
		if rerr != nil {
			return errors.Wrapf(rerr, "Failed to list programs in %q", r.programPath)
		}

		markDeleted := make(map[string]struct{})
		r.handleMu.RLock()
		for name := range r.handles {
			r.logger.Info("added program", "name", name)
			markDeleted[name] = struct{}{}
		}
		r.handleMu.RUnlock()
		for _, dirent := range dirents {
			if dirent.IsDir() {
				continue
			}
			err = r.LoadProgram(filepath.Join(r.programPath, dirent.Name()))
			if err != nil {
				if r.errorsAbort {
					return err
				}
				r.logger.Warn("failed to load program", "err", err)
			}
			r.logger.Info("unmarking program", "name", filepath.Base(dirent.Name()))
			delete(markDeleted, filepath.Base(dirent.Name()))
		}
		for name := range markDeleted {
			r.logger.Info("unloading program", "name", name)
			r.UnloadProgram(name)
		}
	default:
		err = r.LoadProgram(r.programPath)
		if err != nil {
			if r.errorsAbort {
				return err
			}
			r.logger.Warn("failed to load program", "err", err)
		}
	}
	return nil
}

// LoadProgram loads or reloads a program from the full pathname programPath.  The name of
// the program is the basename of the file.
func (r *Runtime) LoadProgram(programPath string) (err error) {
	name := filepath.Base(programPath)
	if strings.HasPrefix(name, ".") {
		r.logger.Debug("Skipping hidden file", "path", programPath)
		return nil
	}
	if filepath.Ext(name) != fileExt {
		r.logger.Debug("Skipping file due to extension", "path", programPath)
		return nil
	}
	_, span := runtimeTracer.Start(context.Background(), "runtime.LoadProgram")
	defer func() {
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
		}
		span.End()
	}()
	if span.IsRecording() {
		span.SetAttributes(attribute.String("program.name", name))
	}
	f, err := os.OpenFile(filepath.Clean(programPath), os.O_RDONLY, 0o600)
	if err != nil {
		ProgLoadErrors.Add(name, 1)
		return errors.Wrapf(err, "Failed to read program %q", programPath)
	}
	defer func() {
		if err := f.Close(); err != nil {
			r.logger.Warn("failed to close program file", "err", err)
		}
	}()
	r.programErrorMu.Lock()
	defer r.programErrorMu.Unlock()
	r.programErrors[name] = r.CompileAndRun(name, f)
	if r.programErrors[name] != nil {
		if r.errorsAbort {
			return r.programErrors[name]
		}
		r.logger.Info("Compile errors", "name", name, "err", r.programErrors[name])
	}
	return nil
}

// CompileAndRun compiles a program read from the input, starting execution if
// it succeeds.  If an existing virtual machine of the same name already
// exists, the previous virtual machine is terminated and the new loaded over
// it.  If the new program fails to compile, any existing virtual machine with
// the same name remains running.
func (r *Runtime) CompileAndRun(name string, input io.Reader) (err error) {
	r.logger.Debug("CompileAndRun", "name", name)
	_, span := runtimeTracer.Start(context.Background(), "runtime.CompileAndRun")
	defer func() {
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
		}
		span.End()
	}()
	if span.IsRecording() {
		span.SetAttributes(attribute.String("program.name", name))
	}
	var buf bytes.Buffer
	tee := io.TeeReader(input, &buf)
	hasher := sha256.New()
	if _, err := io.Copy(hasher, tee); err != nil {
		ProgLoadErrors.Add(name, 1)
		return errors.Wrapf(err, "hashing failed for %q", name)
	}
	contentHash := hasher.Sum(nil)
	r.handleMu.RLock()
	vh, ok := r.handles[name]
	r.handleMu.RUnlock()
	if ok && bytes.Equal(vh.contentHash, contentHash) {
		r.logger.Debug("contents match, not recompiling", "name", name)
		return nil
	}
	obj, errs := r.c.Compile(name, &buf)
	if errs != nil {
		ProgLoadErrors.Add(name, 1)
		return errors.Errorf("compile failed for %s:\n%s", name, errs)
	}
	if obj == nil {
		ProgLoadErrors.Add(name, 1)
		return errors.Errorf("internal error: compilation failed for %s: no program returned, but no errors", name)
	}
	v := vm.New(name, obj, r, r.vmOpts...)

	if r.dumpBytecode {
		r.logger.Info("Dumping program objects and bytecode", "bytecode", v.DumpByteCode())
	}

	r.logmappingsMu.RLock()
	r.logmappings[name] = map[uint32]struct{}{}

	for _, log := range obj.LogRestriction {
		r.logmappings[name][logline.GetHash(log)] = struct{}{}
	}

	r.logmappingsMu.RUnlock()

	// Load the metrics from the compilation into the global metric storage for export.
	for _, m := range v.Metrics {
		if r.omitMetricSource {
			m.Source = ""
		}
		err := r.ms.Add(m)
		if err != nil {
			return err
		}
	}

	ProgLoads.Add(name, 1)
	r.logger.Info("Loaded program", "name", name)

	if r.compileOnly {
		return nil
	}

	r.handleMu.Lock()
	defer r.handleMu.Unlock()
	// Terminates the existing vm.
	if handle, ok := r.handles[name]; ok {
		close(handle.lines)
	}
	lines := make(chan *logline.LogLine)
	r.handles[name] = &vmHandle{contentHash: contentHash, vm: v, lines: lines}
	r.wg.Add(1)
	go v.Run(lines, &r.wg)
	return nil
}

type vmHandle struct {
	contentHash []byte
	vm          *vm.VM
	lines       chan *logline.LogLine
}

// Runtime handles the lifecycle of programs and virtual machines, by watching
// the configured program source directory, compiling changes to programs, and
// managing the virtual machines.
type Runtime struct {
	wg sync.WaitGroup // used to await vm shutdown

	ms  *metrics.Store        // pointer to metrics.Store to pass to compiler
	reg prometheus.Registerer // plce to reg metrics

	cOpts  []compiler.Option // options for constructing `c`
	c      *compiler.Compiler
	vmOpts []vm.Option // options for constructing VMs

	programPath string // Path that contains mtail programs.

	handleMu sync.RWMutex         // guards accesses to handles
	handles  map[string]*vmHandle // map of program names to virtual machines

	logmappingsMu sync.RWMutex                   // guards access to logmappings
	logmappings   map[string]map[uint32]struct{} // logmappings is a map of hashed log names against the programs they apply to

	programErrorMu sync.RWMutex     // guards access to programErrors
	programErrors  map[string]error // errors from the last compile attempt of the program

	overrideLocation     *time.Location // Override local timezone with the specified zone when parsing timestamps.
	compileOnly          bool           // Only compile programs and report errors, do not load VMs.
	errorsAbort          bool           // Compiler errors abort the loader.
	dumpBytecode         bool           // Instructs the loader to dump to stdout the compiled program after compilation.
	syslogUseCurrentYear bool           // Overwrite zero years with the current year when parsing timestamps.
	omitMetricSource     bool
	logger               *slog.Logger

	signalQuit chan struct{} // When closed stops the signal handler goroutine.
}

var (
	ErrNeedsStore     = errors.New("loader needs a store")
	ErrNeedsWaitgroup = errors.New("loader needs a WaitGroup")
)

// New creates a new program loader that reads programs from programPath.
func New(lines <-chan *logline.LogLine, wg *sync.WaitGroup, programPath string, store *metrics.Store, options ...Option) (*Runtime, error) {
	if store == nil {
		return nil, ErrNeedsStore
	}
	if wg == nil {
		return nil, ErrNeedsWaitgroup
	}
	r := &Runtime{
		ms:            store,
		programPath:   programPath,
		handles:       make(map[string]*vmHandle),
		programErrors: make(map[string]error),
		logmappings:   make(map[string]map[uint32]struct{}),
		signalQuit:    make(chan struct{}),
		logger:        slog.Default(),
	}
	initDone := make(chan struct{})
	defer close(initDone)
	var err error
	if err = r.SetOption(options...); err != nil {
		return nil, err
	}
	r.vmOpts = append(r.vmOpts, vm.Logger(r.logger))
	if r.c, err = compiler.New(r.cOpts...); err != nil {
		return nil, err
	}
	// Defer shutdown handling to avoid a race on r.wg.
	wg.Add(1)
	defer func() {
		go func() {
			defer wg.Done()
			<-initDone
			r.wg.Wait()
		}()
	}()
	// This goroutine is the main consumer/producer loop.
	r.wg.Add(1)
	go func() {
		defer r.wg.Done() // signal to owner we're done
		<-initDone
		for line := range lines {
			LineCount.Add(1)
			r.handleMu.RLock()
			r.logmappingsMu.RLock()
			for prog := range r.handles {
				if _, ok := r.logmappings[prog][line.Filenamehash]; ok || len(r.logmappings[prog]) == 0 {
					ProgLinesCount.Add(prog, 1)
					line.Retain()
					r.handles[prog].lines <- line
				}
			}
			r.logmappingsMu.RUnlock()
			r.handleMu.RUnlock()
			line.Release()
		}
		r.logger.Info("END OF LINE")
		r.logger.Info("processed lines", "count", LineCount.String())
		close(r.signalQuit)
		r.handleMu.Lock()
		for prog := range r.handles {
			close(r.handles[prog].lines)
			delete(r.handles, prog)
		}
		r.handleMu.Unlock()
	}()
	if r.programPath == "" {
		r.logger.Info("No program path specified, no programs will be loaded.")
		return r, nil
	}

	// Create one goroutine that handles reload signals.
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		<-initDone
		if r.programPath == "" {
			r.logger.Info("no program reload on SIGHUP without programPath")
			return
		}
		n := make(chan os.Signal, 1)
		signal.Notify(n, syscall.SIGHUP)
		defer signal.Stop(n)
		for {
			select {
			case <-r.signalQuit:
				return
			case <-n:
				if err := r.LoadAllPrograms(); err != nil {
					r.logger.Info("failed to reload programs", "err", err)
				}
			}
		}
	}()
	// Guarantee all existing programmes get loaded before we leave.
	if err := r.LoadAllPrograms(); err != nil {
		return nil, err
	}
	return r, nil
}

// SetOption takes one or more option functions and applies them in order to Runtime.
func (r *Runtime) SetOption(options ...Option) error {
	for _, option := range options {
		if err := option(r); err != nil {
			return err
		}
	}
	return nil
}

// UnloadProgram removes the named program, any currently running VM goroutine.
func (r *Runtime) UnloadProgram(pathname string) {
	name := filepath.Base(pathname)
	r.handleMu.Lock()
	defer r.handleMu.Unlock()
	close(r.handles[name].lines)
	delete(r.handles, name)
	ProgUnloads.Add(name, 1)
}

// ParseTime performs location- and syslog-year-aware timestamp parsing.
func (r *Runtime) ParseTime(layout, value string) (time.Time, error) {
	var (
		tm  time.Time
		err error
	)
	if r.overrideLocation != nil {
		tm, err = time.ParseInLocation(layout, value, r.overrideLocation)
	} else {
		tm, err = time.Parse(layout, value)
	}
	if err != nil {
		return time.Time{}, errors.Errorf("strptime (%v, %v, %v) failed: %s", layout, value, r.overrideLocation, err)
	}
	// Hack for yearless syslog.
	if tm.Year() == 0 && r.syslogUseCurrentYear {
		// No .UTC() as we use local time to match the local log.
		now := time.Now()
		// unless there's a timezone
		if r.overrideLocation != nil {
			now = now.In(r.overrideLocation)
		}
		tm = tm.AddDate(now.Year(), 0, 0)
	}
	return tm, nil
}
