// Copyright 2011 Google Inc. All Rights Reserved.
// This file is available under the Apache license.

// Package vm provides a virtual machine environment for executing
// mtail bytecode.
package vm

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/golang/glog"
	"github.com/jaqx0r/mtail/internal/logline"
	"github.com/jaqx0r/mtail/internal/metrics"
	"github.com/jaqx0r/mtail/internal/metrics/datum"
	"github.com/jaqx0r/mtail/internal/runtime/code"
	"github.com/jaqx0r/mtail/internal/runtime/ipset"
	"github.com/jaqx0r/mtail/internal/telemetry"
	"github.com/pkg/errors"
	"github.com/prometheus/client_golang/prometheus"
)

const timeParseCacheSize = 256

type timeParseEntry struct {
	key string
	val time.Time
}

// timeParseCache is a fixed-size ring buffer cache for strptime parse results.
// It uses FIFO eviction when the cache reaches capacity.
type timeParseCache struct {
	entries [timeParseCacheSize]timeParseEntry
	head    int
	count   int
}

// Get retrieves a cached parse result, scanning backward from the most recently added entry.
func (c *timeParseCache) Get(key string) (time.Time, bool) {
	for i := 1; i <= c.count; i++ {
		idx := (c.head - i + len(c.entries)) % len(c.entries)
		if c.entries[idx].key == key {
			return c.entries[idx].val, true
		}
	}
	return time.Time{}, false
}

// Add stores a parse result. If the cache is full, the oldest entry is overwritten.
func (c *timeParseCache) Add(key string, val time.Time) {
	for i := 0; i < c.count; i++ {
		if c.entries[i].key == key {
			c.entries[i].val = val
			return
		}
	}
	c.entries[c.head] = timeParseEntry{key: key, val: val}
	c.head = (c.head + 1) % len(c.entries)
	if c.count < len(c.entries) {
		c.count++
	}
}

var (
	ProgRuntimeErrors = telemetry.NewLabeledCounter("prog_runtime_errors_total", "Number of errors encountered when executing programs per source filename.", "prog")

	LineProcessingDurations = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Namespace: "mtail",
		Subsystem: "vm",
		Name:      "line_processing_duration_seconds",
		Help:      "VM line processing time distribution in seconds.",
		Buckets:   prometheus.ExponentialBuckets(0.00002, 2.0, 10),
	}, []string{"prog"})
)

type matchResult struct {
	text    string
	indices []int
}

func (m matchResult) captureGroup(n int) string {
	if m.indices[2*n] == -1 {
		return ""
	}
	return m.text[m.indices[2*n]:m.indices[2*n+1]]
}

type thread struct {
	pc      int           // Program counter.
	matched bool          // Flag set if any match has been found.
	matches []matchResult // Match result variables, accessed as text[indices[n]:indices[n+1]].
	time    time.Time     // Time register.
	stack   []interface{} // Data stack.
	keysBuf []string      // Pre-allocated buffer for dimension keys in Dload/Del/Expire.
}

// Env provides host runtime environment services to a VM.
type Env interface {
	ParseTime(layout, value string) (time.Time, error)
}

type defaultEnv struct{}

func (defaultEnv) ParseTime(layout, value string) (time.Time, error) {
	tm, err := time.Parse(layout, value)
	if err != nil {
		return time.Time{}, errors.Errorf("strptime (%v, %v, %v) failed: %s", layout, value, (*time.Location)(nil), err)
	}
	return tm, nil
}

// VM describes the virtual machine for each program.  It contains virtual
// segments of the executable bytecode, constant data (string and regular
// expressions), mutable state (metrics), and a stack for the current thread of
// execution.
type VM struct {
	name     string
	prog     []code.Instr
	initProg []code.Instr // Startup init program (from BEGIN blocks)

	re      []*regexp.Regexp  // Regular expression constants
	str     []string          // String constants
	ipsets  []*ipset.IPSet    // IP address set constants
	Metrics []*metrics.Metric // Metrics accessible to this program.

	timeMemos timeParseCache // memo of time string parse results

	threadPool sync.Pool // pool of re-used thread structs

	t *thread // Current thread of execution

	input *logline.LogLine // Log line input to this round of execution.

	terminate bool // Flag to stop the VM on this line of input.

	HardCrash bool // User settable flag to make the VM crash instead of recover on panic.

	runtimeErrorMu sync.RWMutex // protects runtimeError
	runtimeError   string       // records the last runtime error from errorf()

	env              Env   // Host runtime environment.
	logRuntimeErrors bool  // Emit runtime errors to the log.
	trace            []int // Record program counter in program execution, for testing.
}

// Push a value onto the stack.
func (t *thread) Push(value interface{}) {
	t.stack = append(t.stack, value)
}

// Pop a value off the stack.
func (t *thread) Pop() (value interface{}) {
	last := len(t.stack) - 1
	value = t.stack[last]
	t.stack = t.stack[:last]
	return
}

// Log a runtime error and terminate the program.
func (v *VM) errorf(format string, args ...interface{}) {
	ProgRuntimeErrors.Add(v.name, 1)
	v.runtimeErrorMu.Lock()
	v.runtimeError = fmt.Sprintf(format+"\n", args...)
	if v.t != nil && v.t.pc > 0 && v.t.pc <= len(v.prog) {
		i := v.prog[v.t.pc-1]
		v.runtimeError += fmt.Sprintf(
			"Error occurred at instruction %d {%s, %v}, originating in %s at line %d\n",
			v.t.pc-1, i.Opcode, i.Operand, v.name, i.SourceLine+1)
	}
	if v.input != nil {
		v.runtimeError += fmt.Sprintf("Full input text from %q was %q", v.input.Filename, v.input.Line)
	} else {
		v.runtimeError += fmt.Sprintf("Full input text was nil")
	}
	if v.logRuntimeErrors || bool(glog.V(1)) {
		glog.Error(v.name + ": Runtime error: " + v.runtimeError)

		glog.Infof("Set logging verbosity higher (-v1 or more) to see full VM state dump.")
	}
	if glog.V(1) {
		glog.Infof("VM stack:\n%s", debug.Stack())
		glog.Infof("Dumping vm state")
		glog.Infof("Name: %s", v.name)
		glog.Infof("Input: %#v", v.input)
		glog.Infof("Thread:")
		if v.t != nil {
			glog.Infof(" PC %v", v.t.pc-1)
			glog.Infof(" Matched %v", v.t.matched)
			glog.Infof(" Matches %v", v.t.matches)
			glog.Infof(" Timestamp %v", v.t.time)
			glog.Infof(" Stack %v", v.t.stack)
		} else {
			glog.Infof(" (nil thread)")
		}
		glog.Infof(v.DumpByteCode())
	}
	if v.trace != nil {
		glog.Infof("Execution Trace: %v", v.trace)
	}
	v.runtimeErrorMu.Unlock()
	v.terminate = true
}

func (t *thread) PopInt() (int64, error) {
	val := t.Pop()
	switch n := val.(type) {
	case int64:
		return n, nil
	case int:
		return int64(n), nil
	case string:
		r, err := strconv.ParseInt(n, 10, 64)
		if err != nil {
			return 0, errors.Wrapf(err, "conversion of %q to int failed", val)
		}
		return r, nil
	case time.Time:
		return n.Unix(), nil
	case datum.Datum:
		return datum.GetInt(n), nil
	}
	return 0, errors.Errorf("unexpected int type %T %q", val, val)
}

func (t *thread) PopFloat() (float64, error) {
	val := t.Pop()
	switch n := val.(type) {
	case float64:
		return n, nil
	case int:
		return float64(n), nil
	case string:
		r, err := strconv.ParseFloat(n, 64)
		if err != nil {
			return 0, errors.Wrapf(err, "conversion of %q to float failed", val)
		}
		return r, nil
	case datum.Datum:
		return datum.GetFloat(n), nil
	}
	return 0, errors.Errorf("unexpected float type %T %q", val, val)
}

func (t *thread) PopString() (string, error) {
	val := t.Pop()
	switch n := val.(type) {
	case string:
		return n, nil
	case float64:
		return strconv.FormatFloat(n, 'G', -1, 64), nil
	case int:
		return strconv.Itoa(n), nil
	case int64:
		return strconv.FormatInt(n, 10), nil
	case datum.Datum:
		return datum.GetString(n), nil
	}
	return "", errors.Errorf("unexpected type for string %T %q", val, val)
}

func compareInt(a, b int64, opnd int) (bool, error) {
	switch opnd {
	case -1:
		return a < b, nil
	case 0:
		return a == b, nil
	case 1:
		return a > b, nil
	default:
		return false, errors.Errorf("unexpected operator type %d", opnd)
	}
}

func compareFloat(a, b float64, opnd int) (bool, error) {
	switch opnd {
	case -1:
		return a < b, nil
	case 0:
		return a == b, nil
	case 1:
		return a > b, nil
	default:
		return false, errors.Errorf("unexpected operator type %d", opnd)
	}
}

func compareString(a, b string, opnd int) (bool, error) {
	switch opnd {
	case -1:
		return a < b, nil
	case 0:
		return a == b, nil
	case 1:
		return a > b, nil
	default:
		return false, errors.Errorf("unexpected operator type %d", opnd)
	}
}

func compare(a, b interface{}, opnd int) (bool, error) {
	lxF, lxIsFloat := a.(float64)
	rxF, rxIsFloat := b.(float64)

	var n int
	var lxI, rxI int64
	var lxIsInt, rxIsInt bool

	if n, lxIsInt = a.(int); lxIsInt {
		lxI = int64(n)
	} else {
		lxI, lxIsInt = a.(int64)
	}

	if n, rxIsInt = b.(int); rxIsInt {
		rxI = int64(n)
	} else {
		rxI, rxIsInt = b.(int64)
	}

	lxS, lxIsStr := a.(string)
	rxS, rxIsStr := b.(string)

	if lxIsFloat {
		if rxIsFloat {
			return compareFloat(lxF, rxF, opnd)
		}

		if rxIsInt {
			return compareFloat(lxF, float64(rxI), opnd)
		}

		if rxIsStr {
			rx, err := strconv.ParseFloat(rxS, 64)
			if err != nil {
				return false, errors.Errorf("cannot compare %T %q with %T %q", a, a, b, b)
			}

			return compareFloat(lxF, rx, opnd)
		}

		return false, errors.Errorf("cannot compare %T %q with %T %q", a, a, b, b)
	}

	if lxIsInt {
		if rxIsFloat {
			return compareFloat(float64(lxI), rxF, opnd)
		}

		if rxIsInt {
			return compareInt(lxI, rxI, opnd)
		}

		if rxIsStr {
			rx, err := strconv.ParseFloat(rxS, 64)
			if err != nil {
				return false, errors.Errorf("cannot compare %T %q with %T %q", a, a, b, b)
			}

			return compareFloat(lxF, rx, opnd)
		}

		return false, errors.Errorf("cannot compare %T %q with %T %q", a, a, b, b)
	}

	if lxIsStr {
		if lx, err := strconv.ParseFloat(lxS, 64); err == nil {
			return compare(lx, b, opnd)
		}

		if lx, err := strconv.ParseInt(lxS, 10, 32); err == nil {
			return compare(lx, b, opnd)
		}

		if rxIsStr {
			return compareString(lxS, rxS, opnd)
		}
	}

	return false, errors.Errorf("cannot compare %T %q with %T %q", a, a, b, b)
}

// execute performs an instruction cycle in the VM. acting on the instruction
// i in thread t.
func (v *VM) execute(t *thread, i code.Instr) {
	// In normal operation, recover from panics, otherwise dump that state and repanic.
	defer func() {
		if r := recover(); r != nil {
			if v.HardCrash {
				fmt.Printf("panic in thread %#v at instr %q: %s\n", t, i, r)
				panic(r)
			}
			v.errorf("panic in thread %#v at instr %q: %s", t, i, r)
			v.terminate = true
		}
	}()

	switch i.Opcode {
	case code.Bad:
		panic("Invalid instruction.  Aborting.")

	case code.Stop:
		v.terminate = true

	case code.Match:
		// match regex and store success
		// Store the results in the operandth element of the stack,
		// where i.opnd == the matched re index
		index := i.Operand.(int)
		t.matches[index] = matchResult{
			text:    v.input.Line,
			indices: v.re[index].FindStringSubmatchIndex(v.input.Line),
		}
		t.Push(t.matches[index].indices != nil)

	case code.Smatch:
		// match regex against item on the stack
		index := i.Operand.(int)
		line, err := t.PopString()
		if err != nil {
			v.errorf("+%v", err)
			return
		}
		t.matches[index] = matchResult{
			text:    line,
			indices: v.re[index].FindStringSubmatchIndex(line),
		}
		t.Push(t.matches[index].indices != nil)

	case code.Cmp:
		// Compare two elements on the stack.
		// Set the match register based on the truthiness of the comparison.
		// Operand contains the expected result.
		b := t.Pop()
		a := t.Pop()

		match, err := compare(a, b, i.Operand.(int))
		if err != nil {
			v.errorf("%+v", err)
			return
		}

		t.Push(match)

	case code.Icmp:
		b, berr := t.PopInt()
		if berr != nil {
			v.errorf("%+v", berr)
			return
		}
		a, aerr := t.PopInt()
		if aerr != nil {
			v.errorf("%+v", aerr)
			return
		}
		match, err := compareInt(a, b, i.Operand.(int))
		if err != nil {
			v.errorf("%+v", err)
			return
		}

		t.Push(match)
	case code.Fcmp:
		b, berr := t.PopFloat()
		if berr != nil {
			v.errorf("%+v", berr)
			return
		}
		a, aerr := t.PopFloat()
		if aerr != nil {
			v.errorf("%+v", aerr)
		}
		match, err := compareFloat(a, b, i.Operand.(int))
		if err != nil {
			v.errorf("%+v", err)
			return
		}

		t.Push(match)
	case code.Scmp:
		b, berr := t.PopString()
		if berr != nil {
			v.errorf("%+v", berr)
			return
		}
		a, aerr := t.PopString()
		if aerr != nil {
			v.errorf("%+v", aerr)
			return
		}
		match, err := compareString(a, b, i.Operand.(int))
		if err != nil {
			v.errorf("%+v", err)
			return
		}

		t.Push(match)

	case code.Jnm:
		val := t.Pop()
		switch match := val.(type) {
		case bool:
			if !match {
				t.pc = i.Operand.(int)
			}
		case int64:
			if match == 0 {
				t.pc = i.Operand.(int)
			}
		}

	case code.Jm:
		val := t.Pop()
		switch match := val.(type) {
		case bool:
			if match {
				t.pc = i.Operand.(int)
			}
		case int64:
			if match != 0 {
				t.pc = i.Operand.(int)
			}
		}

	case code.Jmp:
		t.pc = i.Operand.(int)

	case code.Inc:
		// Increment a datum
		var delta int64 = 1
		// If opnd is non-nil, the delta is on the stack.
		if i.Operand != nil {
			var err error
			delta, err = t.PopInt()
			if err != nil {
				v.errorf("%s", err)
				return
			}
		}
		if n, ok := t.Pop().(datum.Datum); ok {
			datum.IncIntBy(n, delta, t.time)
			t.Push(datum.GetInt(n))
		} else {
			v.errorf("Unexpected type to increment: %T %q", n, n)
			return
		}

	case code.Dec:
		// Decrement a datum
		var delta int64 = 1
		// If opnd is non-nil, the delta is on the stack.
		if i.Operand != nil {
			var err error
			delta, err = t.PopInt()
			if err != nil {
				v.errorf("%s", err)
				return
			}
		}
		if n, ok := t.Pop().(datum.Datum); ok {
			datum.DecIntBy(n, delta, t.time)
			t.Push(datum.GetInt(n))
		} else {
			v.errorf("Unexpected type to increment: %T %q", n, n)
			return
		}

	case code.Iset:
		// Set a datum
		value, err := t.PopInt()
		if err != nil {
			v.errorf("%s", err)
			return
		}
		if n, ok := t.Pop().(datum.Datum); ok {
			datum.SetInt(n, value, t.time)
		} else {
			v.errorf("Unexpected type to iset: %T %q", n, n)
			return
		}

	case code.Fset:
		// Set a datum
		value, err := t.PopFloat()
		if err != nil {
			v.errorf("%s", err)
			return
		}
		if n, ok := t.Pop().(datum.Datum); ok {
			datum.SetFloat(n, value, t.time)
		} else {
			v.errorf("Unexpected type to fset: %T %q", n, n)
			return
		}

	case code.Sset:
		// Set a string datum
		value, err := t.PopString()
		if err != nil {
			v.errorf("%+v", err)
			return
		}
		if n, ok := t.Pop().(datum.Datum); ok {
			datum.SetString(n, value, t.time)
		} else {
			v.errorf("Unexpected type to sset: %T %q", n, n)
			return
		}

	case code.Strptime:
		// Parse a time string into the time register
		layout, err := t.PopString()
		if err != nil {
			v.errorf("%+v", err)
			return
		}

		var ts string
		switch s := t.Pop().(type) {
		case string:
			ts = s

		case int: /* capref */
			// First find the match storage index on the stack
			val, err := t.PopInt()
			if err != nil {
				v.errorf("%s", err)
				return
			}
			if val < 0 || val >= math.MaxInt32 {
				v.errorf("int32 index out of range")
				return
			}
			re := int(val)
			if re >= len(t.matches) || len(t.matches[re].indices) == 0 {
				v.errorf("No match result for regex index %d", re)
				return
			}
			// Store the result from the re'th index at the s'th index
			m := t.matches[re]
			if s < 0 || len(m.indices) < 2*(s+1) {
				v.errorf("Not enough capture groups matched from %d indices to select %dth", len(m.indices)/2, s)
				return
			}
			ts = m.captureGroup(s)
		}
		if cached, ok := v.timeMemos.Get(ts); !ok {
			tm, err := v.env.ParseTime(layout, ts)
			if err != nil {
				v.errorf("%s", err)
				return
			}
			v.timeMemos.Add(ts, tm)
			t.time = tm
		} else {
			t.time = cached
		}

	case code.Timestamp:
		// Put the time register onto the stack, unless it's zero in which case use system time.
		if t.time.IsZero() {
			t.Push(time.Now().Unix())
		} else {
			// Put the time register onto the stack
			t.Push(t.time.Unix())
		}

	case code.Settime:
		// Pop TOS and store in time register
		val := t.Pop()
		ts, ok := val.(int64)
		if !ok {
			v.errorf("Failed to pop a timestamp off the stack: %v instead", v)
			return
		}
		t.time = time.Unix(ts, 0).UTC()

	case code.Capref:
		// Put a capture group reference onto the stack.
		// First find the match storage index on the stack,
		val := t.Pop()
		re, ok := val.(int)
		if !ok {
			v.errorf("Invalid re index %v, not an int", val)
			return
		}
		// Push the result from the re'th match at operandth index
		op, ok := i.Operand.(int)
		if !ok {
			v.errorf("Invalid operand %v, not an int", i.Operand)
			return
		}
		if re < 0 || re >= len(t.matches) || len(t.matches[re].indices) == 0 {
			v.errorf("No match result for regex index %d", re)
			return
		}
		m := t.matches[re]
		if len(m.indices) < 2*(op+1) {
			v.errorf("Not enough capture groups matched from %d indices to select %dth", len(m.indices)/2, op)
			return
		}
		t.Push(m.captureGroup(op))

	case code.Str:
		// Put a string constant onto the stack
		t.Push(v.str[i.Operand.(int)])

	case code.Push:
		// Push a value onto the stack
		t.Push(i.Operand)

	case code.Fadd, code.Fsub, code.Fmul, code.Fdiv, code.Fmod, code.Fpow:
		b, err := t.PopFloat()
		if err != nil {
			v.errorf("%s", err)
			return
		}
		a, err := t.PopFloat()
		if err != nil {
			v.errorf("%s", err)
			return
		}
		switch i.Opcode {
		case code.Fadd:
			t.Push(a + b)
		case code.Fsub:
			t.Push(a - b)
		case code.Fmul:
			t.Push(a * b)
		case code.Fdiv:
			t.Push(a / b)
		case code.Fmod:
			t.Push(math.Mod(a, b))
		case code.Fpow:
			t.Push(math.Pow(a, b))
		}

	case code.Iadd, code.Isub, code.Imul, code.Idiv, code.Imod, code.Ipow, code.Shl, code.Shr, code.And, code.Or, code.Xor:
		// Op two values at TOS, and push result onto stack
		b, err := t.PopInt()
		if err != nil {
			v.errorf("%s", err)
			return
		}
		a, err := t.PopInt()
		if err != nil {
			v.errorf("%s", err)
			return
		}
		switch i.Opcode {
		case code.Iadd:
			t.Push(a + b)
		case code.Isub:
			t.Push(a - b)
		case code.Imul:
			t.Push(a * b)
		case code.Idiv:
			if b == 0 {
				v.errorf("Divide by zero %d %% %d", a, b)
				return
			}
			// Integer division
			t.Push(a / b)
		case code.Imod:
			if b == 0 {
				v.errorf("Divide by zero %d %% %d", a, b)
				return
			}
			t.Push(a % b)
		case code.Ipow:
			// TODO(jaq): replace with type coercion
			t.Push(int64(math.Pow(float64(a), float64(b))))
		case code.Shl:
			if b < 0 || b >= math.MaxInt32 {
				v.errorf("shift int out of range")
				return
			}
			t.Push(a << uint(b))
		case code.Shr:
			if b < 0 || b >= math.MaxInt32 {
				v.errorf("shift int out of range")
				return
			}
			t.Push(a >> uint(b))
		case code.And:
			t.Push(a & b)
		case code.Or:
			t.Push(a | b)
		case code.Xor:
			t.Push(a ^ b)
		}

	case code.Neg:
		a, err := t.PopInt()
		if err != nil {
			v.errorf("%s", err)
			return
		}
		t.Push(^a)

	case code.Not:
		a := t.Pop().(bool)
		t.Push(!a)

	case code.Mload:
		// Load a metric at operand onto stack
		t.Push(v.Metrics[i.Operand.(int)])

	case code.Dload:
		// Load a datum from metric at TOS onto stack
		m := t.Pop().(*metrics.Metric)
		index := i.Operand.(int)
		keys := t.keysBuf[:index]
		for a := index - 1; a >= 0; a-- {
			s, err := t.PopString()
			if err != nil {
				v.errorf("%+v", err)
				return
			}
			keys[a] = strings.Clone(s)
		}
		// GetDatum stores the keys slice in LabelValue.Labels, so we must
		// pass an independent copy, not the shared keysBuf slice.
		keysCopy := make([]string, index)
		copy(keysCopy, keys)
		d, err := m.GetDatum(keysCopy...)
		if err != nil {
			v.errorf("dload (GetDatum) failed: %s", err)
			return
		}
		t.Push(d)

	case code.Iget, code.Fget, code.Sget:
		d, ok := t.Pop().(datum.Datum)
		if !ok {
			v.errorf("Unexpected value on stack: %q", d)
			return
		}
		switch i.Opcode {
		case code.Iget:
			t.Push(datum.GetInt(d))
		case code.Fget:
			t.Push(datum.GetFloat(d))
		case code.Sget:
			t.Push(datum.GetString(d))
		}

	case code.Del:
		m := t.Pop().(*metrics.Metric)
		index := i.Operand.(int)
		keys := t.keysBuf[:index]
		for j := index - 1; j >= 0; j-- {
			s, err := t.PopString()
			if err != nil {
				v.errorf("%+v", err)
				return
			}
			keys[j] = s
		}
		err := m.RemoveDatum(keys...)
		if err != nil {
			v.errorf("del (RemoveDatum) failed: %s", err)
			return
		}

	case code.Expire:
		m := t.Pop().(*metrics.Metric)
		index := i.Operand.(int)
		keys := t.keysBuf[:index]
		for j := index - 1; j >= 0; j-- {
			s, err := t.PopString()
			if err != nil {
				v.errorf("%+v", err)
				return
			}
			keys[j] = s
		}
		expiry := t.Pop().(time.Duration)
		if err := m.ExpireDatum(expiry, keys...); err != nil {
			v.errorf("%s", err)
			return
		}

	case code.Tolower:
		// Lowercase code.a string from TOS, and push result back.
		s, err := t.PopString()
		if err != nil {
			v.errorf("%+v", err)
			return
		}
		t.Push(strings.ToLower(s))

	case code.Length:
		// Compute the length of a string from TOS, and push result back.
		s, err := t.PopString()
		if err != nil {
			v.errorf("%+v", err)
			return
		}
		t.Push(len(s))

	case code.Defined:
		// Check if a capture group is defined (was matched) in the current match.
		val := t.Pop()
		re, ok := val.(int)
		if !ok {
			v.errorf("Invalid re index %v, not an int", val)
			return
		}
		op, ok := i.Operand.(int)
		if !ok {
			v.errorf("Invalid operand %v, not an int", i.Operand)
			return
		}
		if re < 0 || re >= len(t.matches) || len(t.matches[re].indices) == 0 {
			v.errorf("No match result for regex index %d", re)
			return
		}
		m := t.matches[re]
		if len(m.indices) >= 2*(op+1) && m.indices[2*op] != -1 {
			t.matched = true
			t.Push(true)
		} else {
			t.matched = false
			t.Push(false)
		}

	case code.IPMatch:
		// Test the address string at the top of the stack against the IP
		// set at operand.  Strings that are not IP addresses don't match.
		addr, err := t.PopString()
		if err != nil {
			v.errorf("%+v", err)
			return
		}
		t.Push(v.ipsets[i.Operand.(int)].ContainsString(addr))

	case code.S2i:
		base := 10
		if i.Operand != nil {
			// strtol is emitted with an arglen, int is not
			val, err := t.PopInt()
			if err != nil {
				v.errorf("%s", err)
				return
			}
			if val <= 0 || val >= math.MaxInt32 {
				v.errorf("int32 out of range")
				return
			}
			base = int(val)
		}
		str, err := t.PopString()
		if err != nil {
			v.errorf("%+v", err)
			return
		}
		val, err := strconv.ParseInt(str, base, 64)
		if err != nil {
			v.errorf("%s", err)
			return
		}
		t.Push(val)

	case code.S2f:
		str, err := t.PopString()
		if err != nil {
			v.errorf("%+v", err)
			return
		}
		f, err := strconv.ParseFloat(str, 64)
		if err != nil {
			v.errorf("%s", err)
			return
		}
		t.Push(f)

	case code.I2f:
		i, err := t.PopInt()
		if err != nil {
			v.errorf("%s", err)
			return
		}
		t.Push(float64(i))

	case code.I2s:
		i, err := t.PopInt()
		if err != nil {
			v.errorf("%s", err)
			return
		}
		t.Push(fmt.Sprintf("%d", i))

	case code.F2s:
		f, err := t.PopFloat()
		if err != nil {
			v.errorf("%s", err)
			return
		}
		t.Push(fmt.Sprintf("%g", f))

	case code.Setmatched:
		t.matched = i.Operand.(bool)

	case code.Otherwise:
		// Only match if the matched flag is false.
		t.Push(!t.matched)

	case code.Getfilename:
		t.Push(v.input.Filename)

	case code.Cat:
		b, berr := t.PopString()
		if berr != nil {
			v.errorf("%+v", berr)
			return
		}
		a, aerr := t.PopString()
		if aerr != nil {
			v.errorf("%+v", aerr)
			return
		}
		t.Push(a + b)

	case code.Subst:
		val, verr := t.PopString()
		if verr != nil {
			v.errorf("%+v", verr)
			return
		}
		repl, nerr := t.PopString()
		if nerr != nil {
			v.errorf("%+v", nerr)
			return
		}
		old, oerr := t.PopString()
		if oerr != nil {
			v.errorf("%+v", oerr)
			return
		}
		t.Push(strings.ReplaceAll(val, old, repl))
	case code.Rsubst:
		pat, perr := t.PopInt()
		if perr != nil {
			v.errorf("%+v", perr)
			return
		}
		val, verr := t.PopString()
		if verr != nil {
			v.errorf("%+v", verr)
			return
		}
		repl, nerr := t.PopString()
		if nerr != nil {
			v.errorf("%+v", nerr)
			return
		}
		t.Push(v.re[pat].ReplaceAllLiteralString(val, repl))

	default:
		v.errorf("illegal instruction: %d", i.Opcode)
	}
}

// ProcessLogLine handles the incoming lines by running a fetch-execute cycle
// on the VM bytecode with the line as input to the program, until termination.
func (v *VM) ProcessLogLine(_ context.Context, line *logline.LogLine) {
	start := time.Now()
	defer func() {
		LineProcessingDurations.WithLabelValues(v.name).Observe(time.Since(start).Seconds())
	}()
	defer func() {
		v.input = nil
		if v.t != nil {
			v.t.pc = 0
			v.t.matched = false
			v.t.time = time.Time{}
			v.t.stack = v.t.stack[:0]
			for i := range v.t.matches {
				v.t.matches[i] = matchResult{}
			}
			v.threadPool.Put(v.t)
			v.t = nil
		}
	}()
	v.t = v.threadPool.Get().(*thread)
	v.input = line
	var instructionsRun int
	for {
		if v.t.pc >= len(v.prog) {
			return
		}
		instructionsRun++
		if instructionsRun > 2048 {
			v.errorf("exceeded maximum instruction count (2048)")
			return
		}
		if v.trace != nil {
			v.trace = append(v.trace, v.t.pc)
		}
		i := v.prog[v.t.pc]
		v.t.pc++
		v.execute(v.t, i)
		if v.terminate {
			v.terminate = false
			return
		}
	}
}

// Option configures a VM.
type Option func(*VM)

// LogRuntimeErrors instructs the VM to emit runtime errors to the log.
func LogRuntimeErrors() Option {
	return func(v *VM) {
		v.logRuntimeErrors = true
	}
}

// TraceExecution instructs the VM to record program counters during execution.
func TraceExecution() Option {
	return func(v *VM) {
		v.trace = make([]int, 0, len(v.prog))
	}
}

func New(name string, obj *code.Object, env Env, opts ...Option) *VM {
	if env == nil {
		env = defaultEnv{}
	}
	v := &VM{
		name:     name,
		re:       obj.Regexps,
		str:      obj.Strings,
		ipsets:   obj.IPSets,
		Metrics:  obj.Metrics,
		prog:     obj.Program,
		initProg: obj.InitProgram,
		env:      env,
		threadPool: sync.Pool{
			New: func() any {
				return &thread{
					matches: make([]matchResult, len(obj.Regexps)),
					stack:   make([]interface{}, 0),
					keysBuf: make([]string, obj.MaxDimensions),
				}
			},
		},
	}
	for _, opt := range opts {
		opt(v)
	}
	// Execute the init program (from BEGIN blocks) at startup.
	if len(obj.InitProgram) > 0 {
		savedProg := v.prog
		v.prog = obj.InitProgram
		// Set a dummy input so errorf() can safely reference v.input.Filename and v.input.Line.
		v.input = &logline.LogLine{Filename: v.name, Line: "<init>"}
		initT := &thread{
			matches: make([]matchResult, len(obj.Regexps)),
			stack:   make([]interface{}, 0),
			keysBuf: make([]string, obj.MaxDimensions),
		}
		v.t = initT
		var initInstructionsRun int
		for initT.pc = 0; initT.pc < len(v.prog); {
			initInstructionsRun++
			if initInstructionsRun > 512 {
				v.errorf("exceeded maximum instruction count (512) in init program")
				break
			}
			i := v.prog[initT.pc]
			initT.pc++
			v.execute(initT, i)
			if v.terminate {
				v.terminate = false
				break
			}
		}
		initT.pc = 0
		initT.matched = false
		initT.time = time.Time{}
		initT.stack = initT.stack[:0]
		// Do not put initT back into threadPool to avoid race conditions or pool corruption during concurrent VM creation/execution.

		v.prog = savedProg
		v.input = nil
		v.t = nil
	}
	return v
}

// DumpByteCode emits the program disassembly and program objects to a string.
func (v *VM) DumpByteCode() string {
	b := new(bytes.Buffer)
	fmt.Fprintf(b, "Prog: %s\n", v.name)
	fmt.Fprintln(b, "Metrics")
	for i, m := range v.Metrics {
		if m.Program == v.name {
			fmt.Fprintf(b, " %8d %s\n", i, m)
		}
	}
	fmt.Fprintln(b, "Regexps")
	for i, re := range v.re {
		fmt.Fprintf(b, " %8d /%s/\n", i, re)
	}
	fmt.Fprintln(b, "Strings")
	for i, str := range v.str {
		fmt.Fprintf(b, " %8d \"%s\"\n", i, str)
	}
	if len(v.ipsets) > 0 {
		fmt.Fprintln(b, "IPSets")
		for i, set := range v.ipsets {
			fmt.Fprintf(b, " %8d [%s]\n", i, set)
		}
	}
	w := new(tabwriter.Writer)
	w.Init(b, 0, 0, 1, ' ', tabwriter.AlignRight)

	fmt.Fprintln(w, "disasm\tl\top\topnd\tline\t")
	for n, i := range v.prog {
		fmt.Fprintf(w, "\t%d\t%s\t%v\t%d\t\n", n, i.Opcode, i.Operand, i.SourceLine+1)
	}
	if err := w.Flush(); err != nil {
		glog.Infof("flush error: %s", err)
	}
	if len(v.initProg) > 0 {
		fmt.Fprintln(b, "\nInit Program:")
		w2 := new(tabwriter.Writer)
		w2.Init(b, 0, 0, 1, ' ', tabwriter.AlignRight)
		fmt.Fprintln(w2, "disasm\tl\top\topnd\tline\t")
		for n, i := range v.initProg {
			fmt.Fprintf(w2, "\t%d\t%s\t%v\t%d\t\n", n, i.Opcode, i.Operand, i.SourceLine+1)
		}
		if err := w2.Flush(); err != nil {
			glog.Infof("flush error: %s", err)
		}
	}
	return b.String()
}

// RuntimeErrorString returns the last runtime erro rthat the program enountered.
func (v *VM) RuntimeErrorString() string {
	v.runtimeErrorMu.RLock()
	defer v.runtimeErrorMu.RUnlock()
	return v.runtimeError
}

// Run starts the VM and processes lines coming in on the input channel.  When
// the channel is closed, and the VM has finished processing the VM is shut
// down and the loader signalled via the given waitgroup.
func (v *VM) Run(lines <-chan *logline.LogLine, wg *sync.WaitGroup) {
	defer wg.Done()
	glog.V(1).Infof("started VM %q", v.name)
	ctx := context.TODO()
	for line := range lines {
		v.ProcessLogLine(ctx, line)
	}
	glog.Infof("VM %q finished", v.name)
}
