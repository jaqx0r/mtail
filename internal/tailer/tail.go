// Copyright 2011 Google Inc. All Rights Reserved.
// This file is available under the Apache license.

// Package tailer provides a class that is responsible for tailing log files
// and extracting new log lines to be passed into the virtual machines.
package tailer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sync"

	"github.com/jaqx0r/mtail/internal/logline"
	"github.com/jaqx0r/mtail/internal/tailer/logstream"
	"github.com/jaqx0r/mtail/internal/telemetry"
	"github.com/jaqx0r/mtail/internal/waker"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
)

// logCount records the number of logs that are being tailed.
var (
	logCount     = telemetry.NewGauge("log_count", "Number of logs currently being tailed.")
	tailerTracer = otel.Tracer("github.com/jaqx0r/mtail/internal/tailer")
)

// Tailer polls the filesystem for log sources that match given
// `LogPathPatterns` and creates `LogStream`s to tail them.
type Tailer struct {
	ctx    context.Context
	cancel context.CancelFunc

	wg sync.WaitGroup // Wait for our subroutines to finish

	lines chan<- *logline.LogLine

	logPatterns []string

	logPatternPollWaker waker.Waker         // Used to poll for new logs
	globPatternsMu      sync.RWMutex        // protects `globPatterns'
	globPatterns        map[string]struct{} // glob patterns to match newly created logs in dir paths against
	ignoreRegexPattern  *regexp.Regexp

	oneShot logstream.OneShotMode

	logstreamPollWaker waker.Waker                    // Used for waking idle logstreams
	logstreamsMu       sync.RWMutex                   // protects `logstreams`.
	logstreams         map[string]logstream.LogStream // Map absolte pathname to logstream reading that pathname.

	logger *slog.Logger

	initDone chan struct{}
}

// Option configures a new Tailer.
type Option interface {
	apply(*Tailer) error
}

type niladicOption struct {
	applyfunc func(*Tailer) error
}

func (n *niladicOption) apply(t *Tailer) error {
	return n.applyfunc(t)
}

// OneShot puts the tailer in one-shot mode, where sources are read once from the start and then closed.
var OneShot = &niladicOption{func(t *Tailer) error { t.oneShot = logstream.OneShotEnabled; return nil }}

// LogPatterns sets the glob patterns to use to match pathnames.
type LogPatterns []string

func (opt LogPatterns) apply(t *Tailer) error {
	t.logPatterns = opt
	return nil
}

// IgnoreRegex sets the regular expression to use to filter away pathnames that match the LogPatterns glob.
type IgnoreRegex string

func (opt IgnoreRegex) apply(t *Tailer) error {
	return t.SetIgnorePattern(string(opt))
}

// LogPatternPollWaker triggers polls on the filesystem for new logs that match the log glob patterns.
func LogPatternPollWaker(w waker.Waker) Option {
	return &logPatternPollWaker{w}
}

type logPatternPollWaker struct {
	waker.Waker
}

func (opt logPatternPollWaker) apply(t *Tailer) error {
	t.logPatternPollWaker = opt.Waker
	return nil
}

// LogstreamPollWaker wakes idle logstreams.
func LogstreamPollWaker(w waker.Waker) Option {
	return &logstreamPollWaker{w}
}

type logstreamPollWaker struct {
	waker.Waker
}

func (opt logstreamPollWaker) apply(t *Tailer) error {
	t.logstreamPollWaker = opt.Waker
	return nil
}

// Logger sets the structured logger used by the Tailer.
func Logger(l *slog.Logger) Option {
	return &loggerOption{l}
}

type loggerOption struct {
	*slog.Logger
}

func (opt loggerOption) apply(t *Tailer) error {
	if opt.Logger != nil {
		t.logger = opt.Logger
	}
	return nil
}

var (
	ErrNoLinesChannel = errors.New("Tailer needs a lines channel")
	ErrNeedsWaitgroup = errors.New("tailer needs a WaitGroup")
)

// New creates a new Tailer.
func New(ctx context.Context, wg *sync.WaitGroup, lines chan<- *logline.LogLine, options ...Option) (*Tailer, error) {
	if lines == nil {
		return nil, ErrNoLinesChannel
	}
	if wg == nil {
		return nil, ErrNeedsWaitgroup
	}
	t := &Tailer{
		lines:        lines,
		initDone:     make(chan struct{}),
		globPatterns: make(map[string]struct{}),
		logstreams:   make(map[string]logstream.LogStream),
		logger:       slog.Default(),
	}
	t.ctx, t.cancel = context.WithCancel(ctx)
	defer close(t.initDone)
	if err := t.SetOption(options...); err != nil {
		return nil, err
	}
	// After processing options, we can add patterns.  We need to ensure any Wakers were provided.
	for _, p := range t.logPatterns {
		if err := t.AddPattern(p); err != nil {
			return nil, err
		}
	}

	// This goroutine cancels the Tailer if all of our dependent subroutines are done.
	// These are any live logstreams, and any log pattern pollers.
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-t.initDone
		t.wg.Wait()
		t.cancel()
	}()

	// This goroutine awaits cancellation, then cleans up the tailer.
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-t.initDone
		<-t.ctx.Done()
		t.wg.Wait()
		t.logger.DebugContext(ctx, "tailer finished")
		close(t.lines)
	}()

	return t, nil
}

var ErrNilOption = errors.New("nil option supplied")

// SetOption takes one or more option functions and applies them in order to Tailer.
func (t *Tailer) SetOption(options ...Option) error {
	for _, option := range options {
		if option == nil {
			return ErrNilOption
		}
		if err := option.apply(t); err != nil {
			return err
		}
	}
	return nil
}

var ErrUnsupportedURLScheme = errors.New("unsupported URL scheme")

// AddPattern adds a pattern to the list of patterns to filter filenames against.
func (t *Tailer) AddPattern(pattern string) error {
	u, err := url.Parse(pattern)
	if err != nil {
		return err
	}

	path := pattern
	switch u.Scheme {
	default:
		t.logger.Debug("AddPattern: unsupported URL scheme, treating as path", "pattern", pattern, "scheme", u.Scheme, "err", ErrUnsupportedURLScheme)
		// Leave path alone per log message
	case "unix", "unixgram", "tcp", "udp":
		// Keep the scheme.
		t.logger.Debug("AddPattern: is a socket", "pattern", path)
		return t.TailPath(path)
	case "", "file":
		// Leave path alone; may contain globs
	}
	if logstream.IsStdinPattern(pattern) {
		// stdin is not really a socket, but it is handled by this codepath and should not be in the globs.
		t.logger.Debug("AddPattern: is stdin", "pattern", pattern)
		return t.TailPath(pattern)
	}
	path, err = filepath.Abs(path)
	if err != nil {
		t.logger.Debug("AddPattern: couldn't canonicalize path", "path", path, "err", err)
		return err
	}
	t.logger.Debug("AddPattern: is a file-like pattern", "path", path)
	if filepath.Base(path) == "*" {
		// A trailing wildcard cannot tell log rotation (log -> log.1) from a new file being created.
		t.logger.Warn("AddPattern: glob pattern ends with a wildcard; rotated logs may be read as new files", "pattern", pattern)
	}
	t.globPatternsMu.Lock()
	t.globPatterns[path] = struct{}{}
	t.globPatternsMu.Unlock()
	t.pollLogPattern(path)
	return nil
}

func (t *Tailer) Ignore(pathname string) bool {
	absPath, err := filepath.Abs(pathname)
	if err != nil {
		t.logger.Debug("Ignore: couldn't get absolute path", "pathname", pathname, "err", err)
		return true
	}
	fi, err := os.Stat(absPath)
	if err != nil {
		t.logger.Debug("Ignore: couldn't stat", "pathname", pathname, "err", err)
		return true
	}
	if fi.Mode().IsDir() {
		t.logger.Debug("Ignore: is a folder", "pathname", pathname)
		return true
	}
	return t.ignoreRegexPattern != nil && t.ignoreRegexPattern.MatchString(fi.Name())
}

func (t *Tailer) SetIgnorePattern(pattern string) error {
	if len(pattern) == 0 {
		return nil
	}
	t.logger.Debug("Set filename ignore regex pattern", "pattern", pattern)
	ignoreRegexPattern, err := regexp.Compile(pattern)
	if err != nil {
		t.logger.Debug("Couldn't compile regex", "pattern", pattern, "err", err)
		fmt.Printf("error: %v\n", err)
		return err
	}
	t.ignoreRegexPattern = ignoreRegexPattern
	return nil
}

// TailPath registers a filesystem pathname to be tailed.
func (t *Tailer) TailPath(pathname string) (err error) {
	t.logstreamsMu.Lock()
	defer t.logstreamsMu.Unlock()
	if _, ok := t.logstreams[pathname]; ok {
		t.logger.Debug("already got a logstream", "pathname", pathname)
		return nil
	}
	_, span := tailerTracer.Start(t.ctx, "tailer.TailPath")
	defer func() {
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
		}
		span.End()
	}()
	if span.IsRecording() {
		span.SetAttributes(attribute.String("log.path", pathname))
	}
	l, err := logstream.New(t.ctx, &t.wg, t.logstreamPollWaker, pathname, t.oneShot)
	if err != nil {
		return err
	}
	t.logstreams[pathname] = l
	t.wg.Add(1)
	// Start a goroutine to move lines from the logstream to the main Tailer
	// output and remove the stream from the map when the channel closes.
	go func() {
		defer t.wg.Done()
		for line := range l.Lines() {
			t.lines <- line
		}
		t.logstreamsMu.Lock()
		delete(t.logstreams, pathname)
		logCount.Add(-1)
		t.logstreamsMu.Unlock()
	}()
	t.logger.Info("Tailing", "pathname", pathname)
	logCount.Add(1)
	return nil
}

// pollLogPattern runs a permanent goroutine to poll for new log files that
// match `pattern`.  It is on the subroutine waitgroup as we do not want to
// shut down the tailer when there are outstanding patterns to poll for.
func (t *Tailer) pollLogPattern(pattern string) {
	if err := t.doPatternGlob(pattern); err != nil {
		t.logger.Info("pollPattern: glob failed", "pattern", pattern, "err", err)
	}
	if t.logPatternPollWaker == nil {
		t.logger.Info("pollPattern: log pattern polling disabled by no waker", "pattern", pattern)
		return
	}
	t.wg.Add(1)
	go func() {
		defer t.wg.Done()
		<-t.initDone
		if t.oneShot {
			t.logger.Info("pollPattern: no polling loop in oneshot mode", "pattern", pattern)
			return
		}
		t.logger.Debug("pollPattern: starting log pattern poll loop", "pattern", pattern)
		for {
			select {
			case <-t.ctx.Done():
				return
			case <-t.logPatternPollWaker.Wake():
				if err := t.doPatternGlob(pattern); err != nil {
					t.logger.Info("pollPattern: glob failed", "pattern", pattern, "err", err)
				}
			}
		}
	}()
}

// doPatternGlob matches a glob-style pattern against the filesystem and issues
// a TailPath for any files that match.
func (t *Tailer) doPatternGlob(pattern string) error {
	matches, err := filepath.Glob(pattern)
	if err != nil {
		return err
	}
	t.logger.Debug("doPatternGlob: glob matches", "pattern", pattern, "matches", matches)
	for _, pathname := range matches {
		if t.Ignore(pathname) {
			continue
		}
		absPath, err := filepath.Abs(pathname)
		if err != nil {
			t.logger.Debug("doPatternGlob: couldn't get absolute path", "pattern", pattern, "pathname", pathname, "err", err)
			continue
		}
		t.logger.Debug("doPatternGlob: tailable path", "pattern", pattern, "absPath", absPath)
		if err := t.TailPath(absPath); err != nil {
			t.logger.Info("TailPath failed", "err", err)
		}
	}
	return nil
}
