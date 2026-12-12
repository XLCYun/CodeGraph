package goanalyzer

import (
	"go/ast"
	"go/types"
)

// After a redeclaration go/types may keep the first object in the scope and
// bind uses to it for error recovery. Inspect all compiled files before file
// selection, and suppress only the affected identities, including in importers.
func (g *graph) recordConflicts(pkg *types.Package, files []*ast.File, info *types.Info) {
	checkName := func(id *ast.Ident) {
		if obj := pkg.Scope().Lookup(id.Name); obj != nil && obj.Pos() != id.Pos() {
			g.conflicts[obj] = true
		}
	}
	type member struct {
		owner *types.TypeName
		name  string
	}
	methods := make(map[member]*types.Func)
	for _, file := range files {
		for _, d := range file.Decls {
			switch decl := d.(type) {
			case *ast.GenDecl:
				for _, s := range decl.Specs {
					switch spec := s.(type) {
					case *ast.TypeSpec:
						checkName(spec.Name)
					case *ast.ValueSpec:
						for _, name := range spec.Names {
							checkName(name)
						}
					}
				}
			case *ast.FuncDecl:
				if decl.Recv == nil {
					checkName(decl.Name)
					continue
				}
				if info == nil || decl.Name.Name == "_" {
					continue
				}
				fn, ok := info.Defs[decl.Name].(*types.Func)
				if !ok || fn.Signature().Recv() == nil {
					continue
				}
				base, _ := receiverBase(fn.Signature().Recv().Type())
				if base == nil {
					continue
				}
				key := member{base.Obj(), fn.Name()}
				if prev := methods[key]; prev != nil {
					g.conflicts[prev], g.conflicts[fn] = true, true
				}
				methods[key] = fn
			}
		}
	}
}
