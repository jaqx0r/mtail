// Copyright 2018 Google Inc. All Rights Reserved.
// This file is available under the Apache license.

/*
Command mfmt formats mtail programs.
*/
package main

import (
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"

	"github.com/jaqx0r/mtail/internal/runtime/compiler/checker"
	"github.com/jaqx0r/mtail/internal/runtime/compiler/parser"
)

var (
	prog  = flag.String("prog", "", "Name of the mtail program text to format.")
	write = flag.Bool("write", false, "Write results to original file.")
)

func main() {
	flag.Parse()

	if *prog == "" {
		slog.Error("No -prog given")
		os.Exit(1)
	}

	f, err := os.OpenFile(*prog, os.O_RDWR, 0)
	if err != nil {
		slog.Error("failed to open program", "err", err)
		os.Exit(1)
	}
	ast, err := parser.Parse(*prog, f)
	if err != nil {
		slog.Error("failed to parse program", "err", err)
		os.Exit(1)
	}
	ast, err = checker.Check(ast, 0, 0)
	if err != nil {
		slog.Error("failed to check program", "err", err)
		os.Exit(1)
	}
	up := parser.Unparser{}
	out := up.Unparse(ast)
	if *write {
		if err := f.Truncate(0); err != nil {
			slog.Error("failed to truncate program", "err", err)
			os.Exit(1)
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			slog.Error("failed to seek program", "err", err)
			os.Exit(1)
		}
		if _, err := f.WriteString(out); err != nil {
			slog.Error("failed to write program", "err", err)
			os.Exit(1)
		}
	} else {
		fmt.Print(out)
	}
}
