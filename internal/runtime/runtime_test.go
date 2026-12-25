// Copyright 2015 Google Inc. All Rights Reserved.
// This file is available under the Apache license.

package runtime

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang/glog"
	"github.com/jaqx0r/mtail/internal/logline"
	"github.com/jaqx0r/mtail/internal/metrics"
	"github.com/jaqx0r/mtail/internal/testutil"
)

func TestNewRuntime(t *testing.T) {
	store := metrics.NewStore()
	lines := make(chan *logline.LogLine)
	var wg sync.WaitGroup
	_, err := New(lines, &wg, "", store)
	testutil.FatalIfErr(t, err)
	close(lines)
	wg.Wait()
}

func TestNewRuntimeErrors(t *testing.T) {
	store := metrics.NewStore()
	lines := make(chan *logline.LogLine)
	var wg sync.WaitGroup
	_, err := New(lines, nil, "", store)
	if err == nil {
		t.Error("New(..., nil) expecting error, got nil")
	}
	_, err = New(lines, &wg, "", nil)
	if err == nil {
		t.Error("New(..., nil) expecting error, got nil")
	}
}

func TestCompileAndRun(t *testing.T) {
	testProgram := "/$/ {}\n"
	store := metrics.NewStore()
	lines := make(chan *logline.LogLine)
	var wg sync.WaitGroup
	l, err := New(lines, &wg, "", store)
	testutil.FatalIfErr(t, err)
	if err := l.CompileAndRun("Test", strings.NewReader(testProgram)); err != nil {
		t.Errorf("CompileAndRun returned error: %s", err)
	}
	l.handleMu.Lock()
	if len(l.handles) < 1 {
		t.Errorf("no vm handles: %v", l.handles)
	}
	l.handleMu.Unlock()
	l.handleMu.Lock()
	h := l.handles["Test"]
	if h == nil {
		t.Errorf("No handle for Test: %v", l.handles)
	}
	l.handleMu.Unlock()
	close(lines)
	wg.Wait()
}

var testProgram = "/$/ {}\n"

var testProgFiles = []string{
	"test.wrongext",
	"test.mtail",
	".test",
}

func TestLoadProg(t *testing.T) {
	store := metrics.NewStore()
	tmpDir := testutil.TestTempDir(t)

	lines := make(chan *logline.LogLine)
	var wg sync.WaitGroup
	l, err := New(lines, &wg, tmpDir, store)
	testutil.FatalIfErr(t, err)

	for _, name := range testProgFiles {
		f := testutil.TestOpenFile(t, filepath.Join(tmpDir, name))
		n, err := f.WriteString(testProgram)
		testutil.FatalIfErr(t, err)
		glog.Infof("Wrote %d bytes", n)
		err = l.LoadProgram(filepath.Join(tmpDir, name))
		testutil.FatalIfErr(t, err)
		f.Close()
	}
	close(lines)
	wg.Wait()
}

func TestLogLineFilter(t *testing.T) {

	tests := []struct {
		lines       []*logline.LogLine
		logmappings map[uint32]struct{}
		expected    []*logline.LogLine
	}{
		{
			// Test case where one file is processed and one not.
			lines: []*logline.LogLine{
				{
					Filenamehash: 12345,
					Line:         []byte("This is a valid log line"),
				},
				{
					Filenamehash: 67890,
					Line:         []byte("This log line should be ignored"),
				},
			},
			expected: []*logline.LogLine{
				{
					Filenamehash: 12345,
					Line:         []byte("This is a valid log line"),
				},
			},
			logmappings: map[uint32]struct{}{
				12345: {}, // This maps to the first line.
			},
		},
		{
			// Test case where both file are processed.
			lines: []*logline.LogLine{
				{
					Filenamehash: 12345,
					Line:         []byte("This is a valid log line"),
				},
				{
					Filenamehash: 67890,
					Line:         []byte("This is a valid log line"),
				},
			},
			expected: []*logline.LogLine{
				{
					Filenamehash: 12345,
					Line:         []byte("This is a valid log line"),
				},
				{
					Filenamehash: 67890,
					Line:         []byte("This is a valid log line"),
				},
			},
			logmappings: map[uint32]struct{}{
				12345: {}, // This maps to the first line.
				67890: {}, // This maps to the first line.
			},
		},
		{
			// Test case where file process because no mapping.
			lines: []*logline.LogLine{
				{
					Filenamehash: 12345,
					Line:         []byte("This is a valid log line"),
				},
			},
			expected: []*logline.LogLine{
				{
					Filenamehash: 12345,
					Line:         []byte("This is a valid log line"),
				},
			},
			logmappings: map[uint32]struct{}{}, // empty to all logs match
		},
		{
			// empty test case
			lines:       []*logline.LogLine{},
			expected:    []*logline.LogLine{},
			logmappings: map[uint32]struct{}{}, // empty to all logs match
		},
	}

	for _, tc := range tests {
		// Create a channel for log lines.
		lines := make(chan *logline.LogLine, len(tc.lines))
		for _, line := range tc.lines {
			lines <- line
		}
		close(lines)

		var wg sync.WaitGroup

		store := metrics.NewStore()
		// Create a Runtime instance with a logmapping for the first line.
		r, err := New(lines, &wg, "", store)
		testutil.FatalIfErr(t, err)

		// Add a logmapping for the first line.
		r.logmappings["test_program"] = tc.logmappings

		// Add a mock program handle for "test_program".
		linesReceived := make(chan *logline.LogLine, len(tc.expected))

		// Start processing lines.
		wg.Add(1)
		go func() {
			defer wg.Done()
			for line := range lines {
				if _, ok := r.logmappings["test_program"][line.Filenamehash]; ok {
					linesReceived <- line
				}
			}
		}()

		// Wait for the Runtime to finish processing.
		wg.Wait()

		// Validate the lines received by the "test_program" handle.

		testutil.ExpectLinesReceivedNoDiff(t, tc.expected, linesReceived)
	}

}

func TestProgzHandlerEscaping(t *testing.T) {
	tests := []struct {
		name         string
		progName     string
		expectedHTML string
	}{
		{
			name:         "normal program name",
			progName:     "test.mtail",
			expectedHTML: "<ul>\n<li><a href=\"?prog=test.mtail\">test.mtail</a></li>\n</ul>\n",
		},
		{
			name:         "xss tag and attribute breakout",
			progName:     "\"><img src=x onerror=alert(1)>.mtail",
			expectedHTML: "<ul>\n<li><a href=\"?prog=%22%3e%3cimg%20src%3dx%20onerror%3dalert%281%29%3e.mtail\">&#34;&gt;&lt;img src=x onerror=alert(1)&gt;.mtail</a></li>\n</ul>\n",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			store := metrics.NewStore()
			lines := make(chan *logline.LogLine)
			var wg sync.WaitGroup
			r, err := New(lines, &wg, "", store)
			testutil.FatalIfErr(t, err)
			defer func() {
				close(lines)
				wg.Wait()
			}()

			err = r.CompileAndRun(tc.progName, strings.NewReader("/$/ {}\n"))
			testutil.FatalIfErr(t, err)

			req := httptest.NewRequest(http.MethodGet, "/progz", nil)
			rec := httptest.NewRecorder()
			r.ProgzHandler(rec, req)

			res := rec.Result()
			testutil.ExpectNoDiff(t, http.StatusOK, res.StatusCode)
			testutil.ExpectNoDiff(t, "text/html; charset=utf-8", res.Header.Get("Content-Type"))
			testutil.ExpectNoDiff(t, tc.expectedHTML, rec.Body.String())

			progReq := httptest.NewRequest(http.MethodGet, "/progz?prog="+url.QueryEscape(tc.progName), nil)
			progRec := httptest.NewRecorder()
			r.ProgzHandler(progRec, progReq)

			progRes := progRec.Result()
			testutil.ExpectNoDiff(t, http.StatusOK, progRes.StatusCode)
			testutil.ExpectNoDiff(t, "text/plain; charset=utf-8", progRes.Header.Get("Content-Type"))
			testutil.ExpectNoDiff(t, "nosniff", progRes.Header.Get("X-Content-Type-Options"))
		})
	}
}

func TestRuntimeParseTime(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip("Skipping, timezone database not available:", err)
	}

	nowUTCYear := time.Now().Year()
	nowBerlinYear := time.Now().In(berlin).Year()

	tests := []struct {
		name                 string
		loc                  *time.Location
		syslogUseCurrentYear bool
		layout               string
		value                string
		want                 time.Time
		wantErr              bool
	}{
		{
			name:   "with timezone",
			loc:    berlin,
			layout: "2006/01/02 15:04:05",
			value:  "2012/01/18 06:25:00",
			want:   time.Date(2012, 1, 18, 6, 25, 0, 0, berlin),
		},
		{
			name:   "without timezone",
			layout: "2006/01/02 15:04:05",
			value:  "2012/01/18 06:25:00",
			want:   time.Date(2012, 1, 18, 6, 25, 0, 0, time.UTC),
		},
		{
			name:                 "yearless syslog with current year",
			syslogUseCurrentYear: true,
			layout:               "Jan _2 15:04:05",
			value:                "Jan  2 03:04:05",
			want:                 time.Date(nowUTCYear, time.January, 2, 3, 4, 5, 0, time.UTC),
		},
		{
			name:                 "yearless syslog with current year and timezone",
			loc:                  berlin,
			syslogUseCurrentYear: true,
			layout:               "Jan _2 15:04:05",
			value:                "Jan  2 03:04:05",
			want:                 time.Date(nowBerlinYear, time.January, 2, 3, 4, 5, 0, berlin),
		},
		{
			name:                 "yearless syslog disabled",
			syslogUseCurrentYear: false,
			layout:               "Jan _2 15:04:05",
			value:                "Jan  2 03:04:05",
			want:                 time.Date(0, time.January, 2, 3, 4, 5, 0, time.UTC),
		},
		{
			name:    "invalid timestamp",
			layout:  "2006/01/02 15:04:05",
			value:   "not-a-timestamp",
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := &Runtime{
				overrideLocation:     tc.loc,
				syslogUseCurrentYear: tc.syslogUseCurrentYear,
			}
			got, err := r.ParseTime(tc.layout, tc.value)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ParseTime(%q, %q) = %v, nil; want error", tc.layout, tc.value, got)
				}
				return
			}
			testutil.FatalIfErr(t, err)
			if !got.Equal(tc.want) || got.Location().String() != tc.want.Location().String() {
				t.Errorf("ParseTime(%q, %q) = %v (%s), want %v (%s)", tc.layout, tc.value, got, got.Location(), tc.want, tc.want.Location())
			}
		})
	}
}
