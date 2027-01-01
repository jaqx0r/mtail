// Copyright 2027 The mtail Authors. All Rights Reserved.
// This file is available under the Apache license.

package code

// BasicBlock represents a single-entry, single-exit sequence of bytecode
// instructions. Instrs must not contain jump instructions (Jm, Jnm, Jmp);
// control flow is represented solely by the terminator fields.
//
// Terminator semantics:
//   - TermOp == Bad:        unconditional fallthrough to Next (-1 exits).
//   - TermOp == Jmp:        unconditional jump to Target.
//   - TermOp == Jm / Jnm:   conditional jump to Target, otherwise Next (-1 exits).
type BasicBlock struct {
	ID         int
	Instrs     []Instr
	TermOp     Opcode
	Target     int
	Next       int
	SourceLine int
}

// IsCondJump reports whether op is a conditional jump opcode.
func IsCondJump(op Opcode) bool {
	return op == Jm || op == Jnm
}

// InvertJump returns the opposite conditional jump opcode.
func InvertJump(op Opcode) Opcode {
	if op == Jm {
		return Jnm
	}
	return Jm
}

// JumpTriggersOn reports whether conditional jump op is taken when the popped
// boolean value equals val.
func JumpTriggersOn(op Opcode, val bool) bool {
	return (op == Jm && val) || (op == Jnm && !val)
}
