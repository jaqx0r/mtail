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
	src := `counter foo
1 > 0 {
  foo++
}
`
	optCompiler, err := compiler.New()
	testutil.FatalIfErr(t, err)
	optObj, err := optCompiler.Compile("test", strings.NewReader(src))
	testutil.FatalIfErr(t, err)

	unoptCompiler, err := compiler.New(compiler.DisableOptimisation())
	testutil.FatalIfErr(t, err)
	unoptObj, err := unoptCompiler.Compile("test", strings.NewReader(src))
	testutil.FatalIfErr(t, err)

	wantOpt := []code.Instr{
		{Opcode: code.Push, Operand: int64(1), SourceLine: 1},
		{Opcode: code.Push, Operand: int64(0), SourceLine: 1},
		{Opcode: code.Icmp, Operand: 1, SourceLine: 1},
		{Opcode: code.Jnm, Operand: 9, SourceLine: 1},
		{Opcode: code.Setmatched, Operand: false, SourceLine: 1},
		{Opcode: code.Mload, Operand: 0, SourceLine: 2},
		{Opcode: code.Dload, Operand: 0, SourceLine: 2},
		{Opcode: code.Inc, Operand: nil, SourceLine: 2},
		{Opcode: code.Setmatched, Operand: true, SourceLine: 1},
	}
	testutil.ExpectNoDiff(t, wantOpt, optObj.Program, testutil.AllowUnexported(code.Instr{}))
	if len(unoptObj.Program) <= len(optObj.Program) {
		t.Errorf("expected unoptimised program (%d instrs) to be longer than optimised (%d instrs)", len(unoptObj.Program), len(optObj.Program))
	}
}
