// Copyright 2026 Google Inc. All Rights Reserved.
// This file is available under the Apache license.

package opt_test

import (
	"testing"

	"github.com/jaqx0r/mtail/internal/runtime/code"
	"github.com/jaqx0r/mtail/internal/runtime/compiler/opt"
	"github.com/jaqx0r/mtail/internal/testutil"
)

func TestOptimiseProgram(t *testing.T) {
	tests := []struct {
		name string
		in   []code.Instr
		want []code.Instr
	}{
		{
			name: "empty",
			in:   nil,
			want: nil,
		},
		{
			name: "single instruction",
			in: []code.Instr{
				{Opcode: code.Stop, Operand: nil, SourceLine: 1},
			},
			want: []code.Instr{
				{Opcode: code.Stop, Operand: nil, SourceLine: 1},
			},
		},
		{
			name: "collapse comparison jnm true false jnm",
			in: []code.Instr{
				{Opcode: code.Push, Operand: int64(1), SourceLine: 1},
				{Opcode: code.Push, Operand: int64(0), SourceLine: 1},
				{Opcode: code.Icmp, Operand: 1, SourceLine: 1},
				{Opcode: code.Jnm, Operand: 6, SourceLine: 1},
				{Opcode: code.Push, Operand: true, SourceLine: 1},
				{Opcode: code.Jmp, Operand: 7, SourceLine: 1},
				{Opcode: code.Push, Operand: false, SourceLine: 1},
				{Opcode: code.Jnm, Operand: 13, SourceLine: 1},
				{Opcode: code.Setmatched, Operand: false, SourceLine: 1},
				{Opcode: code.Mload, Operand: 0, SourceLine: 2},
				{Opcode: code.Dload, Operand: 0, SourceLine: 2},
				{Opcode: code.Inc, Operand: nil, SourceLine: 2},
				{Opcode: code.Setmatched, Operand: true, SourceLine: 1},
			},
			want: []code.Instr{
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
			name: "collapse comparison jm true false jnm",
			in: []code.Instr{
				{Opcode: code.Push, Operand: int64(1), SourceLine: 1},
				{Opcode: code.Push, Operand: int64(0), SourceLine: 1},
				{Opcode: code.Icmp, Operand: 1, SourceLine: 1},
				{Opcode: code.Jm, Operand: 6, SourceLine: 1},
				{Opcode: code.Push, Operand: true, SourceLine: 1},
				{Opcode: code.Jmp, Operand: 7, SourceLine: 1},
				{Opcode: code.Push, Operand: false, SourceLine: 1},
				{Opcode: code.Jnm, Operand: 13, SourceLine: 1},
				{Opcode: code.Setmatched, Operand: false, SourceLine: 1},
				{Opcode: code.Mload, Operand: 0, SourceLine: 2},
				{Opcode: code.Dload, Operand: 0, SourceLine: 2},
				{Opcode: code.Inc, Operand: nil, SourceLine: 2},
				{Opcode: code.Setmatched, Operand: true, SourceLine: 1},
			},
			want: []code.Instr{
				{Opcode: code.Push, Operand: int64(1), SourceLine: 1},
				{Opcode: code.Push, Operand: int64(0), SourceLine: 1},
				{Opcode: code.Icmp, Operand: 1, SourceLine: 1},
				{Opcode: code.Jm, Operand: 9, SourceLine: 1},
				{Opcode: code.Setmatched, Operand: false, SourceLine: 1},
				{Opcode: code.Mload, Operand: 0, SourceLine: 2},
				{Opcode: code.Dload, Operand: 0, SourceLine: 2},
				{Opcode: code.Inc, Operand: nil, SourceLine: 2},
				{Opcode: code.Setmatched, Operand: true, SourceLine: 1},
			},
		},
		{
			name: "collapse inverted jnm true false jm",
			in: []code.Instr{
				{Opcode: code.Scmp, Operand: 0, SourceLine: 1},
				{Opcode: code.Jnm, Operand: 4, SourceLine: 1},
				{Opcode: code.Push, Operand: true, SourceLine: 1},
				{Opcode: code.Jmp, Operand: 5, SourceLine: 1},
				{Opcode: code.Push, Operand: false, SourceLine: 1},
				{Opcode: code.Jm, Operand: 7, SourceLine: 1},
				{Opcode: code.Stop, Operand: nil, SourceLine: 1},
			},
			want: []code.Instr{
				{Opcode: code.Scmp, Operand: 0, SourceLine: 1},
				{Opcode: code.Jm, Operand: 3, SourceLine: 1},
				{Opcode: code.Stop, Operand: nil, SourceLine: 1},
			},
		},
		{
			name: "collapse inverted jm false true jnm",
			in: []code.Instr{
				{Opcode: code.Scmp, Operand: 0, SourceLine: 1},
				{Opcode: code.Jm, Operand: 4, SourceLine: 1},
				{Opcode: code.Push, Operand: false, SourceLine: 1},
				{Opcode: code.Jmp, Operand: 5, SourceLine: 1},
				{Opcode: code.Push, Operand: true, SourceLine: 1},
				{Opcode: code.Jnm, Operand: 7, SourceLine: 1},
				{Opcode: code.Stop, Operand: nil, SourceLine: 1},
			},
			want: []code.Instr{
				{Opcode: code.Scmp, Operand: 0, SourceLine: 1},
				{Opcode: code.Jnm, Operand: 3, SourceLine: 1},
				{Opcode: code.Stop, Operand: nil, SourceLine: 1},
			},
		},
		{
			name: "collapse nested or comparisons",
			in: []code.Instr{
				{Opcode: code.Match, Operand: 0, SourceLine: 1},
				{Opcode: code.Jnm, Operand: 31, SourceLine: 1},
				{Opcode: code.Setmatched, Operand: false, SourceLine: 1},
				{Opcode: code.Push, Operand: 0, SourceLine: 2},
				{Opcode: code.Capref, Operand: 1, SourceLine: 2},
				{Opcode: code.Str, Operand: 0, SourceLine: 2},
				{Opcode: code.Scmp, Operand: 0, SourceLine: 2},
				{Opcode: code.Jnm, Operand: 10, SourceLine: 2},
				{Opcode: code.Push, Operand: true, SourceLine: 2},
				{Opcode: code.Jmp, Operand: 11, SourceLine: 2},
				{Opcode: code.Push, Operand: false, SourceLine: 2},
				{Opcode: code.Jm, Operand: 23, SourceLine: 2},
				{Opcode: code.Push, Operand: 0, SourceLine: 2},
				{Opcode: code.Capref, Operand: 1, SourceLine: 2},
				{Opcode: code.Str, Operand: 1, SourceLine: 2},
				{Opcode: code.Scmp, Operand: 0, SourceLine: 2},
				{Opcode: code.Jnm, Operand: 19, SourceLine: 2},
				{Opcode: code.Push, Operand: true, SourceLine: 2},
				{Opcode: code.Jmp, Operand: 20, SourceLine: 2},
				{Opcode: code.Push, Operand: false, SourceLine: 2},
				{Opcode: code.Jm, Operand: 23, SourceLine: 2},
				{Opcode: code.Push, Operand: false, SourceLine: 2},
				{Opcode: code.Jmp, Operand: 24, SourceLine: 2},
				{Opcode: code.Push, Operand: true, SourceLine: 2},
				{Opcode: code.Jnm, Operand: 30, SourceLine: 2},
				{Opcode: code.Setmatched, Operand: false, SourceLine: 2},
				{Opcode: code.Mload, Operand: 0, SourceLine: 3},
				{Opcode: code.Dload, Operand: 0, SourceLine: 3},
				{Opcode: code.Inc, Operand: nil, SourceLine: 3},
				{Opcode: code.Setmatched, Operand: true, SourceLine: 2},
				{Opcode: code.Setmatched, Operand: true, SourceLine: 1},
			},
			want: []code.Instr{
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
			name: "collapse nested and comparisons",
			in: []code.Instr{
				{Opcode: code.Match, Operand: 0, SourceLine: 1},
				{Opcode: code.Jnm, Operand: 14, SourceLine: 1},
				{Opcode: code.Push, Operand: 0, SourceLine: 1},
				{Opcode: code.Capref, Operand: 1, SourceLine: 1},
				{Opcode: code.S2i, Operand: nil, SourceLine: 1},
				{Opcode: code.Push, Operand: int64(5), SourceLine: 1},
				{Opcode: code.Icmp, Operand: 1, SourceLine: 1},
				{Opcode: code.Jnm, Operand: 10, SourceLine: 1},
				{Opcode: code.Push, Operand: true, SourceLine: 1},
				{Opcode: code.Jmp, Operand: 11, SourceLine: 1},
				{Opcode: code.Push, Operand: false, SourceLine: 1},
				{Opcode: code.Jnm, Operand: 14, SourceLine: 1},
				{Opcode: code.Push, Operand: true, SourceLine: 1},
				{Opcode: code.Jmp, Operand: 15, SourceLine: 1},
				{Opcode: code.Push, Operand: false, SourceLine: 1},
				{Opcode: code.Jnm, Operand: 18, SourceLine: 1},
				{Opcode: code.Setmatched, Operand: false, SourceLine: 1},
				{Opcode: code.Setmatched, Operand: true, SourceLine: 1},
			},
			want: []code.Instr{
				{Opcode: code.Match, Operand: 0, SourceLine: 1},
				{Opcode: code.Jnm, Operand: 10, SourceLine: 1},
				{Opcode: code.Push, Operand: 0, SourceLine: 1},
				{Opcode: code.Capref, Operand: 1, SourceLine: 1},
				{Opcode: code.S2i, Operand: nil, SourceLine: 1},
				{Opcode: code.Push, Operand: int64(5), SourceLine: 1},
				{Opcode: code.Icmp, Operand: 1, SourceLine: 1},
				{Opcode: code.Jnm, Operand: 10, SourceLine: 1},
				{Opcode: code.Setmatched, Operand: false, SourceLine: 1},
				{Opcode: code.Setmatched, Operand: true, SourceLine: 1},
			},
		},
		{
			name: "cond else jump remapping",
			in: []code.Instr{
				{Opcode: code.Push, Operand: int64(1), SourceLine: 2},
				{Opcode: code.Push, Operand: int64(0), SourceLine: 2},
				{Opcode: code.Icmp, Operand: 1, SourceLine: 2},
				{Opcode: code.Jnm, Operand: 6, SourceLine: 2},
				{Opcode: code.Push, Operand: true, SourceLine: 2},
				{Opcode: code.Jmp, Operand: 7, SourceLine: 2},
				{Opcode: code.Push, Operand: false, SourceLine: 2},
				{Opcode: code.Jnm, Operand: 14, SourceLine: 2},
				{Opcode: code.Setmatched, Operand: false, SourceLine: 2},
				{Opcode: code.Mload, Operand: 0, SourceLine: 3},
				{Opcode: code.Dload, Operand: 0, SourceLine: 3},
				{Opcode: code.Inc, Operand: nil, SourceLine: 3},
				{Opcode: code.Setmatched, Operand: true, SourceLine: 2},
				{Opcode: code.Jmp, Operand: 17, SourceLine: 2},
				{Opcode: code.Mload, Operand: 1, SourceLine: 5},
				{Opcode: code.Dload, Operand: 0, SourceLine: 5},
				{Opcode: code.Inc, Operand: nil, SourceLine: 5},
			},
			want: []code.Instr{
				{Opcode: code.Push, Operand: int64(1), SourceLine: 2},
				{Opcode: code.Push, Operand: int64(0), SourceLine: 2},
				{Opcode: code.Icmp, Operand: 1, SourceLine: 2},
				{Opcode: code.Jnm, Operand: 10, SourceLine: 2},
				{Opcode: code.Setmatched, Operand: false, SourceLine: 2},
				{Opcode: code.Mload, Operand: 0, SourceLine: 3},
				{Opcode: code.Dload, Operand: 0, SourceLine: 3},
				{Opcode: code.Inc, Operand: nil, SourceLine: 3},
				{Opcode: code.Setmatched, Operand: true, SourceLine: 2},
				{Opcode: code.Jmp, Operand: 13, SourceLine: 2},
				{Opcode: code.Mload, Operand: 1, SourceLine: 5},
				{Opcode: code.Dload, Operand: 0, SourceLine: 5},
				{Opcode: code.Inc, Operand: nil, SourceLine: 5},
			},
		},
		{
			name: "eliminate s2i i2s",
			in: []code.Instr{
				{Opcode: code.Match, Operand: 0, SourceLine: 1},
				{Opcode: code.Jnm, Operand: 11, SourceLine: 1},
				{Opcode: code.Setmatched, Operand: false, SourceLine: 1},
				{Opcode: code.Push, Operand: 0, SourceLine: 2},
				{Opcode: code.Capref, Operand: 1, SourceLine: 2},
				{Opcode: code.S2i, Operand: nil, SourceLine: 2},
				{Opcode: code.I2s, Operand: nil, SourceLine: 2},
				{Opcode: code.Mload, Operand: 0, SourceLine: 2},
				{Opcode: code.Dload, Operand: 1, SourceLine: 2},
				{Opcode: code.Inc, Operand: nil, SourceLine: 2},
				{Opcode: code.Setmatched, Operand: true, SourceLine: 1},
			},
			want: []code.Instr{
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
		{
			name: "eliminate i2s s2i",
			in: []code.Instr{
				{Opcode: code.Push, Operand: int64(42), SourceLine: 1},
				{Opcode: code.I2s, Operand: nil, SourceLine: 1},
				{Opcode: code.S2i, Operand: nil, SourceLine: 1},
				{Opcode: code.Stop, Operand: nil, SourceLine: 1},
			},
			want: []code.Instr{
				{Opcode: code.Push, Operand: int64(42), SourceLine: 1},
				{Opcode: code.Stop, Operand: nil, SourceLine: 1},
			},
		},
		{
			name: "preserve strtol s2i with base operand",
			in: []code.Instr{
				{Opcode: code.Str, Operand: 0, SourceLine: 1},
				{Opcode: code.Push, Operand: int64(16), SourceLine: 1},
				{Opcode: code.S2i, Operand: 2, SourceLine: 1},
				{Opcode: code.I2s, Operand: nil, SourceLine: 1},
			},
			want: []code.Instr{
				{Opcode: code.Str, Operand: 0, SourceLine: 1},
				{Opcode: code.Push, Operand: int64(16), SourceLine: 1},
				{Opcode: code.S2i, Operand: 2, SourceLine: 1},
				{Opcode: code.I2s, Operand: nil, SourceLine: 1},
			},
		},
		{
			name: "preserve cast pair when second instruction is jump target",
			in: []code.Instr{
				{Opcode: code.Jmp, Operand: 2, SourceLine: 1},
				{Opcode: code.S2i, Operand: nil, SourceLine: 1},
				{Opcode: code.I2s, Operand: nil, SourceLine: 1},
			},
			want: []code.Instr{
				{Opcode: code.Jmp, Operand: 2, SourceLine: 1},
				{Opcode: code.S2i, Operand: nil, SourceLine: 1},
				{Opcode: code.I2s, Operand: nil, SourceLine: 1},
			},
		},
		{
			name: "preserve diamond when internal instruction is jump target",
			in: []code.Instr{
				{Opcode: code.Jmp, Operand: 2, SourceLine: 1},
				{Opcode: code.Jnm, Operand: 4, SourceLine: 1},
				{Opcode: code.Push, Operand: true, SourceLine: 1},
				{Opcode: code.Jmp, Operand: 5, SourceLine: 1},
				{Opcode: code.Push, Operand: false, SourceLine: 1},
				{Opcode: code.Jnm, Operand: 7, SourceLine: 1},
				{Opcode: code.Stop, Operand: nil, SourceLine: 1},
			},
			want: []code.Instr{
				{Opcode: code.Jmp, Operand: 2, SourceLine: 1},
				{Opcode: code.Jnm, Operand: 4, SourceLine: 1},
				{Opcode: code.Push, Operand: true, SourceLine: 1},
				{Opcode: code.Jmp, Operand: 5, SourceLine: 1},
				{Opcode: code.Push, Operand: false, SourceLine: 1},
				{Opcode: code.Jnm, Operand: 7, SourceLine: 1},
				{Opcode: code.Stop, Operand: nil, SourceLine: 1},
			},
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			got := opt.OptimiseProgram(tc.in)
			testutil.ExpectNoDiff(t, tc.want, got, testutil.AllowUnexported(code.Instr{}))
		})
	}
}

func TestOptimiseBytecode(t *testing.T) {
	// Ensure nil is safe.
	opt.OptimiseBytecode(nil)

	obj := &code.Object{
		Program: []code.Instr{
			{Opcode: code.Push, Operand: int64(1), SourceLine: 1},
			{Opcode: code.I2s, Operand: nil, SourceLine: 1},
			{Opcode: code.S2i, Operand: nil, SourceLine: 1},
		},
		InitProgram: []code.Instr{
			{Opcode: code.Icmp, Operand: 1, SourceLine: 1},
			{Opcode: code.Jnm, Operand: 4, SourceLine: 1},
			{Opcode: code.Push, Operand: true, SourceLine: 1},
			{Opcode: code.Jmp, Operand: 5, SourceLine: 1},
			{Opcode: code.Push, Operand: false, SourceLine: 1},
			{Opcode: code.Jnm, Operand: 7, SourceLine: 1},
			{Opcode: code.Stop, Operand: nil, SourceLine: 1},
		},
	}
	opt.OptimiseBytecode(obj)

	wantProg := []code.Instr{
		{Opcode: code.Push, Operand: int64(1), SourceLine: 1},
	}
	wantInit := []code.Instr{
		{Opcode: code.Icmp, Operand: 1, SourceLine: 1},
		{Opcode: code.Jnm, Operand: 3, SourceLine: 1},
		{Opcode: code.Stop, Operand: nil, SourceLine: 1},
	}
	testutil.ExpectNoDiff(t, wantProg, obj.Program, testutil.AllowUnexported(code.Instr{}))
	testutil.ExpectNoDiff(t, wantInit, obj.InitProgram, testutil.AllowUnexported(code.Instr{}))
}
