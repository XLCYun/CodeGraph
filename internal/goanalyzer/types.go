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
	visited := map[*types.Interface]bool{}
	var complete func(*types.Interface) bool
	complete = func(part *types.Interface) bool {
		if visited[part] {
			return true
		}
		visited[part] = true
		for i := 0; i < part.NumExplicitMethods(); i++ {
			m := part.ExplicitMethod(i)
			sel := methods.Lookup(m.Pkg(), m.Name())
			if sel == nil || f.conflicts[origin(sel.Obj())] || f.conflicts[m.Origin()] || !resolved(m.Type()) || !resolved(sel.Obj().Type()) {
				return false
			}
			matches = append(matches, match{sel.Obj(), m})
		}
		for i := 0; i < part.NumEmbeddeds(); i++ {
			elem := part.EmbeddedType(i)
			nested, ok := elem.Underlying().(*types.Interface)
			if !ok || !resolved(elem) || !complete(nested) {
				return false
			}
		}
		return true
	}
	if !complete(iface) {
		return
	}
	f.fact(f.typeID(v), f.typeID(t), "code.implements")
	for _, pair := range matches {
		f.fact(f.target(pair.method), f.target(pair.requirement), "code.implements")
	}
}

// Follow type components, stopping at a named type's nominal identity.
// Signature receivers are excluded: instantiated methods keep declaration
// receivers while their parameter and result types are substituted.
func resolved(t types.Type) bool {
	if t == nil {
		return false
	}
	switch x := types.Unalias(t).(type) {
	case *types.Basic:
		return x.Kind() != types.Invalid
	case *types.TypeParam:
		return false
	case *types.Named:
		if x.Underlying() == types.Typ[types.Invalid] || x.TypeParams().Len() != x.TypeArgs().Len() {
			return false
		}
		for i := 0; i < x.TypeArgs().Len(); i++ {
			if !resolved(x.TypeArgs().At(i)) {
				return false
			}
		}
	case *types.Signature:
		return resolved(x.Params()) && resolved(x.Results())
	case *types.Tuple:
		for i := 0; i < x.Len(); i++ {
			if !resolved(x.At(i).Type()) {
				return false
			}
		}
	case *types.Map:
		return resolved(x.Key()) && resolved(x.Elem())
	case *types.Struct:
		for i := 0; i < x.NumFields(); i++ {
			if !resolved(x.Field(i).Type()) {
				return false
			}
		}
	case *types.Interface:
		for i := 0; i < x.NumMethods(); i++ {
			if !resolved(x.Method(i).Type()) {
				return false
			}
		}
	case interface{ Elem() types.Type }:
		return resolved(x.Elem())
	}
	return true
}
