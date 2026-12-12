package goanalyzer

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"

	"golang.org/x/tools/go/packages"
)

// Imports are edges resolved by the Go driver (including vendor and replace).
// Never resolve a use by looking up a string in a global package-name table.
type imports map[string]*packages.Package

func (im imports) Import(path string) (*types.Package, error) {
	if path == "unsafe" {
		return types.Unsafe, nil
	}
	p := im[path]
	if p == nil || p.Types == nil || !p.Types.Complete() {
		return nil, fmt.Errorf("missing import %q", path)
	}
	return p.Types, nil
}

// Use the SDK's selected files, module version, and target sizes. Dependencies
// only need declarations. Keeping their typed package rather than their syntax
// lets one checker hand off canonical types to each subsequent importer.
func checkPackage(pkg *packages.Package, fset *token.FileSet, source bool) {
	if pkg.PkgPath == "unsafe" {
		pkg.Types = types.Unsafe
		return
	}
	if len(pkg.CompiledGoFiles) == 0 || pkg.Name == "" {
		return
	}
	files := make([]*ast.File, 0, len(pkg.CompiledGoFiles))
	for _, name := range pkg.CompiledGoFiles {
		f, err := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution|parser.AllErrors)
		if err != nil {
			pkg.Errors = append(pkg.Errors, packages.Error{Kind: packages.ParseError, Msg: err.Error()})
		}
		if f != nil && f.Name != nil && f.Name.Name != "" && f.Name.Name == pkg.Name {
			files = append(files, f)
		}
	}
	if len(files) == 0 {
		return
	}
	cfg := types.Config{Importer: imports(pkg.Imports), Sizes: pkg.TypesSizes, IgnoreFuncBodies: !source}
	if pkg.Module != nil && pkg.Module.GoVersion != "" {
		cfg.GoVersion = "go" + pkg.Module.GoVersion
	}
	cfg.Error = func(err error) {
		if !source {
			return
		}
		if e, ok := err.(types.Error); ok {
			pkg.TypeErrors = append(pkg.TypeErrors, e)
			pkg.Errors = append(pkg.Errors, packages.Error{Kind: packages.TypeError, Pos: fset.Position(e.Pos).String(), Msg: e.Msg})
		}
	}
	if source {
		pkg.Syntax, pkg.Fset = files, fset
		pkg.TypesInfo = &types.Info{
			Types: map[ast.Expr]types.TypeAndValue{}, Defs: map[*ast.Ident]types.Object{},
			Uses: map[*ast.Ident]types.Object{}, Instances: map[*ast.Ident]types.Instance{},
			Selections: map[*ast.SelectorExpr]*types.Selection{}, Implicits: map[ast.Node]types.Object{},
			FileVersions: map[*ast.File]string{},
		}
	}
	var err error
	pkg.Types, err = cfg.Check(pkg.PkgPath, fset, files, pkg.TypesInfo)
	pkg.IllTyped = err != nil || len(pkg.Errors) > 0
}
