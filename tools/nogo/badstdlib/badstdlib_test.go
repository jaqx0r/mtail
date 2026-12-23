// Copyright 2026 Google Inc. All Rights Reserved.
// This file is available under the Apache license.

package badstdlib_test

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/jaqx0r/mtail/tools/nogo/badstdlib"
	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/passes/inspect"
)

type stubImporter struct {
	pkgs map[string]*types.Package
}

func (s *stubImporter) Import(path string) (*types.Package, error) {
	if pkg, ok := s.pkgs[path]; ok {
		return pkg, nil
	}
	return nil, fmt.Errorf("unknown package %q", path)
}

func newStubImporter() types.Importer {
	variadicStrToStr := types.NewSignatureType(
		nil, nil, nil,
		types.NewTuple(types.NewVar(token.NoPos, nil, "elem", types.NewSlice(types.Typ[types.String]))),
		types.NewTuple(types.NewVar(token.NoPos, nil, "", types.Typ[types.String])),
		true,
	)
	strToStr := types.NewSignatureType(
		nil, nil, nil,
		types.NewTuple(types.NewVar(token.NoPos, nil, "p", types.Typ[types.String])),
		types.NewTuple(types.NewVar(token.NoPos, nil, "", types.Typ[types.String])),
		false,
	)

	pathPkg := types.NewPackage("path", "path")
	pathPkg.Scope().Insert(types.NewFunc(token.NoPos, pathPkg, "Join", variadicStrToStr))
	pathPkg.Scope().Insert(types.NewFunc(token.NoPos, pathPkg, "Clean", strToStr))
	pathPkg.MarkComplete()

	filepathPkg := types.NewPackage("path/filepath", "filepath")
	filepathPkg.Scope().Insert(types.NewFunc(token.NoPos, filepathPkg, "Join", variadicStrToStr))
	filepathPkg.MarkComplete()

	return &stubImporter{
		pkgs: map[string]*types.Package{
			"path":          pathPkg,
			"path/filepath": filepathPkg,
		},
	}
}

func TestBadStdlib(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want []string
	}{
		{
			name: "direct path.Join call",
			src: `package a
import "path"
func f() string { return path.Join("a", "b") }`,
			want: []string{"avoid path.Join: use filepath.Join (use path/filepath for OS file paths)"},
		},
		{
			name: "path.Join function value",
			src: `package a
import "path"
func f() func(...string) string { return path.Join }`,
			want: []string{"avoid path.Join: use filepath.Join (use path/filepath for OS file paths)"},
		},
		{
			name: "aliased import",
			src: `package a
import p "path"
func f() string { return p.Join("a", "b") }`,
			want: []string{"avoid path.Join: use filepath.Join (use path/filepath for OS file paths)"},
		},
		{
			name: "dot import",
			src: `package a
import . "path"
func f() string { return Join("a", "b") }`,
			want: []string{"avoid path.Join: use filepath.Join (use path/filepath for OS file paths)"},
		},
		{
			name: "filepath.Join allowed",
			src: `package a
import "path/filepath"
func f() string { return filepath.Join("a", "b") }`,
			want: nil,
		},
		{
			name: "path.Clean allowed",
			src: `package a
import "path"
func f() string { return path.Clean("a//b") }`,
			want: nil,
		},
		{
			name: "local method named Join allowed",
			src: `package a
type S struct{}
func (S) Join() string { return "" }
func f(s S) string { return s.Join() }`,
			want: nil,
		},
	}

	imp := newStubImporter()
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, "test.go", tc.src, 0)
			if err != nil {
				t.Fatalf("parse error: %v", err)
			}
			files := []*ast.File{file}
			info := &types.Info{
				Uses: make(map[*ast.Ident]types.Object),
			}
			conf := types.Config{Importer: imp}
			pkg, err := conf.Check("example.com/a", fset, files, info)
			if err != nil {
				t.Fatalf("typecheck error: %v", err)
			}

			inspRes, err := inspect.Analyzer.Run(&analysis.Pass{
				Analyzer: inspect.Analyzer,
				Fset:     fset,
				Files:    files,
				Pkg:      pkg,
			})
			if err != nil {
				t.Fatalf("inspect analyzer error: %v", err)
			}

			var got []string
			pass := &analysis.Pass{
				Analyzer:  badstdlib.Analyzer,
				Fset:      fset,
				Files:     files,
				Pkg:       pkg,
				TypesInfo: info,
				ResultOf: map[*analysis.Analyzer]any{
					inspect.Analyzer: inspRes,
				},
				Report: func(d analysis.Diagnostic) {
					got = append(got, strings.TrimSpace(d.Message))
				},
			}
			if _, err := badstdlib.Analyzer.Run(pass); err != nil {
				t.Fatalf("badstdlib analyzer error: %v", err)
			}

			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("diagnostics mismatch (-want +got):\n%s", diff)
			}
		})
	}
}
