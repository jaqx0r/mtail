// Copyright 2026 Google Inc. All Rights Reserved.
// This file is available under the Apache license.

package opt

import "github.com/jaqx0r/mtail/internal/runtime/code"

// OptimiseBytecode applies peephole optimisations to the compiled bytecode in obj.
func OptimiseBytecode(obj *code.Object) {
	if obj == nil {
		return
	}
	obj.Program = OptimiseProgram(obj.Program)
	obj.InitProgram = OptimiseProgram(obj.InitProgram)
}

// OptimiseProgram runs peephole optimisations on a bytecode instruction slice
// until a fixed point is reached, remapping jump targets as instructions are removed.
func OptimiseProgram(prog []code.Instr) []code.Instr {
	if len(prog) < 2 {
		return prog
	}
	out := make([]code.Instr, len(prog))
	copy(out, prog)
	for {
		var changed bool
		out, changed = optimiseProgramPass(out)
		if !changed || len(out) < 2 {
			break
		}
	}
	return out
}

func isJump(op code.Opcode) bool {
	return op == code.Jm || op == code.Jnm || op == code.Jmp
}

func isCondJump(op code.Opcode) bool {
	return op == code.Jm || op == code.Jnm
}

func invertJump(op code.Opcode) code.Opcode {
	if op == code.Jm {
		return code.Jnm
	}
	return code.Jm
}

func jumpTriggersOn(op code.Opcode, val bool) bool {
	return (op == code.Jm && val) || (op == code.Jnm && !val)
}

func isReversedCastPair(a, b code.Instr) bool {
	return (a.Opcode == code.S2i && a.Operand == nil && b.Opcode == code.I2s) ||
		(a.Opcode == code.I2s && b.Opcode == code.S2i && b.Operand == nil)
}

func optimiseProgramPass(prog []code.Instr) ([]code.Instr, bool) {
	n := len(prog)
	targets := make([]int, n+1)
	for _, instr := range prog {
		if isJump(instr.Opcode) {
			if t, ok := instr.Operand.(int); ok && t >= 0 && t <= n {
				targets[t]++
			}
		}
	}

	changed := false

	deleted := make([]bool, n)

	for i := 0; i < n; i++ {
		if deleted[i] {
			continue
		}

		// Collapse redundant boolean materialisation before a conditional jump:
		//   [i]   J1   i+3   (Jm or Jnm)
		//   [i+1] Push b1    (bool)
		//   [i+2] Jmp  i+4
		//   [i+3] Push !b1   (bool)
		//   [i+4] J2   T     (Jm or Jnm)
		// into a single conditional jump to T (inverting J1 when J2 triggers on b1).
		if target, b1, ok := matchDiamond(prog, i); ok &&
			(target < i+1 || target > i+4) &&
			targets[i+1] == 0 && targets[i+2] == 0 &&
			targets[i+3] == 1 && targets[i+4] == 1 {
			if jumpTriggersOn(prog[i+4].Opcode, b1) {
				prog[i].Opcode = invertJump(prog[i].Opcode)
			}
			prog[i].Operand = target
			deleted[i+1] = true
			deleted[i+2] = true
			deleted[i+3] = true
			deleted[i+4] = true
			changed = true
			i += 4
			continue
		}

		// Eliminate reversed unary cast pairs: s2i/i2s and i2s/s2i.
		if i+1 < n && !deleted[i+1] && targets[i+1] == 0 && isReversedCastPair(prog[i], prog[i+1]) {
			deleted[i] = true
			deleted[i+1] = true
			changed = true
			i++
			continue
		}
	}

	if changed {
		return compactAndRemap(prog, deleted), true
	}

	// Retarget conditional jumps that land on a constant bool push followed by a conditional jump.
	// Skip jumps that head a diamond pattern so shared short-circuit targets (e.g. && and || chains)
	// collapse cleanly without leaving dead materialisation code behind.
	for i := 0; i < n; i++ {
		if !isCondJump(prog[i].Opcode) {
			continue
		}
		if _, _, ok := matchDiamond(prog, i); ok {
			continue
		}
		dest, ok := prog[i].Operand.(int)
		if !ok || dest < 0 || dest+1 >= n {
			continue
		}
		if prog[dest].Opcode != code.Push {
			continue
		}
		b, okB := prog[dest].Operand.(bool)
		if !okB || !isCondJump(prog[dest+1].Opcode) {
			continue
		}
		dest2, ok2 := prog[dest+1].Operand.(int)
		if !ok2 {
			continue
		}
		var newDest int
		if jumpTriggersOn(prog[dest+1].Opcode, b) {
			newDest = dest2
		} else {
			newDest = dest + 2
		}
		if newDest > dest && newDest <= n {
			prog[i].Operand = newDest
			targets[dest]--
			targets[newDest]++
			changed = true
		}
	}

	return prog, changed
}

func matchDiamond(prog []code.Instr, i int) (target int, b1 bool, ok bool) {
	n := len(prog)
	if i+4 >= n {
		return 0, false, false
	}
	if !isCondJump(prog[i].Opcode) ||
		prog[i+1].Opcode != code.Push ||
		prog[i+2].Opcode != code.Jmp ||
		prog[i+3].Opcode != code.Push ||
		!isCondJump(prog[i+4].Opcode) {
		return 0, false, false
	}
	t1, ok1 := prog[i].Operand.(int)
	b1, okB1 := prog[i+1].Operand.(bool)
	t2, ok2 := prog[i+2].Operand.(int)
	b2, okB2 := prog[i+3].Operand.(bool)
	target, okT := prog[i+4].Operand.(int)
	if !ok1 || !okB1 || !ok2 || !okB2 || !okT {
		return 0, false, false
	}
	if t1 != i+3 || t2 != i+4 || b2 != !b1 || target < 0 || target > n {
		return 0, false, false
	}
	return target, b1, true
}

func compactAndRemap(prog []code.Instr, deleted []bool) []code.Instr {
	n := len(prog)
	newIndex := make([]int, n+1)
	next := 0
	for i := 0; i < n; i++ {
		newIndex[i] = next
		if !deleted[i] {
			next++
		}
	}
	newIndex[n] = next

	out := make([]code.Instr, 0, next)
	for i := 0; i < n; i++ {
		if deleted[i] {
			continue
		}
		instr := prog[i]
		if isJump(instr.Opcode) {
			if t, ok := instr.Operand.(int); ok && t >= 0 && t <= n {
				instr.Operand = newIndex[t]
			}
		}
		out = append(out, instr)
	}
	return out
}
