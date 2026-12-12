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
	if named, ok := base.(*types.Named); !ok || named.TypeParams().Len() != named.TypeArgs().Len() || types.IsInterface(named) {
		return
	}
	t, ok := types.Unalias(want).(*types.Named)
	if !ok || t.TypeParams().Len() != t.TypeArgs().Len() {
		return
	}
	iface, ok := t.Underlying().(*types.Interface)
	if !ok || !iface.IsMethodSet() || !types.Implements(v, iface) {
		return
	}
	f.fact(f.typeID(v), f.typeID(t), "code.implements")
	methods := types.NewMethodSet(v)
	// The flattened method set keeps only one representative of matching
	// embedded requirements. Walk the declarations to preserve every source.
	visited := map[*types.Interface]bool{}
	var record func(*types.Interface)
	record = func(part *types.Interface) {
		if visited[part] {
			return
		}
		visited[part] = true
		for i := 0; i < part.NumExplicitMethods(); i++ {
			requirement := part.ExplicitMethod(i)
			if sel := methods.Lookup(requirement.Pkg(), requirement.Name()); sel != nil {
				f.fact(f.target(sel.Obj()), f.target(requirement), "code.implements")
			}
		}
		for i := 0; i < part.NumEmbeddeds(); i++ {
			if nested, ok := part.EmbeddedType(i).Underlying().(*types.Interface); ok {
				record(nested)
			}
		}
	}
	record(iface)
}
