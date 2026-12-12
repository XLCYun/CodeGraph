package goanalyzer

import (
	"go/ast"
	"go/types"
)

// After a redeclaration go/types may keep the first object in the scope and
// bind uses to it for error recovery. Inspect all compiled files before file
// selection, and suppress only the affected identities, including in importers.
func (g *graph) recordConflicts(pkg *types.Package, files []*ast.File, info *types.Info) {
	checkScope := func(scope *types.Scope, id *ast.Ident) {
		if obj := scope.Lookup(id.Name); obj != nil && obj.Pos() != id.Pos() {
			g.conflicts[origin(obj)] = true
		}
	}
	checkName := func(id *ast.Ident) {
		scope := pkg.Scope().Innermost(id.Pos())
		if scope == nil || scope.Parent() == pkg.Scope() { // File declarations belong to the package.
			scope = pkg.Scope()
		}
		checkScope(scope, id)
	}
	checkParameters := func(fields *ast.FieldList) {
		if fields == nil {
			return
		}
		for _, field := range fields.List {
			for _, id := range field.Names {
				checkName(id)
			}
		}
	}
	type member struct {
		owner *types.TypeName
		name  string
	}
	methods := make(map[member]*types.Func)
	checkMethod := func(name *ast.Ident) {
		if info == nil || name.Name == "_" {
			return
		}
		fn, ok := info.Defs[name].(*types.Func)
		if !ok || fn.Signature().Recv() == nil {
			return
		}
		base, _ := receiverBase(fn.Signature().Recv().Type())
		if base == nil {
			return
		}
		key := member{base.Obj(), fn.Name()}
		if prev := methods[key]; prev != nil {
			g.conflicts[prev], g.conflicts[fn] = true, true
		}
		methods[key] = fn
		if st, ok := base.Underlying().(*types.Struct); ok {
			for i := 0; i < st.NumFields(); i++ {
				if field := st.Field(i); field.Name() == fn.Name() {
					g.conflicts[field.Origin()], g.conflicts[fn] = true, true
				}
			}
		}
	}
	for _, file := range files {
		ast.Inspect(file, func(n ast.Node) bool {
			switch decl := n.(type) {
			case *ast.TypeSpec:
				checkName(decl.Name)
			case *ast.ValueSpec:
				for _, name := range decl.Names {
					checkName(name)
				}
			case *ast.StructType:
				g.checkFields(info, decl.Fields, true)
			case *ast.InterfaceType:
				g.checkFields(info, decl.Methods, false)
			case *ast.FuncType:
				checkParameters(decl.TypeParams)
				checkParameters(decl.Params)
				checkParameters(decl.Results)
			case *ast.FuncDecl:
				if decl.Recv == nil {
					checkScope(pkg.Scope(), decl.Name)
				} else {
					checkMethod(decl.Name)
				}
			}
			return true
		})
	}
}

// Defs may omit a rejected field. Its spelling still invalidates the
// matching declaration in the same field list, never in a different type.
func (g *graph) checkFields(info *types.Info, fields *ast.FieldList, isStruct bool) {
	if info == nil || fields == nil {
		return
	}
	seen := map[string]types.Object{}
	check := func(id *ast.Ident) {
		if id == nil || id.Name == "_" {
			return
		}
		obj := origin(info.Defs[id])
		if prev, duplicate := seen[id.Name]; duplicate {
			if prev != nil {
				g.conflicts[prev] = true
			}
			if obj != nil {
				g.conflicts[obj] = true
			}
		}
		seen[id.Name] = obj
	}
	for _, field := range fields.List {
		for _, name := range field.Names {
			check(name)
		}
		if isStruct && len(field.Names) == 0 {
			t := field.Type
			if ptr, ok := t.(*ast.StarExpr); ok {
				t = ptr.X
			}
			switch v := t.(type) {
			case *ast.IndexExpr:
				t = v.X
			case *ast.IndexListExpr:
				t = v.X
			}
			check(ident(t))
		}
	}
}
