// Copyright 2019 Google Inc. All Rights Reserved.
// This file is available under the Apache license.

package compiler_test

import (
	"strings"
	"testing"

	"github.com/jaqx0r/mtail/internal/runtime/code"
	"github.com/jaqx0r/mtail/internal/runtime/compiler"
	"github.com/jaqx0r/mtail/internal/testutil"
)

func makeCompiler(t *testing.T) *compiler.Compiler {
	t.Helper()
	c, err := compiler.New(compiler.EmitAst(), compiler.EmitAstTypes())
	testutil.FatalIfErr(t, err)
	return c
}

func TestCompileParserError(t *testing.T) {
	c := makeCompiler(t)
	r := strings.NewReader("bad program")
	_, err := c.Compile("test", r)
	if err == nil {
		t.Errorf("expected error, got nil")
	}
}

func TestCompileCheckerError(t *testing.T) {
	c := makeCompiler(t)
	r := strings.NewReader(`// {
i++
}`)
	_, err := c.Compile("test", r)
	if err == nil {
		t.Error("expected error, got nil")
	}
}

func TestCompileCodegen(t *testing.T) {
	c := makeCompiler(t)
	r := strings.NewReader(`counter i
// {
  i++
}`)
	_, err := c.Compile("test", r)
	if err != nil {
		t.Error(err)
	}
}

func TestCompileBytecodeOptimisation(t *testing.T) {
	tests := []struct {
		name    string
		src     string
		wantOpt []code.Instr
	}{
		{
			name: "comparison jump collapse",
			src: `counter foo
1 > 0 {
  foo++
}
`,
			wantOpt: []code.Instr{
				{Opcode: code.Push, Operand: int64(1), SourceLine: 1},
				{Opcode: code.Push, Operand: int64(0), SourceLine: 1},
				{Opcode: code.Icmp, Operand: 1, SourceLine: 1},
				{Opcode: code.Jnm, Operand: 9, SourceLine: 1},
				{Opcode: code.Setmatched, Operand: false, SourceLine: 1},
				{Opcode: code.Mload, Operand: 0, SourceLine: 2},
				{Opcode: code.Dload, Operand: 0, SourceLine: 2},
				{Opcode: code.Inc, Operand: nil, SourceLine: 2},
				{Opcode: code.Setmatched, Operand: true, SourceLine: 1},
			},
		},
		{
			name: "nested or short-circuit collapse",
			src: `counter foo
/(.*)/ {
  $1 == "foo" || $1 == "bar" {
    foo++
  }
}
`,
			wantOpt: []code.Instr{
				{Opcode: code.Match, Operand: 0, SourceLine: 1},
				{Opcode: code.Jnm, Operand: 19, SourceLine: 1},
				{Opcode: code.Setmatched, Operand: false, SourceLine: 1},
				{Opcode: code.Push, Operand: 0, SourceLine: 2},
				{Opcode: code.Capref, Operand: 1, SourceLine: 2},
				{Opcode: code.Str, Operand: 0, SourceLine: 2},
				{Opcode: code.Scmp, Operand: 0, SourceLine: 2},
				{Opcode: code.Jm, Operand: 13, SourceLine: 2},
				{Opcode: code.Push, Operand: 0, SourceLine: 2},
				{Opcode: code.Capref, Operand: 1, SourceLine: 2},
				{Opcode: code.Str, Operand: 1, SourceLine: 2},
				{Opcode: code.Scmp, Operand: 0, SourceLine: 2},
				{Opcode: code.Jnm, Operand: 18, SourceLine: 2},
				{Opcode: code.Setmatched, Operand: false, SourceLine: 2},
				{Opcode: code.Mload, Operand: 0, SourceLine: 3},
				{Opcode: code.Dload, Operand: 0, SourceLine: 3},
				{Opcode: code.Inc, Operand: nil, SourceLine: 3},
				{Opcode: code.Setmatched, Operand: true, SourceLine: 2},
				{Opcode: code.Setmatched, Operand: true, SourceLine: 1},
			},
		},
		{
			name: "nested and short-circuit collapse",
			src: `/(?P<x>\d+)/ && $x > 5 {
}
`,
			wantOpt: []code.Instr{
				{Opcode: code.Match, Operand: 0, SourceLine: 0},
				{Opcode: code.Jnm, Operand: 10, SourceLine: 0},
				{Opcode: code.Push, Operand: 0, SourceLine: 0},
				{Opcode: code.Capref, Operand: 1, SourceLine: 0},
				{Opcode: code.S2i, Operand: nil, SourceLine: 0},
				{Opcode: code.Push, Operand: int64(5), SourceLine: 0},
				{Opcode: code.Icmp, Operand: 1, SourceLine: 0},
				{Opcode: code.Jnm, Operand: 10, SourceLine: 0},
				{Opcode: code.Setmatched, Operand: false, SourceLine: 0},
				{Opcode: code.Setmatched, Operand: true, SourceLine: 0},
			},
		},
		{
			name: "reversed cast elimination",
			src: `counter c by a
/(\d+)/ {
  c[string($1)]++
}
`,
			wantOpt: []code.Instr{
				{Opcode: code.Match, Operand: 0, SourceLine: 1},
				{Opcode: code.Jnm, Operand: 9, SourceLine: 1},
				{Opcode: code.Setmatched, Operand: false, SourceLine: 1},
				{Opcode: code.Push, Operand: 0, SourceLine: 2},
				{Opcode: code.Capref, Operand: 1, SourceLine: 2},
				{Opcode: code.Mload, Operand: 0, SourceLine: 2},
				{Opcode: code.Dload, Operand: 1, SourceLine: 2},
				{Opcode: code.Inc, Operand: nil, SourceLine: 2},
				{Opcode: code.Setmatched, Operand: true, SourceLine: 1},
			},
		},
	}

	optCompiler, err := compiler.New()
	testutil.FatalIfErr(t, err)
	unoptCompiler, err := compiler.New(compiler.DisableOptimisation())
	testutil.FatalIfErr(t, err)

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			optObj, err := optCompiler.Compile("test", strings.NewReader(tc.src))
			testutil.FatalIfErr(t, err)
			unoptObj, err := unoptCompiler.Compile("test", strings.NewReader(tc.src))
			testutil.FatalIfErr(t, err)

			testutil.ExpectNoDiff(t, tc.wantOpt, optObj.Program, testutil.AllowUnexported(code.Instr{}))
			if len(unoptObj.Program) <= len(optObj.Program) {
				t.Errorf("expected unoptimised program (%d instrs) to be longer than optimised (%d instrs)", len(unoptObj.Program), len(optObj.Program))
			}
		})
	}
}
