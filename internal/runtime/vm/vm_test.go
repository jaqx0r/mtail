// Copyright 2011 Google Inc. All Rights Reserved.
// This file is available under the Apache license.

package vm

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/jaqx0r/mtail/internal/logline"
	"github.com/jaqx0r/mtail/internal/metrics"
	"github.com/jaqx0r/mtail/internal/metrics/datum"
	"github.com/jaqx0r/mtail/internal/runtime/code"
	"github.com/jaqx0r/mtail/internal/runtime/ipset"
	"github.com/jaqx0r/mtail/internal/testutil"
)

var instructions = []struct {
	name          string
	i             code.Instr
	re            []*regexp.Regexp
	str           []string
	reversedStack []interface{} // stack is inverted to be pushed onto vm stack

	expectedStack  []interface{}
	expectedThread thread
}{
	{
		"match",
		code.Instr{Opcode: code.Match, Operand: 0, SourceLine: 0},
		[]*regexp.Regexp{regexp.MustCompile("a*b")},
		[]string{},
		[]interface{}{},
		[]interface{}{true},
		thread{pc: 0, matches: []matchResult{{text: []byte("aaaab"), indices: []int{0, 5}}}},
	},
	{
		"cmp lt",
		code.Instr{Opcode: code.Cmp, Operand: -1, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{1, "2"},
		[]interface{}{true},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"cmp eq",
		code.Instr{Opcode: code.Cmp, Operand: 0, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{"2", "2"},
		[]interface{}{true},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"cmp gt",
		code.Instr{Opcode: code.Cmp, Operand: 1, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{2, 1},
		[]interface{}{true},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"cmp le",
		code.Instr{Opcode: code.Cmp, Operand: 1, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{2, "2"},
		[]interface{}{false},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"cmp ne",
		code.Instr{Opcode: code.Cmp, Operand: 0, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{"1", "2"},
		[]interface{}{false},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"cmp ge",
		code.Instr{Opcode: code.Cmp, Operand: -1, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{2, 2},
		[]interface{}{false},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"cmp gt float float",
		code.Instr{Opcode: code.Cmp, Operand: 1, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{"2.0", "1.0"},
		[]interface{}{true},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"cmp gt float int",
		code.Instr{Opcode: code.Cmp, Operand: 1, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{"1.0", "2"},
		[]interface{}{false},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"cmp gt int float",
		code.Instr{Opcode: code.Cmp, Operand: 1, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{"1", "2.0"},
		[]interface{}{false},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"cmp eq string string false",
		code.Instr{Opcode: code.Cmp, Operand: 0, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{"abc", "def"},
		[]interface{}{false},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"cmp eq string string true",
		code.Instr{Opcode: code.Cmp, Operand: 0, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{"abc", "abc"},
		[]interface{}{true},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"cmp gt float float",
		code.Instr{Opcode: code.Cmp, Operand: 1, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{2.0, 1.0},
		[]interface{}{true},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"cmp gt float int",
		code.Instr{Opcode: code.Cmp, Operand: 1, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{1.0, 2},
		[]interface{}{false},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"cmp gt int float",
		code.Instr{Opcode: code.Cmp, Operand: 1, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{1, 2.0},
		[]interface{}{false},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"jnm",
		code.Instr{Opcode: code.Jnm, Operand: 37, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{false},
		[]interface{}{},
		thread{pc: 37, matches: []matchResult{}},
	},
	{
		"jm",
		code.Instr{Opcode: code.Jm, Operand: 37, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{false},
		[]interface{}{},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"jmp",
		code.Instr{Opcode: code.Jmp, Operand: 37, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{},
		[]interface{}{},
		thread{pc: 37, matches: []matchResult{}},
	},
	{
		"strptime",
		code.Instr{Opcode: code.Strptime, Operand: 0, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{"2012/01/18 06:25:00", "2006/01/02 15:04:05"},
		[]interface{}{},
		thread{
			pc: 0, time: time.Date(2012, 1, 18, 6, 25, 0, 0, time.UTC),
			matches: []matchResult{},
		},
	},
	{
		"iadd",
		code.Instr{Opcode: code.Iadd, Operand: 0, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{2, 1},
		[]interface{}{int64(3)},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"isub",
		code.Instr{Opcode: code.Isub, Operand: 0, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{2, 1},
		[]interface{}{int64(1)},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"imul",
		code.Instr{Opcode: code.Imul, Operand: 0, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{2, 1},
		[]interface{}{int64(2)},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"idiv",
		code.Instr{Opcode: code.Idiv, Operand: 0, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{4, 2},
		[]interface{}{int64(2)},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"imod",
		code.Instr{Opcode: code.Imod, Operand: 0, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{4, 2},
		[]interface{}{int64(0)},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"imod 2",
		code.Instr{Opcode: code.Imod, Operand: 0, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{3, 2},
		[]interface{}{int64(1)},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"tolower",
		code.Instr{Opcode: code.Tolower, Operand: 0, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{"mIxeDCasE"},
		[]interface{}{"mixedcase"},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"length",
		code.Instr{Opcode: code.Length, Operand: 0, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{"1234"},
		[]interface{}{4},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"length 0",
		code.Instr{Opcode: code.Length, Operand: 0, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{""},
		[]interface{}{0},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"shl",
		code.Instr{Opcode: code.Shl, Operand: 0, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{2, 1},
		[]interface{}{int64(4)},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"shr",
		code.Instr{Opcode: code.Shr, Operand: 0, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{2, 1},
		[]interface{}{int64(1)},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"and",
		code.Instr{Opcode: code.And, Operand: 0, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{2, 1},
		[]interface{}{int64(0)},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"or",
		code.Instr{Opcode: code.Or, Operand: 0, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{2, 1},
		[]interface{}{int64(3)},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"xor",
		code.Instr{Opcode: code.Xor, Operand: 0, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{2, 1},
		[]interface{}{int64(3)},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"xor 2",
		code.Instr{Opcode: code.Xor, Operand: 0, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{2, 3},
		[]interface{}{int64(1)},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"xor 3",
		code.Instr{Opcode: code.Xor, Operand: 0, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{-1, 3},
		[]interface{}{int64(^3)},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"neg",
		code.Instr{Opcode: code.Neg, Operand: 0, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{0},
		[]interface{}{int64(-1)},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"not",
		code.Instr{Opcode: code.Not, Operand: 0, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{false},
		[]interface{}{true},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"pow",
		code.Instr{Opcode: code.Ipow, Operand: 0, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{2, 2},
		[]interface{}{int64(4)},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"s2i pop",
		code.Instr{Opcode: code.S2i, Operand: 1, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{"ff", 16},
		[]interface{}{int64(255)},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"s2i",
		code.Instr{Opcode: code.S2i, Operand: nil, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{"190"},
		[]interface{}{int64(190)},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"s2f",
		code.Instr{Opcode: code.S2f, Operand: nil, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{"1.0"},
		[]interface{}{float64(1.0)},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"i2f",
		code.Instr{Opcode: code.I2f, Operand: nil, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{1},
		[]interface{}{float64(1.0)},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"settime",
		code.Instr{Opcode: code.Settime, Operand: 0, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{int64(0)},
		[]interface{}{},
		thread{pc: 0, time: time.Unix(0, 0).UTC(), matches: []matchResult{}},
	},
	{
		"push int",
		code.Instr{Opcode: code.Push, Operand: 1, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{},
		[]interface{}{1},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"push float",
		code.Instr{Opcode: code.Push, Operand: 1.0, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{},
		[]interface{}{1.0},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"setmatched false",
		code.Instr{Opcode: code.Setmatched, Operand: false, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{},
		[]interface{}{},
		thread{matched: false, pc: 0, matches: []matchResult{}},
	},
	{
		"setmatched true",
		code.Instr{Opcode: code.Setmatched, Operand: true, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{},
		[]interface{}{},
		thread{matched: true, pc: 0, matches: []matchResult{}},
	},
	{
		"otherwise",
		code.Instr{Opcode: code.Otherwise, Operand: nil, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{},
		[]interface{}{true},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"fadd",
		code.Instr{Opcode: code.Fadd, Operand: nil, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{1.0, 2.0},
		[]interface{}{3.0},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"fsub",
		code.Instr{Opcode: code.Fsub, Operand: nil, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{1.0, 2.0},
		[]interface{}{-1.0},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"fmul",
		code.Instr{Opcode: code.Fmul, Operand: nil, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{1.0, 2.0},
		[]interface{}{2.0},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"fdiv",
		code.Instr{Opcode: code.Fdiv, Operand: nil, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{1.0, 2.0},
		[]interface{}{0.5},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"fmod",
		code.Instr{Opcode: code.Fmod, Operand: nil, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{1.0, 2.0},
		[]interface{}{1.0},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"fpow",
		code.Instr{Opcode: code.Fpow, Operand: nil, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{2.0, 2.0},
		[]interface{}{4.0},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"getfilename",
		code.Instr{Opcode: code.Getfilename, Operand: nil, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{},
		[]interface{}{testFilename},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"i2s",
		code.Instr{Opcode: code.I2s, Operand: nil, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{1},
		[]interface{}{"1"},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"f2s",
		code.Instr{Opcode: code.F2s, Operand: nil, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{3.1},
		[]interface{}{"3.1"},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"cat",
		code.Instr{Opcode: code.Cat, Operand: 0, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{"first", "second"},
		[]interface{}{"firstsecond"},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"icmp gt false",
		code.Instr{Opcode: code.Icmp, Operand: 1, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{1, 2},
		[]interface{}{false},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"fcmp gt false",
		code.Instr{Opcode: code.Fcmp, Operand: 1, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{1.0, 2.0},
		[]interface{}{false},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"scmp eq false",
		code.Instr{Opcode: code.Scmp, Operand: 0, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{"abc", "def"},
		[]interface{}{false},
		thread{pc: 0, matches: []matchResult{}},
	},
	{
		"subst",
		code.Instr{Opcode: code.Subst, Operand: 0, SourceLine: 0},
		[]*regexp.Regexp{},
		[]string{},
		[]interface{}{"aa" /*old*/, "a" /*new*/, "caat"},
		[]interface{}{"cat"},
		thread{pc: 0, matches: []matchResult{}},
	},
}

const testFilename = "test"

// Testcode.Instrs tests that each instruction behaves as expected through one
// instruction cycle.
func TestInstrs(t *testing.T) {
	for _, tc := range instructions {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			var m []*metrics.Metric
			m = append(m,
				metrics.NewMetric("foo", "test", metrics.Counter, metrics.Int),
				metrics.NewMetric("bar", "test", metrics.Counter, metrics.Int),
				metrics.NewMetric("quux", "test", metrics.Gauge, metrics.Float))
			obj := &code.Object{Regexps: tc.re, Strings: tc.str, Metrics: m, Program: []code.Instr{tc.i}}
			v := New(tc.name, obj, nil)
			v.t = thread{}
			v.t.stack = make([]interface{}, 0)
			for _, item := range tc.reversedStack {
				v.t.Push(item)
			}
			v.t.matches = make([]matchResult, len(obj.Regexps))
			v.input = logline.New(context.Background(), testFilename, logline.GetHash(testFilename), []byte("aaaab"))
			v.execute(&v.t, tc.i)
			if v.terminate {
				t.Fatalf("Execution failed, see info log.")
			}

			testutil.ExpectNoDiff(t, tc.expectedStack, v.t.stack)

			tc.expectedThread.stack = tc.expectedStack

			testutil.ExpectNoDiff(t, &tc.expectedThread, &v.t, testutil.AllowUnexported(thread{}), testutil.AllowUnexported(matchResult{}))
		})
	}
}

// makeVM is a helper method for construction a single-instruction VM.
func makeVM(i code.Instr, m []*metrics.Metric) *VM {
	obj := &code.Object{Metrics: m, Program: []code.Instr{i}}
	v := New("test", obj, nil)
	v.t = thread{}
	v.t.stack = make([]interface{}, 0)
	v.t.matches = make([]matchResult, 0)
	v.t.keysBuf = make([]string, 64)
	v.input = logline.New(context.Background(), testFilename, logline.GetHash(testFilename), []byte("aaaab"))
	return v
}

// makeMetrics returns a few useful metrics for observing under test.
func makeMetrics() []*metrics.Metric {
	var m []*metrics.Metric
	m = append(m,
		metrics.NewMetric("a", "tst", metrics.Counter, metrics.Int),
		metrics.NewMetric("b", "tst", metrics.Counter, metrics.Float),
		metrics.NewMetric("c", "tst", metrics.Gauge, metrics.String),
		metrics.NewMetric("d", "tst", metrics.Histogram, metrics.Float),
	)
	return m
}

type datumStoreTests struct {
	name     string
	i        code.Instr
	d        int // index of a metric in makeMetrics
	setup    func(t *thread, d datum.Datum)
	expected string
}

// code.Instructions with datum store side effects.
func TestDatumSetInstrs(t *testing.T) {
	tests := []datumStoreTests{
		{
			name: "simple inc",
			i:    code.Instr{Opcode: code.Inc, Operand: nil, SourceLine: 0},
			d:    0,
			setup: func(t *thread, d datum.Datum) {
				t.Push(d)
			},
			expected: "1",
		},
		{
			name: "inc by int",
			i:    code.Instr{Opcode: code.Inc, Operand: 0, SourceLine: 0},
			d:    0,
			setup: func(t *thread, d datum.Datum) {
				t.Push(d)
				t.Push(2)
			},
			expected: "2",
		},
		{
			name: "inc by str",
			i:    code.Instr{Opcode: code.Inc, Operand: 0, SourceLine: 0},
			d:    0,
			setup: func(t *thread, d datum.Datum) {
				t.Push(d)
				t.Push("4")
			},
			expected: "4",
		},
		{
			name: "iset",
			i:    code.Instr{Opcode: code.Iset, Operand: nil, SourceLine: 0},
			d:    0,
			setup: func(t *thread, d datum.Datum) {
				t.Push(d)
				t.Push(2)
			},
			expected: "2",
		},
		{
			name: "iset str",
			i:    code.Instr{Opcode: code.Iset, Operand: nil, SourceLine: 0},
			d:    0,
			setup: func(t *thread, d datum.Datum) {
				t.Push(d)
				t.Push("3")
			},
			expected: "3",
		},
		{
			name: "fset",
			i:    code.Instr{Opcode: code.Fset, Operand: nil, SourceLine: 0},
			d:    1,
			setup: func(t *thread, d datum.Datum) {
				t.Push(d)
				t.Push(3.1)
			},
			expected: "3.1",
		},
		{
			name: "fset str",
			i:    code.Instr{Opcode: code.Fset, Operand: nil, SourceLine: 0},
			d:    1,
			setup: func(t *thread, d datum.Datum) {
				t.Push(d)
				t.Push("4.1")
			},
			expected: "4.1",
		},
		{
			name: "sset",
			i:    code.Instr{Opcode: code.Sset, Operand: nil, SourceLine: 0},
			d:    2,
			setup: func(t *thread, d datum.Datum) {
				t.Push(d)
				t.Push("4.1")
			},
			expected: "4.1",
		},
		{
			name: "dec",
			i:    code.Instr{Opcode: code.Dec, Operand: nil, SourceLine: 0},
			d:    0,
			setup: func(t *thread, d datum.Datum) {
				datum.SetInt(d, 1, time.Now())
				t.Push(d)
			},
			expected: "0",
		},
		{
			name: "set hist",
			i:    code.Instr{Opcode: code.Fset, Operand: nil, SourceLine: 0},
			d:    3,
			setup: func(t *thread, d datum.Datum) {
				t.Push(d)
				t.Push(3.1)
			},
			expected: "3.1",
		},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			m := makeMetrics()
			v := makeVM(test.i, m)
			d, err := m[test.d].GetDatum()
			testutil.FatalIfErr(t, err)
			test.setup(&v.t, d)
			v.execute(&v.t, v.prog[0])
			if v.terminate {
				t.Fatalf("Execution failed, see INFO log.")
			}
			d, err = m[test.d].GetDatum()
			testutil.FatalIfErr(t, err)
			if d.ValueString() != test.expected {
				t.Errorf("unexpected value for datum %#v, want: %s, got %s", d, test.expected, d.ValueString())
			}
		})
	}
}

type stubEnv struct {
	calls int
	tm    time.Time
	err   error
}

func (s *stubEnv) ParseTime(_, _ string) (time.Time, error) {
	s.calls++
	return s.tm, s.err
}

func TestStrptimeEnv(t *testing.T) {
	wantTime := time.Date(2012, 1, 18, 6, 25, 0, 0, time.UTC)
	parseErr := errors.New("parse failed")

	tests := []struct {
		name      string
		env       *stubEnv
		wantTime  time.Time
		wantCalls int
		wantTerm  bool
	}{
		{
			name:      "caches successful parse",
			env:       &stubEnv{tm: wantTime},
			wantTime:  wantTime,
			wantCalls: 1,
			wantTerm:  false,
		},
		{
			name:      "does not cache failed parse",
			env:       &stubEnv{err: parseErr},
			wantTime:  time.Time{},
			wantCalls: 2,
			wantTerm:  true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			obj := &code.Object{Program: []code.Instr{{Opcode: code.Strptime, Operand: 0, SourceLine: 0}}}
			v := New("strptimeenv", obj, tc.env)
			v.t = thread{}
			v.t.stack = make([]interface{}, 0)

			for range 2 {
				v.terminate = false
				v.t.Push("2012/01/18 06:25:00")
				v.t.Push("2006/01/02 15:04:05")
				v.execute(&v.t, obj.Program[0])
				if v.terminate != tc.wantTerm {
					t.Fatalf("terminate = %v, want %v", v.terminate, tc.wantTerm)
				}
				if v.t.time != tc.wantTime {
					t.Errorf("time = %v, want %v", v.t.time, tc.wantTime)
				}
			}

			if tc.env.calls != tc.wantCalls {
				t.Errorf("ParseTime calls = %d, want %d", tc.env.calls, tc.wantCalls)
			}
			if tc.wantTerm && !strings.Contains(v.RuntimeErrorString(), parseErr.Error()) {
				t.Errorf("RuntimeErrorString() = %q, want substring %q", v.RuntimeErrorString(), parseErr.Error())
			}
		})
	}
}

// code.Instructions with datum retrieve.
func TestDatumFetchInstrs(t *testing.T) {
	var m []*metrics.Metric
	m = append(m,
		metrics.NewMetric("a", "tst", metrics.Counter, metrics.Int),
		metrics.NewMetric("b", "tst", metrics.Counter, metrics.Float),
		metrics.NewMetric("c", "tst", metrics.Text, metrics.String))

	{
		// iget
		v := makeVM(code.Instr{Opcode: code.Iget, Operand: nil, SourceLine: 0}, m)
		d, err := m[0].GetDatum()
		testutil.FatalIfErr(t, err)
		datum.SetInt(d, 37, time.Now())
		v.t.Push(d)
		v.execute(&v.t, v.prog[0])
		if v.terminate {
			t.Fatalf("Execution failed, see info log.")
		}
		i, err := v.t.PopInt()
		if err != nil {
			t.Fatalf("Execution failed, see info; %v", err)
		}
		if i != 37 {
			t.Errorf("unexpected value %d", i)
		}
	}

	{
		// fget
		v := makeVM(code.Instr{Opcode: code.Fget, Operand: nil, SourceLine: 0}, m)
		d, err := m[1].GetDatum()
		testutil.FatalIfErr(t, err)
		datum.SetFloat(d, 12.1, time.Now())
		v.t.Push(d)
		v.execute(&v.t, v.prog[0])
		if v.terminate {
			t.Fatalf("Execution failed, see info log.")
		}
		i, err := v.t.PopFloat()
		if err != nil {
			t.Fatalf("Execution failed, see info: %v", err)
		}
		if i != 12.1 {
			t.Errorf("unexpected value %f", i)
		}
	}

	{
		// sget
		v := makeVM(code.Instr{Opcode: code.Sget, Operand: nil, SourceLine: 0}, m)
		d, err := m[2].GetDatum()
		testutil.FatalIfErr(t, err)
		datum.SetString(d, "aba", time.Now())
		v.t.Push(d)
		v.execute(&v.t, v.prog[0])
		if v.terminate {
			t.Fatalf("Execution failed, see info log.")
		}
		i, err := v.t.PopString()
		if err != nil {
			t.Fatalf("Execution failed, see info log: %v", err)
		}
		if i != "aba" {
			t.Errorf("unexpected value %q", i)
		}
	}
}

func TestDeleteInstrs(t *testing.T) {
	var m []*metrics.Metric
	m = append(m,
		metrics.NewMetric("a", "tst", metrics.Counter, metrics.Int, "a"),
	)

	_, err := m[0].GetDatum("z")
	testutil.FatalIfErr(t, err)

	v := makeVM(code.Instr{Opcode: code.Expire, Operand: 1, SourceLine: 0}, m)
	v.t.Push(time.Hour)
	v.t.Push("z")
	v.t.Push(m[0])
	v.execute(&v.t, v.prog[0])
	if v.terminate {
		t.Fatal("execution failed, see info log")
	}
	lv := m[0].FindLabelValueOrNil([]string{"z"})
	if lv == nil {
		t.Fatalf("couldn;t find label value in metric %#v", m[0])
	}
	if lv.Expiry != time.Hour {
		t.Fatalf("Expiry not correct, is %v", lv.Expiry)
	}
}

func TestTimestampInstr(t *testing.T) {
	var m []*metrics.Metric
	now := time.Now().UTC()
	v := makeVM(code.Instr{Opcode: code.Timestamp, Operand: nil, SourceLine: 0}, m)
	v.execute(&v.t, v.prog[0])
	if v.terminate {
		t.Fatal("execution failed, see info log")
	}
	tos := time.Unix(v.t.Pop().(int64), 0).UTC()
	if now.Before(tos) {
		t.Errorf("Expecting timestamp to be after %s, was %s", now, tos)
	}

	newT := time.Unix(37, 0).UTC()
	v.t.time = newT
	v.execute(&v.t, v.prog[0])

	if v.terminate {
		t.Fatal("execution failed, see info log")
	}
	tos = time.Unix(v.t.Pop().(int64), 0).UTC()
	if tos != newT {
		t.Errorf("Expecting timestamp to be %s, was %s", newT, tos)
	}
}

func TestProcessLogLineDoesNotPinLargeCaptureGroup(t *testing.T) {
	// Build a program that matches a regex, captures a substring, and stores it
	// as a metric label key via Dload.  The stored key must not pin the original
	// log line's backing array.
	re := regexp.MustCompile(`.(KEY).`)

	m := []*metrics.Metric{
		metrics.NewMetric("m", "tst", metrics.Counter, metrics.Int, "label"),
	}
	prog := []code.Instr{
		{Opcode: code.Match, Operand: 0, SourceLine: 0},
		{Opcode: code.Push, Operand: 0, SourceLine: 0},    // Index of capture group
		{Opcode: code.Capref, Operand: 1, SourceLine: 0},  // Capture group 1
		{Opcode: code.Push, Operand: m[0], SourceLine: 0}, // Metric object
		{Opcode: code.Dload, Operand: 1, SourceLine: 0},   // 1 label
	}

	obj := &code.Object{
		Metrics:       m,
		Program:       prog,
		Regexps:       []*regexp.Regexp{re},
		MaxDimensions: 1,
	}
	v := New("leaktest", obj, nil)

	// Allocate a large log line (~200KB).  The regex `.(KEY).` matches
	// "aKEYb" and captures "KEY".  Save the data pointer of the capture to
	// compare against the stored label value later.
	const offset = 100000
	large := strings.Repeat("x", offset) + "aKEYb" + strings.Repeat("y", 100000)
	capture := large[offset+1 : offset+4] // "KEY" — shares backing with large
	origPtr := unsafe.StringData(capture)

	v.ProcessLogLine(context.Background(), logline.New(context.Background(), "test", 0, []byte(large)))
	runtime.KeepAlive(large) // ensure large survives until ProcessLogLine completes

	// Retrieve the stored label value.
	lv := m[0].FindLabelValueOrNil([]string{"KEY"})
	t.Logf("LabelValues: %v\n", m[0].LabelValues)
	if lv == nil {
		t.Fatal("label value not found")
	}
	stored := lv.Labels[0]

	// Run GC after the last reference to large.  If strings.Clone was not
	// used, the stored key still pins the original backing array via the shared
	// data pointer.
	runtime.GC()

	// If the stored key shares the original backing array, its data pointer
	// matches.  If strings.Clone allocated a fresh copy, they differ.
	if unsafe.StringData(stored) == origPtr {
		t.Error("stored label key shares backing array with original log line; Dload should use strings.Clone to detach it")
	}
}

func TestProcessLogLineClearsInput(t *testing.T) {
	obj := &code.Object{Program: []code.Instr{}} // empty program returns immediately
	v := New("leaktest", obj, nil)
	line := logline.New(context.Background(), "test", 0, []byte("hello world"))

	v.ProcessLogLine(context.Background(), line)
	if v.input != nil {
		t.Error("v.input was not cleared after ProcessLogLine returned")
	}
	if v.t.pc != 0 {
		t.Errorf("v.t.pc = %d, want 0 after ProcessLogLine returned", v.t.pc)
	}
	if v.t.matched {
		t.Error("v.t.matched was not cleared after ProcessLogLine returned")
	}
	if len(v.t.stack) != 0 {
		t.Errorf("len(v.t.stack) = %d, want 0 after ProcessLogLine returned", len(v.t.stack))
	}
}

func TestInitProgramError(t *testing.T) {
	// InitProgram that triggers a runtime error (divide by zero)
	obj := &code.Object{
		Program: []code.Instr{{Opcode: code.Stop, SourceLine: 0}},
		InitProgram: []code.Instr{
			{Opcode: code.Push, Operand: int64(1), SourceLine: 0},
			{Opcode: code.Push, Operand: int64(0), SourceLine: 0},
			{Opcode: code.Idiv, SourceLine: 0},
		},
	}
	v := New("inittest", obj, nil)
	// Even if v.terminate is reset to false, New() completed successfully without crashing (null pointer dereference).
	if v == nil {
		t.Errorf("Expected VM to be created")
	}
}

func TestVMInstructionLimit(t *testing.T) {
	prog := []code.Instr{
		{Opcode: code.Jmp, Operand: 0, SourceLine: 0},
	}
	obj := &code.Object{Program: prog}
	v := New("limit_test", obj, nil)
	v.ProcessLogLine(context.Background(), logline.New(context.Background(), "test", 0, []byte("line")))
	if !strings.Contains(v.RuntimeErrorString(), "exceeded maximum instruction count") {
		t.Errorf("Expected instruction count limit error, got %q", v.RuntimeErrorString())
	}
}

func TestTextMetricLengthBound(t *testing.T) {
	m := metrics.NewMetric("text_metric", "tst", metrics.Gauge, metrics.String)
	d, err := m.GetDatum()
	testutil.FatalIfErr(t, err)
	longStr := strings.Repeat("a", 300)
	datum.SetString(d, longStr, time.Now())
	if got := datum.GetString(d); len(got) != 256 {
		t.Errorf("Expected string datum to be truncated to 256 bytes, got %d bytes", len(got))
	}
}

func TestIPMatchInstr(t *testing.T) {
	set, err := ipset.Parse("10.0.0.0/8, 2001:db8::/32")
	testutil.FatalIfErr(t, err)
	tests := []struct {
		name  string
		input interface{}
		want  bool
	}{
		{"ipv4 in set", "10.1.2.3", true},
		{"ipv4 not in set", "11.1.2.3", false},
		{"ipv6 in set", "2001:db8::1", true},
		{"ipv4-mapped ipv6 in set", "::ffff:10.0.0.1", true},
		{"not an address", "foo", false},
		{"int", 10, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			i := code.Instr{Opcode: code.IPMatch, Operand: 0, SourceLine: 0}
			v := makeVM(i, nil)
			v.ipsets = []*ipset.IPSet{set}
			v.t.Push(tc.input)
			v.execute(&v.t, i)
			if v.terminate {
				t.Fatalf("Execution failed: %s", v.RuntimeErrorString())
			}
			testutil.ExpectNoDiff(t, []interface{}{tc.want}, v.t.stack)
		})
	}
}

func TestCompareBool(t *testing.T) {
	tests := []struct {
		name string
		a, b bool
		op   int
		want bool
	}{
		{"false < false", false, false, -1, false},
		{"false < true", false, true, -1, true},
		{"true < false", true, false, -1, false},
		{"true < true", true, true, -1, false},
		{"false == false", false, false, 0, true},
		{"false == true", false, true, 0, false},
		{"true == false", true, false, 0, false},
		{"true == true", true, true, 0, true},
		{"false > false", false, false, 1, false},
		{"false > true", false, true, 1, false},
		{"true > false", true, false, 1, true},
		{"true > true", true, true, 1, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			i := code.Instr{Opcode: code.Cmp, Operand: tc.op, SourceLine: 0}
			v := makeVM(i, nil)
			v.t.Push(tc.a)
			v.t.Push(tc.b)
			v.execute(&v.t, i)
			if v.terminate {
				t.Fatalf("Execution failed: %s", v.RuntimeErrorString())
			}
			testutil.ExpectNoDiff(t, []interface{}{tc.want}, v.t.stack)
		})
	}
}

func TestStrptimeCaprefBounds(t *testing.T) {
	tests := []struct {
		name        string
		matches     []matchResult
		reIndex     int64
		capIndex    int
		errContains string
	}{
		{
			name:        "regex index out of range",
			matches:     []matchResult{},
			reIndex:     0,
			capIndex:    0,
			errContains: "No match result for regex index 0",
		},
		{
			name:        "regex not matched",
			matches:     []matchResult{{}},
			reIndex:     0,
			capIndex:    0,
			errContains: "No match result for regex index 0",
		},
		{
			name:        "capture group out of range",
			matches:     []matchResult{{text: []byte("2026-01-01"), indices: []int{0, 10}}},
			reIndex:     0,
			capIndex:    1,
			errContains: "Not enough capture groups matched",
		},
		{
			name:        "negative capture group",
			matches:     []matchResult{{text: []byte("2026-01-01"), indices: []int{0, 10}}},
			reIndex:     0,
			capIndex:    -1,
			errContains: "Not enough capture groups matched",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			i := code.Instr{Opcode: code.Strptime, Operand: 2, SourceLine: 0}
			v := makeVM(i, nil)
			v.t.matches = tc.matches
			v.t.Push(tc.reIndex)
			v.t.Push(tc.capIndex)
			v.t.Push(time.RFC3339)
			v.execute(&v.t, i)
			if !v.terminate {
				t.Fatalf("expected runtime error containing %q, got none", tc.errContains)
			}
			if !strings.Contains(v.RuntimeErrorString(), tc.errContains) {
				t.Errorf("expected error containing %q, got %q", tc.errContains, v.RuntimeErrorString())
			}
		})
	}
}

func TestTimeParseCacheInsertAndGet(t *testing.T) {
	var c timeParseCache
	want := time.Unix(100, 0).UTC()
	c.Add("ts1", want)
	got, ok := c.Get("ts1")
	if !ok || !got.Equal(want) {
		t.Fatalf("Get(ts1) = (%v, %v), want (%v, true)", got, ok, want)
	}
	if _, ok := c.Get("missing"); ok {
		t.Fatal("Get(missing) unexpectedly returned ok=true")
	}
}

func TestTimeParseCacheFIFOEviction(t *testing.T) {
	var c timeParseCache
	for i := 0; i < timeParseCacheSize; i++ {
		c.Add(fmt.Sprintf("ts%d", i), time.Unix(int64(i), 0).UTC())
	}
	// Adding one more evicts ts0.
	c.Add("overflow", time.Unix(999, 0).UTC())
	if _, ok := c.Get("ts0"); ok {
		t.Fatal("expected ts0 to be evicted")
	}
	if got, ok := c.Get("ts1"); !ok || !got.Equal(time.Unix(1, 0).UTC()) {
		t.Fatalf("expected ts1 to remain, got (%v, %v)", got, ok)
	}
	if got, ok := c.Get("overflow"); !ok || !got.Equal(time.Unix(999, 0).UTC()) {
		t.Fatalf("expected overflow to be present, got (%v, %v)", got, ok)
	}
}

func TestTimeParseCacheUpdateExistingWhenFull(t *testing.T) {
	var c timeParseCache
	for i := 0; i < timeParseCacheSize; i++ {
		c.Add(fmt.Sprintf("ts%d", i), time.Unix(int64(i), 0).UTC())
	}
	updated := time.Unix(4242, 0).UTC()
	c.Add("ts5", updated)
	if c.count != timeParseCacheSize {
		t.Fatalf("count = %d, want %d", c.count, timeParseCacheSize)
	}
	if got, ok := c.Get("ts0"); !ok || !got.Equal(time.Unix(0, 0).UTC()) {
		t.Fatalf("expected ts0 to remain after updating existing key, got (%v, %v)", got, ok)
	}
	if got, ok := c.Get("ts5"); !ok || !got.Equal(updated) {
		t.Fatalf("expected ts5 to be updated to %v, got (%v, %v)", updated, got, ok)
	}
}

func TestTimeParseCacheZeroAllocs(t *testing.T) {
	var c timeParseCache
	ts := time.Unix(1, 0).UTC()
	allocs := testing.AllocsPerRun(100, func() {
		c.Add("2026-01-01T00:00:00Z", ts)
		_, _ = c.Get("2026-01-01T00:00:00Z")
	})
	if allocs != 0 {
		t.Fatalf("AllocsPerRun = %v, want 0", allocs)
	}
}

func BenchmarkTimeParseCacheGetHit(b *testing.B) {
	var c timeParseCache
	ts := time.Unix(1, 0).UTC()
	keys := make([]string, timeParseCacheSize)
	for i := range keys {
		keys[i] = fmt.Sprintf("2026-01-01T00:00:%02d.%03dZ", i%60, i)
		c.Add(keys[i], ts)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, ok := c.Get(keys[i%len(keys)]); !ok {
			b.Fatal("expected cache hit")
		}
	}
}

func BenchmarkTimeParseCacheGetMiss(b *testing.B) {
	var c timeParseCache
	ts := time.Unix(1, 0).UTC()
	for i := 0; i < timeParseCacheSize; i++ {
		c.Add(fmt.Sprintf("2026-01-01T00:00:%02d.%03dZ", i%60, i), ts)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, ok := c.Get("2026-12-31T23:59:59.999Z"); ok {
			b.Fatal("expected cache miss")
		}
	}
}

func BenchmarkTimeParseCacheAdd(b *testing.B) {
	var c timeParseCache
	ts := time.Unix(1, 0).UTC()
	// Pre-generate keys outside the timed loop so we only measure Add.
	keys := make([]string, timeParseCacheSize*2)
	for i := range keys {
		keys[i] = fmt.Sprintf("2026-01-01T00:00:%02d.%03dZ", i%60, i)
	}
	for i := 0; i < timeParseCacheSize; i++ {
		c.Add(keys[i], ts)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c.Add(keys[i%len(keys)], ts)
	}
}

func TestDloadAllocsHit(t *testing.T) {
	m := metrics.NewMetric("hits", "tst", metrics.Counter, metrics.Int, "method", "path")
	i := code.Instr{Opcode: code.Dload, Operand: 2, SourceLine: 0}
	v := makeVM(i, []*metrics.Metric{m})
	// Prime the series so subsequent Dload calls hit an existing LabelValue.
	if _, err := m.GetDatum("GET", "/index.html"); err != nil {
		t.Fatal(err)
	}
	var method any = "GET"
	var path any = "/index.html"
	var metric any = m
	allocs := testing.AllocsPerRun(100, func() {
		v.t.Push(method)
		v.t.Push(path)
		v.t.Push(metric)
		v.execute(&v.t, i)
		_ = v.t.Pop()
	})
	// Remaining 2 allocs come from buildLabelValueKey in Metric.FindLabelValueOrNil.
	if allocs > 2 {
		t.Fatalf("AllocsPerRun = %v, want <= 2", allocs)
	}
}

func BenchmarkDloadHit(b *testing.B) {
	m := metrics.NewMetric("hits", "tst", metrics.Counter, metrics.Int, "method", "path")
	i := code.Instr{Opcode: code.Dload, Operand: 2, SourceLine: 0}
	v := makeVM(i, []*metrics.Metric{m})
	if _, err := m.GetDatum("GET", "/index.html"); err != nil {
		b.Fatal(err)
	}
	var method any = "GET"
	var path any = "/index.html"
	var metric any = m
	b.ReportAllocs()
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		v.t.Push(method)
		v.t.Push(path)
		v.t.Push(metric)
		v.execute(&v.t, i)
		_ = v.t.Pop()
	}
}

func BenchmarkDloadMiss(b *testing.B) {
	const batch = 1024
	i := code.Instr{Opcode: code.Dload, Operand: 2, SourceLine: 0}
	v := makeVM(i, nil)
	var method any = "GET"
	paths := make([]any, batch)
	for k := range paths {
		paths[k] = fmt.Sprintf("/path/%d", k)
	}
	m := metrics.NewMetric("misses", "tst", metrics.Counter, metrics.Int, "method", "path")
	var metric any = m
	b.ReportAllocs()
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		if n > 0 && n%batch == 0 {
			b.StopTimer()
			m = metrics.NewMetric("misses", "tst", metrics.Counter, metrics.Int, "method", "path")
			metric = m
			b.StartTimer()
		}
		v.t.Push(method)
		v.t.Push(paths[n%batch])
		v.t.Push(metric)
		v.execute(&v.t, i)
		_ = v.t.Pop()
	}
}

func BenchmarkProcessLogLine(b *testing.B) {
	re := regexp.MustCompile(`(\w+)`)
	m := []*metrics.Metric{metrics.NewMetric("lines", "tst", metrics.Counter, metrics.Int)}
	obj := &code.Object{
		Regexps: []*regexp.Regexp{re},
		Metrics: m,
		Program: []code.Instr{
			{Opcode: code.Match, Operand: 0, SourceLine: 0},
			{Opcode: code.Mload, Operand: 0, SourceLine: 0},
			{Opcode: code.Dload, Operand: 0, SourceLine: 0},
			{Opcode: code.Inc, Operand: nil, SourceLine: 0},
		},
	}
	v := New("bench", obj, nil)
	ctx := context.Background()
	line := logline.New(ctx, "test", 0, []byte("hello world"))
	b.ReportAllocs()
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		v.ProcessLogLine(ctx, line)
	}
}

func BenchmarkProcessLogLineEmpty(b *testing.B) {
	obj := &code.Object{
		Regexps: make([]*regexp.Regexp, 4),
		Program: []code.Instr{},
	}
	v := New("bench_empty", obj, nil)
	ctx := context.Background()
	line := logline.New(ctx, "test", 0, []byte("hello world"))
	b.ReportAllocs()
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		v.ProcessLogLine(ctx, line)
	}
}

func BenchmarkProcessLogLineEmptyAfterGC(b *testing.B) {
	obj := &code.Object{
		Regexps: make([]*regexp.Regexp, 4),
		Program: []code.Instr{},
	}
	v := New("bench_gc", obj, nil)
	ctx := context.Background()
	line := logline.New(ctx, "test", 0, []byte("hello world"))
	b.ReportAllocs()
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		if n%100 == 0 {
			b.StopTimer()
			runtime.GC()
			b.StartTimer()
		}
		v.ProcessLogLine(ctx, line)
	}
}

func TestProcessLogLineReleasesChunkAndCopiesCaptures(t *testing.T) {
	var pool sync.Pool
	c := logline.AcquireChunk(&pool, 64)
	c.Buf = append(c.Buf, "hello"...)

	re := regexp.MustCompile(`(\w+)`)
	m := metrics.NewMetric("t", "test", metrics.Text, metrics.String)
	obj := &code.Object{
		Regexps: []*regexp.Regexp{re},
		Metrics: []*metrics.Metric{m},
		Program: []code.Instr{
			{Opcode: code.Match, Operand: 0},
			{Opcode: code.Jnm, Operand: 6},
			{Opcode: code.Mload, Operand: 0},
			{Opcode: code.Dload, Operand: 0},
			{Opcode: code.Push, Operand: 0},
			{Opcode: code.Capref, Operand: 1},
			{Opcode: code.Sset, Operand: nil},
		},
	}
	v := New("test", obj, nil)

	line := logline.NewWithChunk(context.Background(), "test", 0, c.Buf, c)
	// Drop reader ref so only line holds c.
	c.Release()

	v.ProcessLogLine(context.Background(), line)

	// Chunk must be returned to the pool after ProcessLogLine completes.
	reused := logline.AcquireChunk(&pool, 64)
	if reused != c {
		t.Fatalf("chunk was not returned to pool after ProcessLogLine")
	}
	// Overwrite the pooled chunk buffer to prove the stored text metric copied.
	reused.Buf = append(reused.Buf, "XXXXX"...)
	reused.Release()

	d, err := m.GetDatum()
	if err != nil {
		t.Fatalf("GetDatum: %v", err)
	}
	if got := datum.GetString(d); got != "hello" {
		t.Errorf("stored text metric = %q after chunk overwrite, want %q", got, "hello")
	}
}
