// Copyright 2027 The mtail Authors. All Rights Reserved.
// This file is available under the Apache license.

package opt

import "github.com/jaqx0r/mtail/internal/runtime/code"

// peepholeRule describes a local intra-block instruction rewrite.
// Because basic blocks have no interior jump targets, rules never need to
// check or update control-flow metadata.
type peepholeRule struct {
	length  int
	match   func([]code.Instr) bool
	replace func([]code.Instr) []code.Instr
}

var peepholeRules = []peepholeRule{
	{
		// Eliminate reversed unary cast pairs: s2i/i2s and i2s/s2i.
		// Binary s2i (strtol) has a non-nil base operand and is preserved.
		length: 2,
		match: func(w []code.Instr) bool {
			return (w[0].Opcode == code.S2i && w[0].Operand == nil && w[1].Opcode == code.I2s) ||
				(w[0].Opcode == code.I2s && w[1].Opcode == code.S2i && w[1].Operand == nil)
		},
		replace: func(_ []code.Instr) []code.Instr {
			return nil
		},
	},
}

// OptimiseBlocks runs intra-block peephole rules, branch threading, and dead
// block elimination over a basic-block slice until a fixed point is reached.
func OptimiseBlocks(blocks []*code.BasicBlock) []*code.BasicBlock {
	if len(blocks) == 0 {
		return blocks
	}
	for {
		changed := false
		for _, b := range blocks {
			if applyPeepholes(b) {
				changed = true
			}
		}
		if threadBranches(blocks) {
			changed = true
		}
		next := eliminateDeadBlocks(blocks)
		if len(next) != len(blocks) {
			changed = true
		}
		blocks = next
		if !changed {
			break
		}
	}
	return blocks
}

func applyPeepholes(b *code.BasicBlock) bool {
	if len(b.Instrs) == 0 {
		return false
	}
	changed := false
	out := make([]code.Instr, 0, len(b.Instrs))
	for i := 0; i < len(b.Instrs); {
		matched := false
		for _, rule := range peepholeRules {
			if i+rule.length <= len(b.Instrs) && rule.match(b.Instrs[i:i+rule.length]) {
				out = append(out, rule.replace(b.Instrs[i:i+rule.length])...)
				i += rule.length
				matched = true
				changed = true
				break
			}
		}
		if !matched {
			out = append(out, b.Instrs[i])
			i++
		}
	}
	if changed {
		b.Instrs = out
	}
	return changed
}

func threadBranches(blocks []*code.BasicBlock) bool {
	byID := make(map[int]*code.BasicBlock, len(blocks))
	for _, b := range blocks {
		byID[b.ID] = b
	}
	changed := false
	for _, b := range blocks {
		switch b.TermOp {
		case code.Bad:
			if b.Next != -1 {
				if next := resolveEmpty(byID, b.Next); next != b.Next {
					b.Next = next
					changed = true
				}
			}
		case code.Jmp:
			if b.Target != -1 {
				if target := resolveEmpty(byID, b.Target); target != b.Target {
					b.Target = target
					changed = true
				}
			}
		case code.Jm, code.Jnm:
			if b.Target != -1 {
				if target := resolveBoolTarget(byID, b.Target); target != b.Target {
					b.Target = target
					changed = true
				}
			}
			if b.Next != -1 {
				if next := resolveBoolTarget(byID, b.Next); next != b.Next {
					b.Next = next
					changed = true
				}
			}
		}
	}
	return changed
}

// resolveEmpty follows chains of empty unconditional forwarding blocks.
func resolveEmpty(byID map[int]*code.BasicBlock, id int) int {
	for steps := 0; steps <= len(byID); steps++ {
		b, ok := byID[id]
		if !ok || len(b.Instrs) != 0 {
			return id
		}
		switch b.TermOp {
		case code.Bad:
			if b.Next == id {
				return id
			}
			id = b.Next
		case code.Jmp:
			if b.Target == id {
				return id
			}
			id = b.Target
		default:
			return id
		}
	}
	return id
}

// resolveBoolTarget threads a conditional edge past empty forwarding blocks
// and constant-boolean push blocks that immediately feed a conditional jump.
func resolveBoolTarget(byID map[int]*code.BasicBlock, id int) int {
	cur := resolveEmpty(byID, id)
	b, ok := byID[cur]
	if !ok || len(b.Instrs) != 1 || b.Instrs[0].Opcode != code.Push {
		return cur
	}
	val, ok := b.Instrs[0].Operand.(bool)
	if !ok {
		return cur
	}

	var condBlock *code.BasicBlock
	switch b.TermOp {
	case code.Bad:
		condBlock = byID[resolveEmpty(byID, b.Next)]
	case code.Jmp:
		condBlock = byID[resolveEmpty(byID, b.Target)]
	case code.Jm, code.Jnm:
		condBlock = b
	default:
		return cur
	}
	if condBlock == nil || !code.IsCondJump(condBlock.TermOp) {
		return cur
	}
	if condBlock != b && len(condBlock.Instrs) != 0 {
		return cur
	}
	if code.JumpTriggersOn(condBlock.TermOp, val) {
		return resolveEmpty(byID, condBlock.Target)
	}
	return resolveEmpty(byID, condBlock.Next)
}

func eliminateDeadBlocks(blocks []*code.BasicBlock) []*code.BasicBlock {
	if len(blocks) == 0 {
		return blocks
	}
	byID := make(map[int]*code.BasicBlock, len(blocks))
	for _, b := range blocks {
		byID[b.ID] = b
	}
	reachable := make(map[int]bool, len(blocks))
	stack := []int{blocks[0].ID}
	for len(stack) > 0 {
		id := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if id == -1 || reachable[id] {
			continue
		}
		b, ok := byID[id]
		if !ok {
			continue
		}
		reachable[id] = true
		switch b.TermOp {
		case code.Bad:
			stack = append(stack, b.Next)
		case code.Jmp:
			stack = append(stack, b.Target)
		case code.Jm, code.Jnm:
			stack = append(stack, b.Target, b.Next)
		}
	}
	out := make([]*code.BasicBlock, 0, len(reachable))
	for _, b := range blocks {
		if reachable[b.ID] {
			out = append(out, b)
		}
	}
	return out
}
