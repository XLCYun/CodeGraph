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
func (g *graph) checkPackage(pkg *packages.Package, fset *token.FileSet, source bool) {
	focus := g.selection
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
		if err != nil && (!source || focus.includes(name)) {
			pkg.Errors = append(pkg.Errors, packages.Error{Kind: packages.ParseError, Msg: err.Error()})
		}
		if f != nil && f.Name != nil && f.Name.Name != "" && f.Name.Name == pkg.Name {
			if source && !focus.includes(name) {
				// Keep the sibling's signature in the package scope, but do
				// not type check its body or report errors inside it.
				ast.Inspect(f, func(n ast.Node) bool {
					switch fn := n.(type) {
					case *ast.FuncDecl:
						fn.Body = nil
						return false
					case *ast.FuncLit:
						fn.Body.List = nil
						return false
					}
					return true
				})
			}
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
			if file := fset.File(e.Pos); file != nil && !focus.includes(file.Name()) {
				return
			}
			pkg.TypeErrors = append(pkg.TypeErrors, e)
			pkg.Errors = append(pkg.Errors, packages.Error{Kind: packages.TypeError, Pos: fset.Position(e.Pos).String(), Msg: e.Msg})
		}
	}
	var info *types.Info
	if source || focus != nil && pkg.Module != nil && pkg.Module.Main {
		// An exported variable can get its type from another declaration
		// in an unselected package. Check those initializers too, without
		// retaining dependency syntax or checking dependency bodies.
		info = &types.Info{
			Types: map[ast.Expr]types.TypeAndValue{}, Defs: map[*ast.Ident]types.Object{},
			Uses: map[*ast.Ident]types.Object{}, Selections: map[*ast.SelectorExpr]*types.Selection{},
		}
	}
	if source {
		pkg.Syntax, pkg.Fset, pkg.TypesInfo = files, fset, info
		info.Instances = map[*ast.Ident]types.Instance{}
		info.Implicits = map[ast.Node]types.Object{}
		info.FileVersions = map[*ast.File]string{}
	}
	var err error
	pkg.Types, err = cfg.Check(pkg.PkgPath, fset, files, info)
	if err != nil && pkg.Types != nil {
		g.recordConflicts(pkg.Types, files, info)
	}
	g.checkInferences(pkg.PkgPath, cfg, fset, files, info)
	if focus != nil {
		focus.index(pkg, files, info)
		if source {
			pkg.Syntax = nil
			for _, tree := range files {
				if focus.includes(fset.File(tree.Pos()).Name()) {
					pkg.Syntax = append(pkg.Syntax, tree)
				}
			}
		}
	}
	pkg.IllTyped = err != nil || len(pkg.Errors) > 0
}
