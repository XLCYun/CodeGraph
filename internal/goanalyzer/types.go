package goanalyzer

import "go/types"

func (f *source) typeID(t types.Type) string {
	switch v := t.(type) {
	case *types.Pointer:
		return f.constructedID(v, "pointer_type", "go.element_type", f.typeID(types.Unalias(v.Elem())))
	case *types.Named:
		id := f.target(v.Obj())
		if v.TypeArgs().Len() == 0 {
			return id
		}
		return f.constructedID(v, "instantiated_type", "go.instantiates", id)
	case *types.Alias:
		if v.TypeArgs().Len() == 0 {
			return f.target(v.Obj())
		}
	case *types.TypeParam:
		return f.target(v.Obj())
	case *types.Basic:
		if v.Kind() != types.Invalid {
			return f.target(types.Universe.Lookup(v.Name()))
		}
	}
	return ""
}

// typeutil.Map uses types.Identical. Display strings may be the same in
// distinct packages and never participate in identity.
func (f *source) constructedID(t types.Type, kind, semantic, target string) string {
	if target == "" {
		return ""
	}
	if id, ok := f.constructed.At(t).(string); ok {
		return id
	}
	id := f.add("type", kind, "", "", "implicit")
	f.Objects[id].Signature = types.TypeString(t, func(*types.Package) string { return "" })
	f.constructed.Set(t, id)
	f.fact(id, target, semantic)
	return id
}

// Limit candidate pairs to actual uses of concrete values as interfaces.
// In particular, never substitute the named element of a pointer.
func (f *source) implements(actual, want types.Type) {
	if actual == nil || want == nil {
		return
	}
	v := types.Unalias(actual)
	base := v
	if p, ok := v.(*types.Pointer); ok {
		base = types.Unalias(p.Elem())
	}
	if named, ok := base.(*types.Named); !ok || f.conflicts[named.Obj()] || named.TypeParams().Len() != named.TypeArgs().Len() || types.IsInterface(named) {
		return
	}
	t, ok := types.Unalias(want).(*types.Named)
	if !ok || f.conflicts[t.Obj()] || t.TypeParams().Len() != t.TypeArgs().Len() {
		return
	}
	iface, ok := t.Underlying().(*types.Interface)
	if !ok || !iface.IsMethodSet() || !types.Implements(v, iface) {
		return
	}
	// go/types can treat two invalid parameter types as identical while
	// recovering from source errors. Verify the signatures before publishing
	// any part of this implementation, including the type-level edge.
	if !resolved(v) || !resolved(t) {
		return
	}
	methods := types.NewMethodSet(v)
	type match struct{ method, requirement types.Object }
	var matches []match
	// Flattening loses duplicate embedded declarations and may omit
	// unavailable requirements. Check every origin before committing edges.
	status := f.checkRequirements(iface, func(m *types.Func) bool {
		sel := methods.Lookup(m.Pkg(), m.Name())
		if sel == nil || !f.checkSelection(sel).valid() || f.conflicts[m.Origin()] ||
			!types.Identical(sel.Obj().Type(), m.Type()) || !resolved(m.Type()) || !resolved(sel.Obj().Type()) {
			return false
		}
		matches = append(matches, match{sel.Obj(), m})
		return true
	})
	if !status.valid() {
		if f.selection != nil {
			f.missingContext[f.currentPackage] = true
		}
		return
	}
	f.fact(f.typeID(v), f.typeID(t), "code.implements")
	for _, pair := range matches {
		// An embedded interface can promote the requirement itself.
		if origin(pair.method) == origin(pair.requirement) {
			continue
		}
		f.fact(f.target(pair.method), f.target(pair.requirement), "code.implements")
	}
}

type bindingStatus struct {
	conflict   bool
	incomplete bool
}

func (s bindingStatus) valid() bool {
	return !s.conflict && !s.incomplete
}

// Visit original declarations, including requirements lost to flattening.
// Missing context and conflicts may coexist, independent of source order.
func (g *graph) checkRequirements(iface *types.Interface, visit func(*types.Func) bool) bindingStatus {
	var status bindingStatus
	visited := map[*types.Interface]bool{}
	var walk func(*types.Interface)
	walk = func(part *types.Interface) {
		if visited[part] {
			return
		}
		visited[part] = true
		for i := 0; i < part.NumExplicitMethods(); i++ {
			if !visit(part.ExplicitMethod(i)) {
				status.conflict = true
			}
		}
		for i := 0; i < part.NumEmbeddeds(); i++ {
			elem := part.EmbeddedType(i)
			if named, ok := types.Unalias(elem).(*types.Named); ok && g.conflicts[named.Obj()] {
				status.conflict = true
			}
			if !validType(elem, true) {
				status.incomplete = true
			}
			if nested, ok := elem.Underlying().(*types.Interface); ok {
				walk(nested)
			}
		}
	}
	walk(iface)
	return status
}

// Follow type components, stopping at a named type's nominal identity.
// Signature receivers are excluded: instantiated methods keep declaration
// receivers while their parameter and result types are substituted.
func resolved(t types.Type) bool {
	return validType(t, false)
}

// A type parameter can be valid in a signature even though it does not
// identify a concrete instantiation for an implementation edge.
func validType(t types.Type, allowTypeParams bool) bool {
	if t == nil {
		return false
	}
	switch x := types.Unalias(t).(type) {
	case *types.Basic:
		return x.Kind() != types.Invalid
	case *types.TypeParam:
		return allowTypeParams
	case *types.Named:
		if x.Underlying() == types.Typ[types.Invalid] || x.TypeParams().Len() != x.TypeArgs().Len() {
			return false
		}
		for i := 0; i < x.TypeArgs().Len(); i++ {
			if !validType(x.TypeArgs().At(i), allowTypeParams) {
				return false
			}
		}
	case *types.Signature:
		return validType(x.Params(), allowTypeParams) && validType(x.Results(), allowTypeParams)
	case *types.Tuple:
		for i := 0; i < x.Len(); i++ {
			if !validType(x.At(i).Type(), allowTypeParams) {
				return false
			}
		}
	case *types.Map:
		return validType(x.Key(), allowTypeParams) && validType(x.Elem(), allowTypeParams)
	case *types.Struct:
		for i := 0; i < x.NumFields(); i++ {
			if !validType(x.Field(i).Type(), allowTypeParams) {
				return false
			}
		}
	case *types.Interface:
		for i := 0; i < x.NumMethods(); i++ {
			if !validType(x.Method(i).Type(), allowTypeParams) {
				return false
			}
		}
	case interface{ Elem() types.Type }:
		return validType(x.Elem(), allowTypeParams)
	}
	return true
}
