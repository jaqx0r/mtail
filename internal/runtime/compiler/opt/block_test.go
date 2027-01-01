// Copyright 2027 The mtail Authors. All Rights Reserved.
// This file is available under the Apache license.

package opt_test

import (
	"testing"

	"github.com/jaqx0r/mtail/internal/runtime/code"
	"github.com/jaqx0r/mtail/internal/runtime/compiler/opt"
	"github.com/jaqx0r/mtail/internal/testutil"
)

func TestOptimiseBlocks(t *testing.T) {
	tests := []struct {
		name string
		in   []*code.BasicBlock
		want []*code.BasicBlock
	}{
		{
			name: "empty",
			in:   nil,
			want: nil,
		},
		{
			name: "single block",
			in: []*code.BasicBlock{
				{
					ID:     0,
					Instrs: []code.Instr{{Opcode: code.Stop, SourceLine: 1}},
					TermOp: code.Bad,
					Target: -1,
					Next:   -1,
				},
			},
			want: []*code.BasicBlock{
				{
					ID:     0,
					Instrs: []code.Instr{{Opcode: code.Stop, SourceLine: 1}},
					TermOp: code.Bad,
					Target: -1,
					Next:   -1,
				},
			},
		},
		{
			name: "collapse comparison jnm true false jnm",
			in: []*code.BasicBlock{
				{
					ID: 0,
					Instrs: []code.Instr{
						{Opcode: code.Push, Operand: int64(1), SourceLine: 1},
						{Opcode: code.Push, Operand: int64(0), SourceLine: 1},
						{Opcode: code.Icmp, Operand: 1, SourceLine: 1},
					},
					TermOp: code.Jnm,
					Target: 2,
					Next:   1,
				},
				{
					ID:     1,
					Instrs: []code.Instr{{Opcode: code.Push, Operand: true, SourceLine: 1}},
					TermOp: code.Jmp,
					Target: 3,
					Next:   -1,
				},
				{
					ID:     2,
					Instrs: []code.Instr{{Opcode: code.Push, Operand: false, SourceLine: 1}},
					TermOp: code.Bad,
					Target: -1,
					Next:   3,
				},
				{
					ID:     3,
					TermOp: code.Jnm,
					Target: 5,
					Next:   4,
				},
				{
					ID:     4,
					Instrs: []code.Instr{{Opcode: code.Inc, SourceLine: 2}},
					TermOp: code.Bad,
					Target: -1,
					Next:   5,
				},
				{
					ID:     5,
					Instrs: []code.Instr{{Opcode: code.Stop, SourceLine: 1}},
					TermOp: code.Bad,
					Target: -1,
					Next:   -1,
				},
			},
			want: []*code.BasicBlock{
				{
					ID: 0,
					Instrs: []code.Instr{
						{Opcode: code.Push, Operand: int64(1), SourceLine: 1},
						{Opcode: code.Push, Operand: int64(0), SourceLine: 1},
						{Opcode: code.Icmp, Operand: 1, SourceLine: 1},
					},
					TermOp: code.Jnm,
					Target: 5,
					Next:   4,
				},
				{
					ID:     4,
					Instrs: []code.Instr{{Opcode: code.Inc, SourceLine: 2}},
					TermOp: code.Bad,
					Target: -1,
					Next:   5,
				},
				{
					ID:     5,
					Instrs: []code.Instr{{Opcode: code.Stop, SourceLine: 1}},
					TermOp: code.Bad,
					Target: -1,
					Next:   -1,
				},
			},
		},
		{
			name: "collapse inverted comparison feeding jm",
			in: []*code.BasicBlock{
				{
					ID:     0,
					Instrs: []code.Instr{{Opcode: code.Scmp, Operand: 0, SourceLine: 1}},
					TermOp: code.Jnm,
					Target: 2,
					Next:   1,
				},
				{
					ID:     1,
					Instrs: []code.Instr{{Opcode: code.Push, Operand: true, SourceLine: 1}},
					TermOp: code.Jmp,
					Target: 3,
					Next:   -1,
				},
				{
					ID:     2,
					Instrs: []code.Instr{{Opcode: code.Push, Operand: false, SourceLine: 1}},
					TermOp: code.Bad,
					Target: -1,
					Next:   3,
				},
				{
					ID:     3,
					TermOp: code.Jm,
					Target: 5,
					Next:   4,
				},
				{
					ID:     4,
					Instrs: []code.Instr{{Opcode: code.Inc, SourceLine: 2}},
					TermOp: code.Bad,
					Target: -1,
					Next:   5,
				},
				{
					ID:     5,
					Instrs: []code.Instr{{Opcode: code.Stop, SourceLine: 1}},
					TermOp: code.Bad,
					Target: -1,
					Next:   -1,
				},
			},
			want: []*code.BasicBlock{
				{
					ID:     0,
					Instrs: []code.Instr{{Opcode: code.Scmp, Operand: 0, SourceLine: 1}},
					TermOp: code.Jnm,
					Target: 4,
					Next:   5,
				},
				{
					ID:     4,
					Instrs: []code.Instr{{Opcode: code.Inc, SourceLine: 2}},
					TermOp: code.Bad,
					Target: -1,
					Next:   5,
				},
				{
					ID:     5,
					Instrs: []code.Instr{{Opcode: code.Stop, SourceLine: 1}},
					TermOp: code.Bad,
					Target: -1,
					Next:   -1,
				},
			},
		},
		{
			name: "thread empty forwarding blocks and drop dead blocks",
			in: []*code.BasicBlock{
				{
					ID:     0,
					Instrs: []code.Instr{{Opcode: code.Push, Operand: int64(1), SourceLine: 1}},
					TermOp: code.Jmp,
					Target: 1,
					Next:   -1,
				},
				{
					ID:     1,
					TermOp: code.Bad,
					Target: -1,
					Next:   2,
				},
				{
					ID:     2,
					TermOp: code.Jmp,
					Target: 4,
					Next:   -1,
				},
				{
					ID:     3,
					Instrs: []code.Instr{{Opcode: code.Inc, SourceLine: 1}},
					TermOp: code.Bad,
					Target: -1,
					Next:   -1,
				},
				{
					ID:     4,
					Instrs: []code.Instr{{Opcode: code.Stop, SourceLine: 1}},
					TermOp: code.Bad,
					Target: -1,
					Next:   -1,
				},
			},
			want: []*code.BasicBlock{
				{
					ID:     0,
					Instrs: []code.Instr{{Opcode: code.Push, Operand: int64(1), SourceLine: 1}},
					TermOp: code.Jmp,
					Target: 4,
					Next:   -1,
				},
				{
					ID:     4,
					Instrs: []code.Instr{{Opcode: code.Stop, SourceLine: 1}},
					TermOp: code.Bad,
					Target: -1,
					Next:   -1,
				},
			},
		},
		{
			name: "eliminate reversed cast pairs",
			in: []*code.BasicBlock{
				{
					ID: 0,
					Instrs: []code.Instr{
						{Opcode: code.Capref, Operand: 1, SourceLine: 1},
						{Opcode: code.S2i, SourceLine: 1},
						{Opcode: code.I2s, SourceLine: 1},
						{Opcode: code.Push, Operand: int64(1), SourceLine: 2},
						{Opcode: code.I2s, SourceLine: 2},
						{Opcode: code.S2i, SourceLine: 2},
					},
					TermOp: code.Bad,
					Target: -1,
					Next:   -1,
				},
			},
			want: []*code.BasicBlock{
				{
					ID: 0,
					Instrs: []code.Instr{
						{Opcode: code.Capref, Operand: 1, SourceLine: 1},
						{Opcode: code.Push, Operand: int64(1), SourceLine: 2},
					},
					TermOp: code.Bad,
					Target: -1,
					Next:   -1,
				},
			},
		},
		{
			name: "preserve strtol s2i with base operand",
			in: []*code.BasicBlock{
				{
					ID: 0,
					Instrs: []code.Instr{
						{Opcode: code.Str, Operand: 0, SourceLine: 1},
						{Opcode: code.Push, Operand: int64(16), SourceLine: 1},
						{Opcode: code.S2i, Operand: 2, SourceLine: 1},
						{Opcode: code.I2s, SourceLine: 1},
					},
					TermOp: code.Bad,
					Target: -1,
					Next:   -1,
				},
			},
			want: []*code.BasicBlock{
				{
					ID: 0,
					Instrs: []code.Instr{
						{Opcode: code.Str, Operand: 0, SourceLine: 1},
						{Opcode: code.Push, Operand: int64(16), SourceLine: 1},
						{Opcode: code.S2i, Operand: 2, SourceLine: 1},
						{Opcode: code.I2s, SourceLine: 1},
					},
					TermOp: code.Bad,
					Target: -1,
					Next:   -1,
				},
			},
		},
		{
			name: "do not fold casts across block boundaries",
			in: []*code.BasicBlock{
				{
					ID:     0,
					Instrs: []code.Instr{{Opcode: code.S2i, SourceLine: 1}},
					TermOp: code.Bad,
					Target: -1,
					Next:   1,
				},
				{
					ID:     1,
					Instrs: []code.Instr{{Opcode: code.I2s, SourceLine: 1}},
					TermOp: code.Bad,
					Target: -1,
					Next:   -1,
				},
			},
			want: []*code.BasicBlock{
				{
					ID:     0,
					Instrs: []code.Instr{{Opcode: code.S2i, SourceLine: 1}},
					TermOp: code.Bad,
					Target: -1,
					Next:   1,
				},
				{
					ID:     1,
					Instrs: []code.Instr{{Opcode: code.I2s, SourceLine: 1}},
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
			got := opt.OptimiseBlocks(tc.in)
			testutil.ExpectNoDiff(t, tc.want, got, testutil.AllowUnexported(code.Instr{}))
		})
	}
}
