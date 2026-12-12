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
		msg = "此处有多个同名成员，无法确定调用目标。"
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

// A named component of *T or []T does not describe the whole value.
func (f *source) explicit(names []*ast.Ident, t ast.Expr) {
	if t == nil {
		return
	}
	name := ident(t)
	for _, n := range names {
		v, ok := f.info.Defs[n].(*types.Var)
		if !ok || f.ids[v] == "" {
			continue
		}
		f.skip[n] = true
		if name == nil {
			// Only the element has a name here. Preserve that source reference
			// separately from the identity of the whole constructed type.
			f.fact(f.ids[v], f.typeID(v.Type()), "code.has_type")
		} else {
			if obj, ok := f.info.Uses[name].(*types.TypeName); ok && types.Identical(obj.Type(), v.Type()) {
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
			if want.Len() == len(x.Results) {
				for i, value := range x.Results {
					f.implements(f.info.TypeOf(value), want.At(i).Type())
				}
			}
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
			if len(x.Names) == len(x.Values) {
				for _, v := range x.Values {
					f.implements(f.info.TypeOf(v), f.info.TypeOf(x.Type))
				}
			}
		case *ast.IncDecStmt:
			f.write(owner, x.X, true)
		case *ast.AssignStmt:
			for i, lhs := range x.Lhs {
				f.write(owner, lhs, x.Tok != token.ASSIGN && x.Tok != token.DEFINE)
				if x.Tok == token.ASSIGN && len(x.Lhs) == len(x.Rhs) {
					f.implements(f.info.TypeOf(x.Rhs[i]), f.info.TypeOf(lhs))
				}
			}
		case *ast.CallExpr:
			f.call(owner, x)
		case *ast.Ident:
			if f.skip[x] {
				return
			}
			if v, ok := f.info.Defs[x].(*types.Var); ok && f.ids[v] != "" {
				f.fact(f.ids[v], f.typeID(v.Type()), "code.has_type")
			}
			obj := f.info.Uses[x]
			if obj == nil {
				if _, decl := f.info.Defs[x]; !decl && x.Name != "_" && f.typeErrors[x.Pos()] {
					f.issue(owner, "reference", "unresolved", x)
				}
				return
			}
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

// The ordinary identifier visit records the read half of +=, ++, etc.
func (f *source) write(owner string, expr ast.Expr, readAlso bool) {
	name := ident(expr)
	if name == nil {
		return
	}
	if v, ok := f.info.Uses[name].(*types.Var); ok {
		f.reference(owner, f.target(v), "code.writes", name)
		if !readAlso {
			f.skip[name] = true
		}
	}
}

func (f *source) call(owner string, c *ast.CallExpr) {
	if f.info.Types[c.Fun].IsType() {
		if len(c.Args) == 1 {
			f.implements(f.info.TypeOf(c.Args[0]), f.info.TypeOf(c.Fun))
		}
		return // A type conversion has no call target.
	}
	if t := f.info.TypeOf(c.Fun); t != nil {
		if sig, ok := t.Underlying().(*types.Signature); ok {
			for i, arg := range c.Args {
				if i >= sig.Params().Len() {
					break
				}
				f.implements(f.info.TypeOf(arg), sig.Params().At(i).Type())
			}
		}
	}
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
	target, recv := "", ""
	var at ast.Node = fun
	if lit, ok := fun.(*ast.FuncLit); ok {
		target = f.owners[lit]
		at = &ast.Ident{NamePos: lit.Type.Func, Name: "func"}
	} else if name != nil {
		at = name
		obj := f.info.Uses[name]
		switch obj.(type) {
		case *types.Func, *types.Builtin:
			target = f.target(obj)
			f.skip[name] = true
		case *types.Var:
			f.issue(owner, "call", "dynamic", name)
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
		f.issue(owner, "call", "dynamic", fun)
		return
	}
	if target == "" {
		f.skip[name] = true
		reason := "unresolved"
		if sel, ok := fun.(*ast.SelectorExpr); ok {
			// LookupFieldOrMethod returns a non-nil index with a nil object
			// for colliding promoted names, without picking either method.
			if pkg, ok := f.info.Uses[ident(sel.X)].(*types.PkgName); ok && (pkg.Imported() == nil || !pkg.Imported().Complete()) {
				reason = "missing_context"
			} else if x := f.info.Types[sel.X]; x.Type != nil {
				if obj, index, _ := types.LookupFieldOrMethod(x.Type, x.Addressable(), f.currentPackage, name.Name); obj == nil && index != nil {
					reason = "ambiguous"
				}
			}
		}
		f.issue(owner, "call", reason, at)
		return
	}
	f.Relations = append(f.Relations, contract.Relation{SourceID: owner, TargetID: target,
		Kind: "call", ReceiverID: recv, Site: f.site(at)})
}
