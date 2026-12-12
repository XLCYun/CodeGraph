package goanalyzer

import (
	"go/ast"
	"go/token"
	"go/types"

	"github.com/XLCYun/CodeGraph/internal/contract"
)

func (g *graph) fact(from, to, semantic string) {
	key := [3]string{from, to, semantic}
	if from == "" || to == "" || g.facts[key] {
		return
	}
	g.facts[key] = true
	g.Relations = append(g.Relations, contract.Relation{SourceID: from, TargetID: to,
		Kind: "structural", Semantic: semantic})
}

func (f *source) reference(owner, target, semantic string, at ast.Node) {
	if owner == "" || target == "" {
		return
	}
	f.Relations = append(f.Relations, contract.Relation{SourceID: owner, TargetID: target,
		Kind: "reference", Semantic: semantic, Site: f.site(at)})
}

func (f *source) issue(owner, kind, reason string, at ast.Node) {
	f.reported[f.file.PositionFor(at.Pos(), true).String()] = true
	msg := "无法绑定此处的静态目标。"
	if reason == "ambiguous" {
		msg = "此处有多处声明冲突，无法唯一绑定目标。"
	}
	if reason == "dynamic" {
		msg = "函数值的运行时目标不确定。"
	}
	if reason == "missing_context" {
		f.missingContext[f.currentPackage] = true
		msg = "无法加载此处引用的依赖。"
	}
	f.Issues = append(f.Issues, contract.Issue{SourceID: owner, Kind: kind,
		Reason: reason, Site: f.site(at), Message: msg})
}

func ident(expr ast.Expr) *ast.Ident {
	switch x := ast.Unparen(expr).(type) {
	case *ast.Ident:
		return x
	case *ast.SelectorExpr:
		return x.Sel
	}
	return nil
}

func (f *source) declaredValue(id *ast.Ident) types.Object {
	obj := f.info.Defs[id]
	switch obj.(type) {
	case *types.Var, *types.Const:
		if f.ids[obj] != "" {
			return obj
		}
	}
	return nil
}

// A named component of *T or []T does not describe the whole value.
func (f *source) explicit(names []*ast.Ident, t ast.Expr) {
	if t == nil {
		return
	}
	name := ident(t)
	for _, n := range names {
		v := f.declaredValue(n)
		if v == nil {
			continue
		}
		f.skip[n] = true
		if name == nil {
			// Only the element has a name here. Preserve that source reference
			// separately from the identity of the whole constructed type.
			f.fact(f.ids[v], f.typeID(v.Type()), "code.has_type")
		} else {
			if obj, ok := f.info.Uses[name].(*types.TypeName); ok && !f.conflicts[obj] && types.Identical(obj.Type(), v.Type()) {
				f.reference(f.ids[v], f.target(obj), "code.has_type", name)
				f.skip[name] = true
			}
		}
	}
}

func (f *source) bindings() {
	results := map[string]*types.Tuple{}
	f.walk(func(n ast.Node, owner string) {
		switch x := n.(type) {
		case *ast.FuncDecl:
			if fn, ok := f.info.Defs[x.Name].(*types.Func); ok {
				results[owner] = fn.Signature().Results()
			}
		case *ast.FuncLit:
			if sig, ok := f.info.TypeOf(x).(*types.Signature); ok {
				results[owner] = sig.Results()
			}
		case *ast.ReturnStmt:
			want := results[owner]
			f.matchValues(x.Results, want.Len(), nil, func(i int) types.Type { return want.At(i).Type() })
		case *ast.ImportSpec:
			obj := f.info.Implicits[x]
			if x.Name != nil {
				obj = f.info.Defs[x.Name]
			}
			dep, ok := obj.(*types.PkgName)
			if !ok || dep.Imported() == nil || !dep.Imported().Complete() {
				f.issue(f.pkg, "reference", "missing_context", x.Path)
				return
			}
			f.reference(f.pkg, f.packageID(dep.Imported()), "code.imports", x.Path)
		case *ast.Field:
			f.explicit(x.Names, x.Type)
		case *ast.ValueSpec:
			f.explicit(x.Names, x.Type)
			if x.Type != nil {
				want := f.info.TypeOf(x.Type)
				f.matchValues(x.Values, len(x.Names), nil, func(int) types.Type { return want })
			}
		case *ast.IncDecStmt:
			f.write(owner, x.X, true)
		case *ast.RangeStmt:
			if x.Tok == token.ASSIGN {
				f.write(owner, x.Key, false)
				if x.Value != nil {
					f.write(owner, x.Value, false)
				}
			}
		case *ast.KeyValueExpr:
			// Only a field name in a struct literal is a write. A map
			// key (including a field selector) is an ordinary expression.
			if key, ok := x.Key.(*ast.Ident); ok {
				if field, ok := f.info.Uses[key].(*types.Var); ok && field.IsField() {
					f.write(owner, key, false)
				}
			}
		case *ast.AssignStmt:
			for _, lhs := range x.Lhs {
				f.write(owner, lhs, x.Tok != token.ASSIGN && x.Tok != token.DEFINE)
			}
			if x.Tok == token.ASSIGN || x.Tok == token.DEFINE {
				f.matchValues(x.Rhs, len(x.Lhs), nil, func(i int) types.Type {
					lhs := x.Lhs[i]
					if x.Tok == token.DEFINE {
						// Only reused variables have a pre-existing target type.
						id, ok := lhs.(*ast.Ident)
						if !ok || f.info.Uses[id] == nil {
							return nil
						}
					}
					return f.info.TypeOf(lhs)
				})
			}
		case *ast.CallExpr:
			f.call(owner, x)
		case *ast.SelectorExpr:
			if !f.skip[x.Sel] {
				if reason := f.selectorIssue(x); reason != "" {
					f.skip[x.Sel] = true
					f.issue(owner, "reference", reason, x.Sel)
				}
			}
		case *ast.Ident:
			if f.skip[x] {
				return
			}
			if v := f.declaredValue(x); v != nil {
				f.fact(f.ids[v], f.typeID(v.Type()), "code.has_type")
			}
			obj := f.info.Uses[x]
			if f.conflicts[origin(obj)] {
				f.issue(owner, "reference", "ambiguous", x)
				return
			}
			if obj == nil {
				if _, decl := f.info.Defs[x]; !decl && x.Name != "_" && f.typeErrors[x.Pos()] {
					f.issue(owner, "reference", "unresolved", x)
				}
				return
			}
			f.checkContext(obj)
			sem := ""
			switch obj.(type) {
			case *types.TypeName:
				sem = "code.type_use"
			case *types.Var, *types.Const:
				sem = "code.reads"
			}
			f.reference(owner, f.target(obj), sem, x)
		}
	})
}

// Errors in unselected bodies are out of scope. Invalid signatures used
// by this file, however, can leave the caller without a result type.
func (f *source) checkContext(obj types.Object) {
	if f.selection == nil || obj == nil || !f.selection.isContext(obj) {
		return
	}
	switch obj.(type) {
	case *types.Func, *types.Var, *types.Const:
		if !validType(obj.Type(), true) {
			f.missingContext[f.currentPackage] = true
		}
	}
}

// Check the actual receiver, not the declaration selected during error
// recovery. A conflicting embedding in M must not invalidate A.Save in A.
func (f *source) selectorIssue(sel *ast.SelectorExpr) string {
	if f.info.Uses[sel.Sel] == nil {
		if pkg, ok := f.info.Uses[ident(sel.X)].(*types.PkgName); ok && (pkg.Imported() == nil || !pkg.Imported().Complete()) {
			return "missing_context"
		}
		if x := f.info.Types[sel.X]; x.Type != nil {
			if obj, index, _ := types.LookupFieldOrMethod(x.Type, x.Addressable(), f.currentPackage, sel.Sel.Name); obj == nil && index != nil {
				return "ambiguous"
			}
		}
		return ""
	}
	selection := f.info.Selections[sel]
	if selection == nil || selection.Kind() == types.FieldVal {
		return ""
	}
	recv := selection.Recv()
	path := selection.Index()
	for _, index := range path[:len(path)-1] {
		if ptr, ok := recv.Underlying().(*types.Pointer); ok {
			recv = ptr.Elem()
		}
		st, ok := recv.Underlying().(*types.Struct)
		if !ok || index >= st.NumFields() {
			return ""
		}
		recv = st.Field(index).Type()
	}
	iface, ok := recv.Underlying().(*types.Interface)
	if !ok || iface.NumEmbeddeds() == 0 {
		return ""
	}
	selected := selection.Obj()
	reason := ""
	walkRequirements(iface, func(m *types.Func) bool {
		if m.Id() == selected.Id() && (f.conflicts[m.Origin()] || !types.Identical(m.Type(), selected.Type())) {
			reason = "ambiguous"
			return false
		}
		return true
	})
	return reason
}

// The ordinary identifier visit records the read half of +=, ++, etc.
func (f *source) write(owner string, expr ast.Expr, readAlso bool) {
	name := ident(expr)
	if name == nil {
		return
	}
	if v, ok := f.info.Uses[name].(*types.Var); ok && !f.conflicts[v.Origin()] {
		f.reference(owner, f.target(v), "code.writes", name)
		if !readAlso {
			f.skip[name] = true
		}
	}
}

// Anchor a dynamic invocation at the named function value or collection.
// Calling an unnamed result (factory()()) has only the outer call operator.
func dynamicSite(c *ast.CallExpr) ast.Node {
	expr := c.Fun
	for {
		switch x := ast.Unparen(expr).(type) {
		case *ast.IndexExpr:
			expr = x.X
		case *ast.StarExpr:
			expr = x.X
		default:
			if name := ident(expr); name != nil {
				return name
			}
			return &ast.Ident{NamePos: c.Lparen, Name: "("}
		}
	}
}

func (f *source) arguments(c *ast.CallExpr, sig *types.Signature) {
	params := sig.Params()
	fixed := params.Len()
	var rest types.Type
	if c.Ellipsis.IsValid() {
		if !sig.Variadic() {
			return
		}
	} else if sig.Variadic() {
		// Without an explicit slice expansion the remaining arguments
		// match the element type, including values from a single tuple.
		fixed--
		slice, ok := params.At(fixed).Type().Underlying().(*types.Slice)
		if !ok {
			return
		}
		rest = slice.Elem()
	}
	f.matchValues(c.Args, fixed, rest, func(i int) types.Type { return params.At(i).Type() })
}

// matchValues uses the tuple recorded by go/types for a multi-result call
// or a comma-ok assignment. A tuple may only appear as the sole expression.
func (f *source) matchValues(exprs []ast.Expr, fixed int, rest types.Type, target func(int) types.Type) {
	count := len(exprs)
	var tuple *types.Tuple
	for _, expr := range exprs {
		if multi, ok := f.info.TypeOf(expr).(*types.Tuple); ok {
			if len(exprs) != 1 {
				return
			}
			tuple = multi
			count = tuple.Len()
		}
	}
	if count < fixed || count > fixed && rest == nil {
		return
	}
	for i := 0; i < count; i++ {
		want := rest
		if i < fixed {
			want = target(i)
		}
		if tuple != nil {
			f.implements(tuple.At(i).Type(), want)
		} else {
			f.implements(f.info.TypeOf(exprs[i]), want)
		}
	}
}

func (f *source) call(owner string, c *ast.CallExpr) {
	fun := ast.Unparen(c.Fun)
	// Only unwrap an actual type instantiation, never an indexed function value.
	switch x := fun.(type) {
	case *ast.IndexExpr:
		if _, ok := f.info.Instances[ident(x.X)]; ok {
			fun = ast.Unparen(x.X)
		}
	case *ast.IndexListExpr:
		if _, ok := f.info.Instances[ident(x.X)]; ok {
			fun = ast.Unparen(x.X)
		}
	}
	name := ident(fun)
	if sel, ok := fun.(*ast.SelectorExpr); ok {
		if reason := f.selectorIssue(sel); reason != "" {
			f.skip[name] = true
			f.issue(owner, "call", reason, name)
			return
		}
	}
	if name != nil && f.conflicts[origin(f.info.Uses[name])] {
		if !f.info.Types[c.Fun].IsType() {
			f.skip[name] = true
			f.issue(owner, "call", "ambiguous", name)
		}
		return
	}
	if f.info.Types[c.Fun].IsType() {
		if len(c.Args) == 1 {
			f.implements(f.info.TypeOf(c.Args[0]), f.info.TypeOf(c.Fun))
		}
		return // A type conversion has no call target.
	}
	reason := "unresolved"
	if t := f.info.TypeOf(c.Fun); t != nil {
		if sig, ok := t.Underlying().(*types.Signature); ok {
			reason = "dynamic"
			f.arguments(c, sig)
		} else if _, ok := types.Unalias(t).(*types.TypeParam); ok && f.info.TypeOf(c) != nil {
			reason = "dynamic"
		}
	}
	target, recv := "", ""
	var at ast.Node = fun
	if lit, ok := fun.(*ast.FuncLit); ok {
		target = f.owners[lit]
		at = dynamicSite(c)
	} else if name != nil {
		at = name
		obj := f.info.Uses[name]
		switch obj.(type) {
		case *types.Func, *types.Builtin:
			f.checkContext(obj)
			target = f.target(obj)
			f.skip[name] = true
		case *types.Var:
			f.issue(owner, "call", reason, name)
			return
		}
		if sel, ok := fun.(*ast.SelectorExpr); ok {
			if selection := f.info.Selections[sel]; selection != nil && selection.Kind() == types.MethodVal {
				if v, ok := f.info.Uses[ident(sel.X)].(*types.Var); ok {
					recv = f.target(v)
				}
			}
		}
	} else {
		f.issue(owner, "call", reason, dynamicSite(c))
		return
	}
	if target == "" {
		f.skip[name] = true
		f.issue(owner, "call", "unresolved", at)
		return
	}
	f.Relations = append(f.Relations, contract.Relation{SourceID: owner, TargetID: target,
		Kind: "call", ReceiverID: recv, Site: f.site(at)})
}
