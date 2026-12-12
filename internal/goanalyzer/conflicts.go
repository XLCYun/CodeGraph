package goanalyzer

import (
	"go/ast"
	"go/token"
	"go/types"
)

type member struct {
	owner *types.TypeName
	name  string
}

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
					// A defined type shares fields with its underlying
					// struct, but has its own method namespace.
					g.fieldConflicts[key], g.conflicts[fn] = true, true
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

// Go can infer a type from a declaration it picked during error recovery.
// Only packages using a conflicted name need a second check. Hide those
// uses and ask go/types which inferences survive, including generic calls,
// range variables, tuples and package initializers in other files. Keep
// all identities and source diagnostics from the original check.
func (g *graph) checkInferences(path string, cfg types.Config, fset *token.FileSet, files []*ast.File, info *types.Info) {
	clear(g.uncertainExpr)
	if info == nil || info.Uses == nil {
		return
	}
	hidden := make(map[*ast.Ident]string)
	for id, obj := range info.Uses {
		if g.conflicts[origin(obj)] || g.uncertainTypes[origin(obj)] {
			hidden[id] = id.Name
		}
	}
	for expr, sel := range info.Selections {
		if g.checkSelection(sel).conflict {
			hidden[expr.Sel] = expr.Sel.Name
		}
	}
	if len(hidden) == 0 {
		return
	}

	// This AST is private to the checker. An unspellable identifier cannot
	// bind to a real object. Restore the original tokens before projection.
	defer func() {
		for id, name := range hidden {
			id.Name = name
		}
	}()
	for id := range hidden {
		id.Name = "?"
		g.uncertainExpr[id] = true
	}
	proof := &types.Info{
		Types: map[ast.Expr]types.TypeAndValue{}, Defs: map[*ast.Ident]types.Object{},
		Uses: map[*ast.Ident]types.Object{},
	}
	cfg.Error = func(error) {}
	_, _ = cfg.Check(path, fset, files, proof)
	lostType := func(before, after types.Type) bool {
		return !validType(after, true) && validType(before, true)
	}
	for name, obj := range info.Defs {
		if obj == nil {
			continue
		}
		if other := proof.Defs[name]; other == nil || lostType(obj.Type(), other.Type()) {
			g.uncertainTypes[obj] = true
		}
	}
	for expr, value := range info.Types {
		if lostType(value.Type, proof.TypeOf(expr)) {
			g.uncertainExpr[expr] = true
		}
	}
	for id, obj := range info.Uses {
		if other := proof.Uses[id]; other == nil || g.uncertainTypes[origin(obj)] {
			g.uncertainExpr[id] = true
		}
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

// selectionOwner follows the exact promotion path returned by go/types.
// A field or method may be unique even when its receiver is not.
func (g *graph) selectionOwner(sel *types.Selection) (types.Type, bool) {
	recv := sel.Recv()
	for i, index := range sel.Index() {
		base, _ := receiverBase(recv)
		if base != nil && g.conflicts[base.Obj()] {
			return nil, true
		}
		if i == len(sel.Index())-1 {
			return recv, base != nil && g.fieldConflicts[member{base.Obj(), sel.Obj().Name()}]
		}
		if ptr, ok := recv.Underlying().(*types.Pointer); ok {
			recv = ptr.Elem()
		}
		st, ok := recv.Underlying().(*types.Struct)
		if !ok || index >= st.NumFields() || g.conflicts[st.Field(index).Origin()] {
			return nil, true
		}
		recv = st.Field(index).Type()
	}
	return recv, false
}

// Use the same proof for calls, field accesses and promoted implementations.
func (g *graph) checkSelection(sel *types.Selection) bindingStatus {
	recv, conflict := g.selectionOwner(sel)
	if conflict || g.conflicts[origin(sel.Obj())] {
		return bindingStatus{conflict: true}
	}
	iface, ok := recv.Underlying().(*types.Interface)
	if !ok || iface.NumEmbeddeds() == 0 {
		return bindingStatus{}
	}
	selected := sel.Obj()
	return g.checkRequirements(iface, func(m *types.Func) bool {
		return m.Id() != selected.Id() || !g.conflicts[m.Origin()] && types.Identical(m.Type(), selected.Type())
	})
}
