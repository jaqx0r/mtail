//go:build tools

package tools

import (
	_ "github.com/charithe/durationcheck"
	_ "github.com/gostaticanalysis/nilerr"
	_ "github.com/moricho/tparallel"
	_ "github.com/sanposhiho/wastedassign/v2"
	_ "github.com/sivchari/tenv"
	_ "github.com/sonatard/noctx"
	_ "github.com/timakin/bodyclose/passes/bodyclose"
	_ "golang.org/x/tools/cmd/goyacc"
)
