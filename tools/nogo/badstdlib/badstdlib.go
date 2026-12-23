// Copyright 2026 Google Inc. All Rights Reserved.
// This file is available under the Apache license.

// Package badstdlib defines an analysis.Analyzer that flags unwanted standard
// library symbols (such as path.Join on OS file paths).
package badstdlib

import (
	"go/ast"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/passes/inspect"
	"golang.org/x/tools/go/ast/inspector"
)

// Analyzer reports references to disallowed standard library symbols.
var Analyzer = &analysis.Analyzer{
	Name:     "badstdlib",
	Doc:      "reports unwanted standard library usage (e.g. path.Join instead of filepath.Join)",
	Requires: []*analysis.Analyzer{inspect.Analyzer},
	Run:      run,
}

type rule struct {
	replacement string
	reason      string
}

var forbidden = map[string]rule{
	"path.Join": {
		replacement: "filepath.Join",
		reason:      "use path/filepath for OS file paths",
	},
}

func run(pass *analysis.Pass) (any, error) {
	insp := pass.ResultOf[inspect.Analyzer].(*inspector.Inspector)
	nodeFilter := []ast.Node{
		(*ast.Ident)(nil),
	}

	insp.Preorder(nodeFilter, func(n ast.Node) {
		ident := n.(*ast.Ident)
		obj := pass.TypesInfo.Uses[ident]
		if obj == nil || obj.Pkg() == nil {
			return
		}
		// Only match package-level symbols, not methods or struct fields.
		if obj.Parent() != obj.Pkg().Scope() {
			return
		}
		key := obj.Pkg().Path() + "." + obj.Name()
		r, ok := forbidden[key]
		if !ok {
			return
		}
		pass.Reportf(ident.Pos(), "avoid %s: use %s (%s)", key, r.replacement, r.reason)
	})

	return nil, nil
}
