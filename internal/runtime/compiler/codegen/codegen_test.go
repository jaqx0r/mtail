// Copyright 2011 Google Inc. All Rights Reserved.
// This file is available under the Apache license.

package codegen_test

import (
	"flag"
	"strings"
	"testing"
	"time"

	"github.com/jaqx0r/mtail/internal/runtime/code"
	"github.com/jaqx0r/mtail/internal/runtime/compiler/ast"
	"github.com/jaqx0r/mtail/internal/runtime/compiler/checker"
	"github.com/jaqx0r/mtail/internal/runtime/compiler/codegen"
	"github.com/jaqx0r/mtail/internal/runtime/compiler/parser"
	"github.com/jaqx0r/mtail/internal/testutil"
)

var codegenTestDebug = flag.Bool("codegen_test_debug", false, "Log ASTs and debugging information ")

var testCodeGenPrograms = []struct {
	name          string
	source        string
	prog          []code.Instr // expected bytecode
	initProg      []code.Instr // expected init bytecode
	expectedLogs  []string
	maxDimensions int
}{
	// Composite literals require too many explicit conversions.
	{
		"simple line counter",
		"counter lines_total\n/$/ { lines_total++\n }\n",
		[]code.Instr{
			{code.Match, 0, 1},
			{code.Jnm, 7, 1},
			{code.Setmatched, false, 1},
			{code.Mload, 0, 1},
			{code.Dload, 0, 1},
			{code.Inc, nil, 1},
			{code.Setmatched, true, 1},
		},
		nil,
		nil,
		0,
	},
	{
		"count a",
		"counter a_count\n/a$/ { a_count++\n }\n",
		[]code.Instr{
			{code.Match, 0, 1},
			{code.Jnm, 7, 1},
			{code.Setmatched, false, 1},
			{code.Mload, 0, 1},
			{code.Dload, 0, 1},
			{code.Inc, nil, 1},
			{code.Setmatched, true, 1},
		},
		nil,
		nil,
		0,
	},
	{
		"strptime and capref",
		"counter foo\n" +
			"/(.*)/ { strptime($1, \"2006-01-02T15:04:05\")\n" +
			"foo++\n}\n",
		[]code.Instr{
			{code.Match, 0, 1},
			{code.Jnm, 11, 1},
			{code.Setmatched, false, 1},
			{code.Push, 0, 1},
			{code.Capref, 1, 1},
			{code.Str, 0, 1},
			{code.Strptime, 2, 1},
			{code.Mload, 0, 2},
			{code.Dload, 0, 2},
			{code.Inc, nil, 2},
			{code.Setmatched, true, 1},
		},
		nil,
		nil,
		0,
	},
	{
		"strptime and named capref",
		"counter foo\n" +
			"/(?P<date>.*)/ { strptime($date, \"2006-01-02T15:04:05\")\n" +
			"foo++\n }\n",
		[]code.Instr{
			{code.Match, 0, 1},
			{code.Jnm, 11, 1},
			{code.Setmatched, false, 1},
			{code.Push, 0, 1},
			{code.Capref, 1, 1},
			{code.Str, 0, 1},
			{code.Strptime, 2, 1},
			{code.Mload, 0, 2},
			{code.Dload, 0, 2},
			{code.Inc, nil, 2},
			{code.Setmatched, true, 1},
		},
		nil,
		nil,
		0,
	},
	{
		"inc by and set",
		"counter foo\ncounter bar\n" +
			"/([0-9]+)/ {\n" +
			"foo += $1\n" +
			"bar = $1\n" +
			"}\n",
		[]code.Instr{
			{code.Match, 0, 2},
			{code.Jnm, 16, 2},
			{code.Setmatched, false, 2},
			{code.Mload, 0, 3},
			{code.Dload, 0, 3},
			{code.Push, 0, 3},
			{code.Capref, 1, 3},
			{code.S2i, nil, 3},
			{code.Inc, 0, 3},
			{code.Mload, 1, 4},
			{code.Dload, 0, 4},
			{code.Push, 0, 4},
			{code.Capref, 1, 4},
			{code.S2i, nil, 4},
			{code.Iset, nil, 4},
			{code.Setmatched, true, 2},
		},
		nil,
		nil,
		0,
	},
	{
		"cond expr gt",
		"counter foo\n" +
			"1 > 0 {\n" +
			"  foo++\n" +
			"}\n",
		[]code.Instr{
			{code.Push, int64(1), 1},
			{code.Push, int64(0), 1},
			{code.Icmp, 1, 1},
			{code.Jnm, 6, 1},
			{code.Push, true, 1},
			{code.Jmp, 7, 1},
			{code.Push, false, 1},
			{code.Jnm, 13, 1},
			{code.Setmatched, false, 1},
			{code.Mload, 0, 2},
			{code.Dload, 0, 2},
			{code.Inc, nil, 2},
			{code.Setmatched, true, 1},
		},
		nil,
		nil,
		0,
	},
	{
		"cond expr lt",
		"counter foo\n" +
			"1 < 0 {\n" +
			"  foo++\n" +
			"}\n",
		[]code.Instr{
			{code.Push, int64(1), 1},
			{code.Push, int64(0), 1},
			{code.Icmp, -1, 1},
			{code.Jnm, 6, 1},
			{code.Push, true, 1},
			{code.Jmp, 7, 1},
			{code.Push, false, 1},
			{code.Jnm, 13, 1},
			{code.Setmatched, false, 1},
			{code.Mload, 0, 2},
			{code.Dload, 0, 2},
			{code.Inc, nil, 2},
			{code.Setmatched, true, 1},
		},
		nil,
		nil,
		0,
	},
	{
		"cond expr eq",
		"counter foo\n" +
			"1 == 0 {\n" +
			"  foo++\n" +
			"}\n",
		[]code.Instr{
			{code.Push, int64(1), 1},
			{code.Push, int64(0), 1},
			{code.Icmp, 0, 1},
			{code.Jnm, 6, 1},
			{code.Push, true, 1},
			{code.Jmp, 7, 1},
			{code.Push, false, 1},
			{code.Jnm, 13, 1},
			{code.Setmatched, false, 1},
			{code.Mload, 0, 2},
			{code.Dload, 0, 2},
			{code.Inc, nil, 2},
			{code.Setmatched, true, 1},
		},
		nil,
		nil,
		0,
	},
	{
		"cond expr le",
		"counter foo\n" +
			"1 <= 0 {\n" +
			"  foo++\n" +
			"}\n",
		[]code.Instr{
			{code.Push, int64(1), 1},
			{code.Push, int64(0), 1},
			{code.Icmp, 1, 1},
			{code.Jm, 6, 1},
			{code.Push, true, 1},
			{code.Jmp, 7, 1},
			{code.Push, false, 1},
			{code.Jnm, 13, 1},
			{code.Setmatched, false, 1},
			{code.Mload, 0, 2},
			{code.Dload, 0, 2},
			{code.Inc, nil, 2},
			{code.Setmatched, true, 1},
		},
		nil,
		nil,
		0,
	},
	{
		"cond expr ge",
		"counter foo\n" +
			"1 >= 0 {\n" +
			"  foo++\n" +
			"}\n",
		[]code.Instr{
			{code.Push, int64(1), 1},
			{code.Push, int64(0), 1},
			{code.Icmp, -1, 1},
			{code.Jm, 6, 1},
			{code.Push, true, 1},
			{code.Jmp, 7, 1},
			{code.Push, false, 1},
			{code.Jnm, 13, 1},
			{code.Setmatched, false, 1},
			{code.Mload, 0, 2},
			{code.Dload, 0, 2},
			{code.Inc, nil, 2},
			{code.Setmatched, true, 1},
		},
		nil,
		nil,
		0,
	},
	{
		"cond expr ne",
		"counter foo\n" +
			"1 != 0 {\n" +
			"  foo++\n" +
			"}\n",
		[]code.Instr{
			{code.Push, int64(1), 1},
			{code.Push, int64(0), 1},
			{code.Icmp, 0, 1},
			{code.Jm, 6, 1},
			{code.Push, true, 1},
			{code.Jmp, 7, 1},
			{code.Push, false, 1},
			{code.Jnm, 13, 1},
			{code.Setmatched, false, 1},
			{code.Mload, 0, 2},
			{code.Dload, 0, 2},
			{code.Inc, nil, 2},
			{code.Setmatched, true, 1},
		},
		nil,
		nil,
		0,
	},
	{
		"nested cond",
		"counter foo\n" +
			"/(\\d+)/ {\n" +
			"  $1 <= 1 {\n" +
			"    foo++\n" +
			"  }\n" +
			"}\n",
		[]code.Instr{
			{code.Match, 0, 1},
			{code.Jnm, 19, 1},
			{code.Setmatched, false, 1},
			{code.Push, 0, 2},
			{code.Capref, 1, 2},
			{code.S2i, nil, 2},
			{code.Push, int64(1), 2},
			{code.Icmp, 1, 2},
			{code.Jm, 11, 2},
			{code.Push, true, 2},
			{code.Jmp, 12, 2},
			{code.Push, false, 2},
			{code.Jnm, 18, 2},
			{code.Setmatched, false, 2},
			{code.Mload, 0, 3},
			{code.Dload, 0, 3},
			{code.Inc, nil, 3},
			{code.Setmatched, true, 2},
			{code.Setmatched, true, 1},
		},
		nil,
		nil,
		0,
	},
	{
		"deco",
		"counter foo\n" +
			"counter bar\n" +
			"def fooWrap {\n" +
			"  /.*/ {\n" +
			"    foo++\n" +
			"    next\n" +
			"  }\n" +
			"}\n" +
			"" +
			"@fooWrap { bar++\n }\n",
		[]code.Instr{
			{code.Match, 0, 3},
			{code.Jnm, 10, 3},
			{code.Setmatched, false, 3},
			{code.Mload, 0, 4},
			{code.Dload, 0, 4},
			{code.Inc, nil, 4},
			{code.Mload, 1, 8},
			{code.Dload, 0, 8},
			{code.Inc, nil, 8},
			{code.Setmatched, true, 3},
		},
		nil,
		nil,
		0,
	},
	{
		"length",
		"len(\"foo\") > 0 {\n" +
			"}\n",
		[]code.Instr{
			{code.Str, 0, 0},
			{code.Length, 1, 0},
			{code.Push, int64(0), 0},
			{code.Cmp, 1, 0},
			{code.Jnm, 7, 0},
			{code.Push, true, 0},
			{code.Jmp, 8, 0},
			{code.Push, false, 0},
			{code.Jnm, 11, 0},
			{code.Setmatched, false, 0},
			{code.Setmatched, true, 0},
		},
		nil,
		nil,
		0,
	},
	{
		"bitwise", `
gauge a

a = 1 & 7 ^ 15 | 8
a = ~ 16 << 2
a = 1 >> 20
`,
		[]code.Instr{
			{code.Mload, 0, 3},
			{code.Dload, 0, 3},
			{code.Push, int64(1), 3},
			{code.Push, int64(7), 3},
			{code.And, nil, 3},
			{code.Push, int64(15), 3},
			{code.Xor, nil, 3},
			{code.Push, int64(8), 3},
			{code.Or, nil, 3},
			{code.Iset, nil, 3},
			{code.Mload, 0, 4},
			{code.Dload, 0, 4},
			{code.Push, int64(16), 4},
			{code.Neg, nil, 4},
			{code.Push, int64(2), 4},
			{code.Shl, nil, 4},
			{code.Iset, nil, 4},
			{code.Mload, 0, 5},
			{code.Dload, 0, 5},
			{code.Push, int64(1), 5},
			{code.Push, int64(20), 5},
			{code.Shr, nil, 5},
			{code.Iset, nil, 5},
		},
		nil,
		nil,
		0,
	},
	{
		"pow", `
gauge a
/(\d+) (\d+)/ {
  a = $1 ** $2
}
`,
		[]code.Instr{
			{code.Match, 0, 2},
			{code.Jnm, 14, 2},
			{code.Setmatched, false, 2},
			{code.Mload, 0, 3},
			{code.Dload, 0, 3},
			{code.Push, 0, 3},
			{code.Capref, 1, 3},
			{code.S2i, nil, 3},
			{code.Push, 0, 3},
			{code.Capref, 2, 3},
			{code.S2i, nil, 3},
			{code.Ipow, nil, 3},
			{code.Iset, nil, 3},
			{code.Setmatched, true, 2},
		},
		nil,
		nil,
		0,
	},
	{
		"indexed expr", `
counter a by b
a["string"]++
`,
		[]code.Instr{
			{code.Str, 0, 2},
			{code.Mload, 0, 2},
			{code.Dload, 1, 2},
			{code.Inc, nil, 2},
		},
		nil,
		nil,
		0,
	},
	{
		"strtol", `
strtol("deadbeef", 16)
`,
		[]code.Instr{
			{code.Str, 0, 1},
			{code.Push, int64(16), 1},
			{code.S2i, 2, 1},
		},
		nil,
		nil,
		0,
	},
	{
		"float", `
20.0
`,
		[]code.Instr{
			{code.Push, 20.0, 1},
		},
		nil,
		nil,
		0,
	},
	{
		"otherwise", `
counter a
otherwise {
	a++
}
`,
		[]code.Instr{
			{code.Otherwise, nil, 2},
			{code.Jnm, 7, 2},
			{code.Setmatched, false, 2},
			{code.Mload, 0, 3},
			{code.Dload, 0, 3},
			{code.Inc, nil, 3},
			{code.Setmatched, true, 2},
		},
		nil,
		nil,
		0,
	},
	{
		"cond else",
		`counter foo
counter bar
1 > 0 {
  foo++
} else {
  bar++
}`,
		[]code.Instr{
			{code.Push, int64(1), 2},
			{code.Push, int64(0), 2},
			{code.Icmp, 1, 2},
			{code.Jnm, 6, 2},
			{code.Push, true, 2},
			{code.Jmp, 7, 2},
			{code.Push, false, 2},
			{code.Jnm, 14, 2},
			{code.Setmatched, false, 2},
			{code.Mload, 0, 3},
			{code.Dload, 0, 3},
			{code.Inc, nil, 3},
			{code.Setmatched, true, 2},
			{code.Jmp, 17, 2},
			{code.Mload, 1, 5},
			{code.Dload, 0, 5},
			{code.Inc, nil, 5},
		},
		nil,
		nil,
		0,
	},
	{
		"mod",
		`
gauge a
a = 3 % 1
`,
		[]code.Instr{
			{code.Mload, 0, 2},
			{code.Dload, 0, 2},
			{code.Push, int64(3), 2},
			{code.Push, int64(1), 2},
			{code.Imod, nil, 2},
			{code.Iset, nil, 2},
		},
		nil,
		nil,
		0,
	},
	{
		"del", `
counter a by b
del a["string"]
`,
		[]code.Instr{
			{code.Str, 0, 2},
			{code.Mload, 0, 2},
			{code.Del, 1, 2},
		},
		nil,
		nil,
		0,
	},
	{
		"del after", `
counter a by b
del a["string"] after 1h
`,
		[]code.Instr{
			{code.Push, time.Hour, 2},
			{code.Str, 0, 2},
			{code.Mload, 0, 2},
			{code.Expire, 1, 2},
		},
		nil,
		nil,
		0,
	},
	{
		"types", `
gauge i
gauge f
/(\d+)/ {
 i = $1
}
/(\d+\.\d+)/ {
 f = $1
}
`,
		[]code.Instr{
			{code.Match, 0, 3},
			{code.Jnm, 10, 3},
			{code.Setmatched, false, 3},
			{code.Mload, 0, 4},
			{code.Dload, 0, 4},
			{code.Push, 0, 4},
			{code.Capref, 1, 4},
			{code.S2i, nil, 4},
			{code.Iset, nil, 4},
			{code.Setmatched, true, 3},
			{code.Match, 1, 6},
			{code.Jnm, 20, 6},
			{code.Setmatched, false, 6},
			{code.Mload, 1, 7},
			{code.Dload, 0, 7},
			{code.Push, 1, 7},
			{code.Capref, 1, 7},
			{code.S2f, nil, 7},
			{code.Fset, nil, 7},
			{code.Setmatched, true, 6},
		},
		nil,
		nil,
		0,
	},

	{
		"getfilename", `
getfilename()
`,
		[]code.Instr{
			{code.Getfilename, 0, 1},
		},
		nil,
		nil,
		0,
	},

	{
		"dimensioned counter",
		`counter c by a,b,c
/(\d) (\d) (\d)/ {
  c[$1,$2][$3]++
}
`,
		[]code.Instr{
			{code.Match, 0, 1},
			{code.Jnm, 13, 1},
			{code.Setmatched, false, 1},
			{code.Push, 0, 2},
			{code.Capref, 1, 2},
			{code.Push, 0, 2},
			{code.Capref, 2, 2},
			{code.Push, 0, 2},
			{code.Capref, 3, 2},
			{code.Mload, 0, 2},
			{code.Dload, 3, 2},
			{code.Inc, nil, 2},
			{code.Setmatched, true, 1},
		},
		nil,
		nil,
		0,
	},
	{
		"string to int",
		`counter c
/(.*)/ {
  c = int($1)
}
`,
		[]code.Instr{
			{code.Match, 0, 1},
			{code.Jnm, 10, 1},
			{code.Setmatched, false, 1},
			{code.Mload, 0, 2},
			{code.Dload, 0, 2},
			{code.Push, 0, 2},
			{code.Capref, 1, 2},
			{code.S2i, nil, 2},
			{code.Iset, nil, 2},
			{code.Setmatched, true, 1},
		},
		nil,
		nil,
		0,
	},
	{
		"int to float",
		`counter c
/(\d)/ {
  c = float($1)
}
`,
		[]code.Instr{
			{code.Match, 0, 1},
			{code.Jnm, 10, 1},
			{code.Setmatched, false, 1},
			{code.Mload, 0, 2},
			{code.Dload, 0, 2},
			{code.Push, 0, 2},
			{code.Capref, 1, 2},
			{code.S2f, nil, 2},
			{code.Fset, nil, 2},
			{code.Setmatched, true, 1},
		},
		nil,
		nil,
		0,
	},
	{
		"string to float",
		`counter c
/(.*)/ {
  c = float($1)
}
`,
		[]code.Instr{
			{code.Match, 0, 1},
			{code.Jnm, 10, 1},
			{code.Setmatched, false, 1},
			{code.Mload, 0, 2},
			{code.Dload, 0, 2},
			{code.Push, 0, 2},
			{code.Capref, 1, 2},
			{code.S2f, nil, 2},
			{code.Fset, nil, 2},
			{code.Setmatched, true, 1},
		},
		nil,
		nil,
		0,
	},
	{
		"float to string",
		`counter c by a
/(\d+\.\d+)/ {
  c[string($1)] ++
}
`,
		[]code.Instr{
			{code.Match, 0, 1},
			{code.Jnm, 11, 1},
			{code.Setmatched, false, 1},
			{code.Push, 0, 2},
			{code.Capref, 1, 2},
			{code.S2f, nil, 2},
			{code.F2s, nil, 2},
			{code.Mload, 0, 2},
			{code.Dload, 1, 2},
			{code.Inc, nil, 2},
			{code.Setmatched, true, 1},
		},
		nil,
		nil,
		0,
	},
	{
		"int to string",
		`counter c by a
/(\d+)/ {
  c[string($1)] ++
}
`,
		[]code.Instr{
			{code.Match, 0, 1},
			{code.Jnm, 11, 1},
			{code.Setmatched, false, 1},
			{code.Push, 0, 2},
			{code.Capref, 1, 2},
			{code.S2i, nil, 2},
			{code.I2s, nil, 2},
			{code.Mload, 0, 2},
			{code.Dload, 1, 2},
			{code.Inc, nil, 2},
			{code.Setmatched, true, 1},
		},
		nil,
		nil,
		0,
	},
	{
		"nested comparisons",
		`counter foo
/(.*)/ {
  $1 == "foo" || $1 == "bar" {
    foo++
  }
}
`,
		[]code.Instr{
			{code.Match, 0, 1},
			{code.Jnm, 31, 1},
			{code.Setmatched, false, 1},
			{code.Push, 0, 2},
			{code.Capref, 1, 2},
			{code.Str, 0, 2},
			{code.Scmp, 0, 2},
			{code.Jnm, 10, 2},
			{code.Push, true, 2},
			{code.Jmp, 11, 2},
			{code.Push, false, 2},
			{code.Jm, 23, 2},
			{code.Push, 0, 2},
			{code.Capref, 1, 2},
			{code.Str, 1, 2},
			{code.Scmp, 0, 2},
			{code.Jnm, 19, 2},
			{code.Push, true, 2},
			{code.Jmp, 20, 2},
			{code.Push, false, 2},
			{code.Jm, 23, 2},
			{code.Push, false, 2},
			{code.Jmp, 24, 2},
			{code.Push, true, 2},
			{code.Jnm, 30, 2},
			{code.Setmatched, false, 2},
			{code.Mload, 0, 3},
			{code.Dload, 0, 3},
			{code.Inc, nil, 3},
			{code.Setmatched, true, 2},
			{code.Setmatched, true, 1},
		},
		nil,
		nil,
		0,
	},
	{
		"string concat", `
counter f by s
/(.*), (.*)/ {
  f[$1 + $2]++
}
`,
		[]code.Instr{
			{code.Match, 0, 2},
			{code.Jnm, 12, 2},
			{code.Setmatched, false, 2},
			{code.Push, 0, 3},
			{code.Capref, 1, 3},
			{code.Push, 0, 3},
			{code.Capref, 2, 3},
			{code.Cat, nil, 3},
			{code.Mload, 0, 3},
			{code.Dload, 1, 3},
			{code.Inc, nil, 3},
			{code.Setmatched, true, 2},
		},
		nil,
		nil,
		0,
	},
	{
		"add assign float", `
gauge foo
/(\d+\.\d+)/ {
  foo += $1
}
`,
		[]code.Instr{
			{code.Match, 0, 2},
			{code.Jnm, 13, 2},
			{code.Setmatched, false, 2},
			{code.Mload, 0, 3},
			{code.Dload, 0, 3},
			{code.Mload, 0, 3},
			{code.Dload, 0, 3},
			{code.Push, 0, 3},
			{code.Capref, 1, 3},
			{code.S2f, nil, 3},
			{code.Fadd, nil, 3},
			{code.Fset, nil, 3},
			{code.Setmatched, true, 2},
		},
		nil,
		nil,
		0,
	},
	{
		"match expression", `
	counter foo
	/(.*)/ {
	  $1 =~ /asdf/ {
	    foo++
	  }
	}`,
		[]code.Instr{
			{code.Match, 0, 2},
			{code.Jnm, 13, 2},
			{code.Setmatched, false, 2},
			{code.Push, 0, 3},
			{code.Capref, 1, 3},
			{code.Smatch, 1, 3},
			{code.Jnm, 12, 3},
			{code.Setmatched, false, 3},
			{code.Mload, 0, 4},
			{code.Dload, 0, 4},
			{code.Inc, nil, 4},
			{code.Setmatched, true, 3},
			{code.Setmatched, true, 2},
		},
		nil,
		nil,
		0,
	},
	{
		"negative match expression", `
	counter foo
	/(.*)/ {
	  $1 !~ /asdf/ {
	    foo++
	  }
	}`,
		[]code.Instr{
			{code.Match, 0, 2},
			{code.Jnm, 14, 2},
			{code.Setmatched, false, 2},
			{code.Push, 0, 3},
			{code.Capref, 1, 3},
			{code.Smatch, 1, 3},
			{code.Not, nil, 3},
			{code.Jnm, 13, 3},
			{code.Setmatched, false, 3},
			{code.Mload, 0, 4},
			{code.Dload, 0, 4},
			{code.Inc, nil, 4},
			{code.Setmatched, true, 3},
			{code.Setmatched, true, 2},
		},
		nil,
		nil,
		0,
	},
	{
		"capref used in def", `
/(?P<x>\d+)/ && $x > 5 {
}`,
		[]code.Instr{
			{code.Match, 0, 1},
			{code.Jnm, 14, 1},
			{code.Push, 0, 1},
			{code.Capref, 1, 1},
			{code.S2i, nil, 1},
			{code.Push, int64(5), 1},
			{code.Icmp, 1, 1},
			{code.Jnm, 10, 1},
			{code.Push, true, 1},
			{code.Jmp, 11, 1},
			{code.Push, false, 1},
			{code.Jnm, 14, 1},
			{code.Push, true, 1},
			{code.Jmp, 15, 1},
			{code.Push, false, 1},
			{code.Jnm, 18, 1},
			{code.Setmatched, false, 1},
			{code.Setmatched, true, 1},
		},
		nil,
		nil,
		0,
	},
	{
		"binop arith type conversion", `
gauge var
/(?P<x>\d+) (\d+\.\d+)/ {
  var = $x + $2
}`,
		[]code.Instr{
			{code.Match, 0, 2},
			{code.Jnm, 15, 2},
			{code.Setmatched, false, 2},
			{code.Mload, 0, 3},
			{code.Dload, 0, 3},
			{code.Push, 0, 3},
			{code.Capref, 1, 3},
			{code.S2i, nil, 3},
			{code.I2f, nil, 3},
			{code.Push, 0, 3},
			{code.Capref, 2, 3},
			{code.S2f, nil, 3},
			{code.Fadd, nil, 3},
			{code.Fset, nil, 3},
			{code.Setmatched, true, 2},
		},
		nil,
		nil,
		0,
	},
	{
		"binop compare type conversion", `
counter var
/(?P<x>\d+) (\d+\.\d+)/ {
  $x > $2 {
    var++
  }
}`,
		[]code.Instr{
			{code.Match, 0, 2},
			{code.Jnm, 22, 2},
			{code.Setmatched, false, 2},
			{code.Push, 0, 3},
			{code.Capref, 1, 3},
			{code.S2i, nil, 3},
			{code.I2f, nil, 3},
			{code.Push, 0, 3},
			{code.Capref, 2, 3},
			{code.S2f, nil, 3},
			{code.Fcmp, 1, 3},
			{code.Jnm, 14, 3},
			{code.Push, true, 3},
			{code.Jmp, 15, 3},
			{code.Push, false, 3},
			{code.Jnm, 21, 3},
			{code.Setmatched, false, 3},
			{code.Mload, 0, 4},
			{code.Dload, 0, 4},
			{code.Inc, nil, 4},
			{code.Setmatched, true, 3},
			{code.Setmatched, true, 2},
		},
		nil,
		nil,
		0,
	},
	{"set string", `
text foo
/(.*)/ {
  foo = $1
}
`, []code.Instr{
		{code.Match, 0, 2},
		{code.Jnm, 9, 2},
		{code.Setmatched, false, 2},
		{code.Mload, 0, 3},
		{code.Dload, 0, 3},
		{code.Push, 0, 3},
		{code.Capref, 1, 3},
		{code.Sset, nil, 3},
		{code.Setmatched, true, 2},
	},
		nil,
		nil,
		0,
	},

	{
		"concat to text", `
text foo
/(?P<v>.*)/ {
		foo += $v
}`,
		[]code.Instr{
			{code.Match, 0, 2},
			{code.Jnm, 12, 2},
			{code.Setmatched, false, 2},
			{code.Mload, 0, 3},
			{code.Dload, 0, 3},
			{code.Mload, 0, 3},
			{code.Dload, 0, 3},
			{code.Push, 0, 3},
			{code.Capref, 1, 3},
			{code.Cat, nil, 3},
			{code.Sset, nil, 3},
			{code.Setmatched, true, 2},
		},
		nil,
		nil,
		0,
	},
	{"decrement", `
counter i
// {
  i--
}`, []code.Instr{
		{code.Match, 0, 2},
		{code.Jnm, 7, 2},
		{code.Setmatched, false, 2},
		{code.Mload, 0, 3},
		{code.Dload, 0, 3},
		{code.Dec, nil, 3},
		{code.Setmatched, true, 2},
	},
		nil,
		nil,
		0,
	},
	{"capref and settime", `
/(\d+)/ {
  settime($1)
}`, []code.Instr{
		{code.Match, 0, 1},
		{code.Jnm, 8, 1},
		{code.Setmatched, false, 1},
		{code.Push, 0, 2},
		{code.Capref, 1, 2},
		{code.S2i, nil, 2},
		{code.Settime, 1, 2},
		{code.Setmatched, true, 1},
	},
		nil,
		nil,
		0,
	},
	{"cast to self", `
/(\d+)/ {
settime(int($1))
}`, []code.Instr{
		{code.Match, 0, 1},
		{code.Jnm, 8, 1},
		{code.Setmatched, false, 1},
		{code.Push, 0, 2},
		{code.Capref, 1, 2},
		{code.S2i, nil, 2},
		{code.Settime, 1, 2},
		{code.Setmatched, true, 1},
	},
		nil,
		nil,
		0,
	},
	{"stop", `
stop
`, []code.Instr{
		{code.Stop, nil, 1},
	},
		nil,
		nil,
		0,
	},
	{"stop inside", `
// {
stop
}
`, []code.Instr{
		{code.Match, 0, 1},
		{code.Jnm, 5, 1},
		{code.Setmatched, false, 1},
		{code.Stop, nil, 2},
		{code.Setmatched, true, 1},
	},
		nil,
		nil,
		0,
	},
	{
		"log_filter with new line",
		`log_filter "/tmp/log1", "/tmp/log2"
`,
		nil,
		nil,
		[]string{
			"/tmp/log1",
			"/tmp/log2",
		},
		0,
	},
	{
		"log_filter without new line",
		`log_filter "/tmp/log1", "/tmp/log2"`,
		nil,
		nil,
		[]string{
			"/tmp/log1",
			"/tmp/log2",
		},
		0,
	},
	{
		"log_filter unquoted", // only works if the logfile is an ID ie a word
		`log_filter tmplog1, tmplog2`,
		nil,
		nil,
		[]string{
			"tmplog1",
			"tmplog2",
		},
		0,
	},
	{
		"log_filter before clause",
		`
log_filter "/tmp/log1", "/tmp/log2"
20.0
`,
		[]code.Instr{
			{code.Push, 20.0, 2},
		},
		nil,
		[]string{
			"/tmp/log1",
			"/tmp/log2",
		},
		0,
	},
	{
		"log_filter after clause",
		`
20.0
log_filter "/tmp/log1", "/tmp/log2"
`,
		[]code.Instr{
			{code.Push, 20.0, 1},
		},
		nil,
		[]string{
			"/tmp/log1",
			"/tmp/log2",
		},
		0,
	},
	{
		"log_filter additive use",
		`log_filter tmplog1, tmplog2
log_filter tmplog1, tmplog3`,
		nil,
		nil,
		[]string{
			"tmplog1",
			"tmplog2",
			"tmplog1", // this is de-duplicated later before it is used in the runtime
			"tmplog3",
		},
		0,
	},
	{
		"nested decorators",
		`def b {
  def b {
    next
  }
  @b {
    next
  }
}
@b {
}`, nil, nil, nil, 0,
	},
	{"negative numbers in capture groups", `
gauge foo
/(?P<value_ms>-?\d+)/ {
foo += $value_ms / 1000.0
}`, []code.Instr{
		{code.Match, 0, 2},
		{code.Jnm, 16, 2},
		{code.Setmatched, false, 2},
		{code.Mload, 0, 3},
		{code.Dload, 0, 3},
		{code.Mload, 0, 3},
		{code.Dload, 0, 3},
		{code.Push, 0, 3},
		{code.Capref, 1, 3},
		{code.S2i, nil, 3},
		{code.I2f, nil, 3},
		{code.Push, 1000.0, 3},
		{code.Fdiv, nil, 3},
		{code.Fadd, nil, 3},
		{code.Fset, nil, 3},
		{code.Setmatched, true, 2},
	},
		nil,
		nil,
		0,
	},
	{"substitution", `
gauge foo
/(\d+,\d)/ {
  foo = int(subst(",", "", $1))
}`, []code.Instr{
		{code.Match, 0, 2},
		{code.Jnm, 13, 2},
		{code.Setmatched, false, 2},
		{code.Mload, 0, 3},
		{code.Dload, 0, 3},
		{code.Str, 0, 3},
		{code.Str, 1, 3},
		{code.Push, 0, 3},
		{code.Capref, 1, 3},
		{code.Subst, 3, 3},
		{code.S2i, nil, 3},
		{code.Iset, nil, 3},
		{code.Setmatched, true, 2},
	},
		nil,
		nil,
		0,
	},
	{"const term as pattern", `
const A /n/
A && 1 {
}
`, []code.Instr{
		{code.Match, 0, 0},
		{code.Jnm, 6, 0},
		{code.Push, int64(1), 2},
		{code.Jnm, 6, 0},
		{code.Push, true, 0},
		{code.Jmp, 7, 0},
		{code.Push, false, 0},
		{code.Jnm, 10, 0},
		{code.Setmatched, false, 0},
		{code.Setmatched, true, 0},
	},
		nil,
		nil,
		0,
	},
	{"string const in strptime", `
const STRPTIME_FORMAT "Jan _2"
/(.*)/ {
  strptime($1, STRPTIME_FORMAT)
}
`, []code.Instr{
		{code.Match, 0, 2},
		{code.Jnm, 8, 2},
		{code.Setmatched, false, 2},
		{code.Push, 0, 3},
		{code.Capref, 1, 3},
		{code.Str, 0, 3},
		{code.Strptime, 2, 3},
		{code.Setmatched, true, 2},
	},
		nil,
		nil,
		0,
	},
	{"ipmatch", `
counter internal
/client=(?P<ip>\S+)/ {
  ipmatch($ip, "10.0.0.0/8") {
    internal++
  }
}
`, []code.Instr{
		{code.Match, 0, 2},
		{code.Jnm, 13, 2},
		{code.Setmatched, false, 2},
		{code.Push, 0, 3},
		{code.Capref, 1, 3},
		{code.IPMatch, 0, 3},
		{code.Jnm, 12, 3},
		{code.Setmatched, false, 3},
		{code.Mload, 0, 4},
		{code.Dload, 0, 4},
		{code.Inc, nil, 4},
		{code.Setmatched, true, 3},
		{code.Setmatched, true, 2},
	},
		nil,
		nil,
		0,
	},
}

func TestCodeGenFromSource(t *testing.T) {
	for _, tc := range testCodeGenPrograms {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			ast, err := parser.Parse(tc.name, strings.NewReader(tc.source))
			testutil.FatalIfErr(t, err)
			ast, err = checker.Check(ast, 0, 0)
			if *codegenTestDebug {
				s := parser.Sexp{}
				s.EmitTypes = true
				t.Log("Typed AST:\n" + s.Dump(ast))
			}
			testutil.FatalIfErr(t, err)
			ir, err := codegen.Build(tc.name, ast)
			testutil.FatalIfErr(t, err)
			obj, err := codegen.Emit(ir)
			testutil.FatalIfErr(t, err)
			testutil.ExpectNoDiff(t, tc.expectedLogs, obj.LogRestriction, testutil.AllowUnexported(code.Instr{}))

			testutil.ExpectNoDiff(t, tc.prog, obj.Program, testutil.AllowUnexported(code.Instr{}))
		})
	}
}

var testCodeGenASTs = []struct {
	name string
	ast  ast.Node     // partial AST to be converted to bytecode
	prog []code.Instr // expected bytecode
}{
	{
		name: "subst",
		ast: &ast.BuiltinExpr{
			Name: "subst",
			Args: &ast.ExprList{
				Children: []ast.Node{
					&ast.StringLit{
						Text: "old",
					},
					&ast.StringLit{
						Text: "new",
					},
					&ast.StringLit{
						Text: "value",
					},
				},
			},
		},
		prog: []code.Instr{
			{code.Str, 0, 0},
			{code.Str, 1, 0},
			{code.Str, 2, 0},
			{code.Subst, 3, 0},
		},
	},
	{
		name: "regexp subst",
		ast: &ast.BuiltinExpr{
			Name: "subst",
			Args: &ast.ExprList{
				Children: []ast.Node{
					&ast.PatternExpr{
						Pattern: "a+",
						Expr: &ast.PatternLit{
							Pattern: "a+",
						},
					},
					&ast.StringLit{
						Text: "b",
					},
					&ast.StringLit{
						Text: "aaaaaa",
					},
				},
			},
		},
		prog: []code.Instr{
			{code.Str, 0, 0},
			{code.Str, 1, 0},
			{code.Push, 0, 0},
			{code.Rsubst, 3, 0},
		},
	},
}

func TestCodeGenFromAST(t *testing.T) {
	for _, tc := range testCodeGenASTs {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			ir, err := codegen.Build(tc.name, tc.ast)
			testutil.FatalIfErr(t, err)
			obj, err := codegen.Emit(ir)
			testutil.FatalIfErr(t, err)
			testutil.ExpectNoDiff(t, tc.prog, obj.Program, testutil.AllowUnexported(code.Instr{}))
		})
	}
}

func TestCodeGenIPMatchSets(t *testing.T) {
	source := `
/client=(?P<ip>\S+)/ {
  ipmatch($ip, "192.168.1.15, 10.0.0.0/8") {
  }
  ipmatch($ip, "2001:db8::/32") {
  }
}
`
	n, err := parser.Parse("ipmatch sets", strings.NewReader(source))
	testutil.FatalIfErr(t, err)
	n, err = checker.Check(n, 0, 0)
	testutil.FatalIfErr(t, err)
	ir, err := codegen.Build("ipmatch sets", n)
	testutil.FatalIfErr(t, err)
	obj, err := codegen.Emit(ir)
	testutil.FatalIfErr(t, err)

	var sets []string
	for _, s := range obj.IPSets {
		sets = append(sets, s.String())
	}
	if diff := testutil.Diff([]string{
		"10.0.0.0-10.255.255.255, 192.168.1.15",
		"2001:db8::-2001:db8:ffff:ffff:ffff:ffff:ffff:ffff",
	}, sets); diff != "" {
		t.Log("obj.IPSets")
		t.Error(diff)
	}

	// Each call refers to its own set, and the lists are not string constants.
	var operands []interface{}
	for _, i := range obj.Program {
		if i.Opcode == code.IPMatch {
			operands = append(operands, i.Operand)
		}
	}
	if diff := testutil.Diff([]interface{}{0, 1}, operands); diff != "" {
		t.Log("IPMatch operands")
		t.Error(diff)
	}
	if diff := testutil.Diff(0, len(obj.Strings)); diff != "" {
		t.Log("len(obj.Strings)")
		t.Error(diff)
	}
}

func TestBuild(t *testing.T) {
	tests := []struct {
		name         string
		source       string
		wantProg     []*code.BasicBlock
		wantInitProg []*code.BasicBlock
	}{
		{
			name:   "simple line counter",
			source: "counter lines_total\n/$/ { lines_total++\n }\n",
			wantProg: []*code.BasicBlock{
				{
					ID:         0,
					Instrs:     []code.Instr{{code.Match, 0, 1}},
					TermOp:     code.Jnm,
					Target:     1,
					Next:       3,
					SourceLine: 1,
				},
				{
					ID: 3,
					Instrs: []code.Instr{
						{code.Setmatched, false, 1},
						{code.Mload, 0, 1},
						{code.Dload, 0, 1},
						{code.Inc, nil, 1},
						{code.Setmatched, true, 1},
					},
					TermOp: code.Bad,
					Target: -1,
					Next:   1,
				},
				{
					ID:     1,
					TermOp: code.Bad,
					Target: -1,
					Next:   2,
				},
				{
					ID:     2,
					TermOp: code.Bad,
					Target: -1,
					Next:   -1,
				},
			},
		},
		{
			name: "cond else",
			source: `counter a
counter b
/$/ {
  a++
} else {
  b++
}
`,
			wantProg: []*code.BasicBlock{
				{
					ID:         0,
					Instrs:     []code.Instr{{code.Match, 0, 2}},
					TermOp:     code.Jnm,
					Target:     1,
					Next:       3,
					SourceLine: 2,
				},
				{
					ID: 3,
					Instrs: []code.Instr{
						{code.Setmatched, false, 2},
						{code.Mload, 0, 3},
						{code.Dload, 0, 3},
						{code.Inc, nil, 3},
						{code.Setmatched, true, 2},
					},
					TermOp:     code.Jmp,
					Target:     2,
					Next:       -1,
					SourceLine: 2,
				},
				{
					ID: 1,
					Instrs: []code.Instr{
						{code.Mload, 1, 5},
						{code.Dload, 0, 5},
						{code.Inc, nil, 5},
					},
					TermOp: code.Bad,
					Target: -1,
					Next:   2,
				},
				{
					ID:     2,
					TermOp: code.Bad,
					Target: -1,
					Next:   -1,
				},
			},
		},
		{
			name:   "del rewrites dload",
			source: "counter a by b\ndel a[\"k\"] after 1h\n",
			wantProg: []*code.BasicBlock{
				{
					ID: 0,
					Instrs: []code.Instr{
						{code.Push, time.Hour, 1},
						{code.Str, 0, 1},
						{code.Mload, 0, 1},
						{code.Expire, 1, 1},
					},
					TermOp: code.Bad,
					Target: -1,
					Next:   -1,
				},
			},
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			n, err := parser.Parse(tc.name, strings.NewReader(tc.source))
			testutil.FatalIfErr(t, err)
			n, err = checker.Check(n, 0, 0)
			testutil.FatalIfErr(t, err)
			ir, err := codegen.Build(tc.name, n)
			testutil.FatalIfErr(t, err)
			testutil.ExpectNoDiff(t, tc.wantProg, ir.Program, testutil.AllowUnexported(code.Instr{}))
			testutil.ExpectNoDiff(t, tc.wantInitProg, ir.InitProgram, testutil.AllowUnexported(code.Instr{}))
		})
	}
}

func TestBuildSequentialBeginBlocks(t *testing.T) {
	n := &ast.StmtList{
		Children: []ast.Node{
			&ast.BeginStmt{
				Block: &ast.IntLit{I: 1},
			},
			&ast.BeginStmt{
				Block: &ast.IntLit{I: 2},
			},
		},
	}
	ir, err := codegen.Build("begin blocks", n)
	testutil.FatalIfErr(t, err)

	wantProg := []*code.BasicBlock{
		{ID: 0, TermOp: code.Bad, Target: -1, Next: -1},
	}
	wantInit := []*code.BasicBlock{
		{
			ID:     1,
			Instrs: []code.Instr{{code.Push, int64(1), 0}},
			TermOp: code.Bad,
			Target: -1,
			Next:   2,
		},
		{
			ID:     2,
			Instrs: []code.Instr{{code.Push, int64(2), 0}},
			TermOp: code.Bad,
			Target: -1,
			Next:   -1,
		},
	}
	testutil.ExpectNoDiff(t, wantProg, ir.Program, testutil.AllowUnexported(code.Instr{}))
	testutil.ExpectNoDiff(t, wantInit, ir.InitProgram, testutil.AllowUnexported(code.Instr{}))
}

func TestEmit(t *testing.T) {
	tests := []struct {
		name     string
		prog     []*code.BasicBlock
		initProg []*code.BasicBlock
		want     []code.Instr
		wantInit []code.Instr
	}{
		{
			name: "empty",
			prog: nil,
			want: nil,
		},
		{
			name: "single empty block",
			prog: []*code.BasicBlock{
				{ID: 0, TermOp: code.Bad, Target: -1, Next: -1},
			},
			want: nil,
		},
		{
			name: "omit redundant jmp to next layout block",
			prog: []*code.BasicBlock{
				{
					ID:         0,
					Instrs:     []code.Instr{{code.Push, int64(1), 1}},
					TermOp:     code.Jmp,
					Target:     1,
					Next:       -1,
					SourceLine: 1,
				},
				{
					ID:     1,
					Instrs: []code.Instr{{code.Stop, nil, 1}},
					TermOp: code.Bad,
					Target: -1,
					Next:   -1,
				},
			},
			want: []code.Instr{
				{code.Push, int64(1), 1},
				{code.Stop, nil, 1},
			},
		},
		{
			name: "invert conditional jump when target is next layout block",
			prog: []*code.BasicBlock{
				{
					ID:         0,
					Instrs:     []code.Instr{{code.Scmp, 0, 1}},
					TermOp:     code.Jnm,
					Target:     1,
					Next:       2,
					SourceLine: 1,
				},
				{
					ID:     1,
					Instrs: []code.Instr{{code.Inc, nil, 2}},
					TermOp: code.Bad,
					Target: -1,
					Next:   2,
				},
				{
					ID:     2,
					Instrs: []code.Instr{{code.Stop, nil, 3}},
					TermOp: code.Bad,
					Target: -1,
					Next:   -1,
				},
			},
			want: []code.Instr{
				{code.Scmp, 0, 1},
				{code.Jm, 3, 1},
				{code.Inc, nil, 2},
				{code.Stop, nil, 3},
			},
		},
		{
			name: "emit jmp to exit when target is -1 and later blocks follow",
			prog: []*code.BasicBlock{
				{
					ID:         0,
					Instrs:     []code.Instr{{code.Match, 0, 1}},
					TermOp:     code.Jnm,
					Target:     2,
					Next:       1,
					SourceLine: 1,
				},
				{
					ID:         1,
					Instrs:     []code.Instr{{code.Inc, nil, 2}},
					TermOp:     code.Jmp,
					Target:     -1,
					Next:       -1,
					SourceLine: 2,
				},
				{
					ID:     2,
					Instrs: []code.Instr{{code.Stop, nil, 3}},
					TermOp: code.Bad,
					Target: -1,
					Next:   -1,
				},
			},
			want: []code.Instr{
				{code.Match, 0, 1},
				{code.Jnm, 4, 1},
				{code.Inc, nil, 2},
				{code.Jmp, 5, 2},
				{code.Stop, nil, 3},
			},
		},
		{
			name: "emits both Program and InitProgram",
			prog: []*code.BasicBlock{
				{
					ID:     0,
					Instrs: []code.Instr{{code.Stop, nil, 1}},
					TermOp: code.Bad,
					Target: -1,
					Next:   -1,
				},
			},
			initProg: []*code.BasicBlock{
				{
					ID:     1,
					Instrs: []code.Instr{{code.Push, int64(7), 1}},
					TermOp: code.Bad,
					Target: -1,
					Next:   -1,
				},
			},
			want:     []code.Instr{{code.Stop, nil, 1}},
			wantInit: []code.Instr{{code.Push, int64(7), 1}},
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			ir := &codegen.IR{
				Obj:         &code.Object{},
				Program:     tc.prog,
				InitProgram: tc.initProg,
			}
			obj, err := codegen.Emit(ir)
			testutil.FatalIfErr(t, err)
			testutil.ExpectNoDiff(t, tc.want, obj.Program, testutil.AllowUnexported(code.Instr{}))
			testutil.ExpectNoDiff(t, tc.wantInit, obj.InitProgram, testutil.AllowUnexported(code.Instr{}))
		})
	}
}
