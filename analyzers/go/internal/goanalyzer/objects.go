package goanalyzer

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"os"
	"strconv"
	"unicode/utf16"

	"github.com/XLCYun/CodeGraph/internal/contract"
	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/types/typeutil"
)

// All identities are scoped to a single packages.Load result.
type graph struct {
	contract.Graph
	selection      *fileSelection
	ids            map[types.Object]string
	packages       map[*types.Package]string
	facts          map[[3]string]bool
	reported       map[string]bool
	missingContext map[*types.Package]bool
	typeErrors     map[token.Pos]bool
	conflicts      map[types.Object]bool
	fieldConflicts map[member]bool
	uncertainTypes map[types.Object]bool
	uncertainExpr  map[ast.Expr]bool
	initializers   map[string]string
	constructed    typeutil.Map
	sourcePackages map[*types.Package]bool
	nextID         int
}

func newGraph() *graph {
	return &graph{
		Graph:          contract.Graph{Objects: map[string]*contract.Object{}, Relations: []contract.Relation{}, Issues: []contract.Issue{}},
		ids:            map[types.Object]string{},
		conflicts:      map[types.Object]bool{},
		fieldConflicts: map[member]bool{},
		uncertainTypes: map[types.Object]bool{},
		uncertainExpr:  map[ast.Expr]bool{},
		packages:       map[*types.Package]string{},
		sourcePackages: map[*types.Package]bool{},
		facts:          map[[3]string]bool{}, reported: map[string]bool{},
		missingContext: map[*types.Package]bool{}, typeErrors: map[token.Pos]bool{}, initializers: map[string]string{},
	}
}

func (g *graph) add(category, kind, name, parent, origin string) string {
	g.nextID++
	id := strconv.Itoa(g.nextID)
	o := &contract.Object{Language: "go", Category: category, Kind: kind, ParentID: parent,
		Origin: origin, Declarations: []contract.Location{}}
	if name != "" {
		o.Name = &name
	}
	g.Objects[id] = o
	return id
}

type source struct {
	currentPackage *types.Package
	*graph
	info      *types.Info
	tree      *ast.File
	file      *token.File
	path, pkg string
	data      []byte
	owners    map[ast.Node]string
	skip      map[*ast.Ident]bool
}

func (g *graph) source(root string, pkg *packages.Package, tree *ast.File) (*source, error) {
	file := pkg.Fset.File(tree.Pos())
	path, ok := contract.Within(root, file.Name())
	if !ok {
		return nil, fmt.Errorf("file outside project")
	}
	data, err := os.ReadFile(file.Name())
	if err != nil || len(data) != file.Size() {
		return nil, fmt.Errorf("source unavailable")
	}
	id := g.packages[pkg.Types]
	if id == "" {
		id = g.add("container", "package", pkg.Name, "", "")
		g.packages[pkg.Types] = id
		g.sourcePackages[pkg.Types] = true
	}
	f := &source{graph: g, currentPackage: pkg.Types, info: pkg.TypesInfo, tree: tree, file: file, path: path, pkg: id, data: data,
		owners: map[ast.Node]string{}, skip: map[*ast.Ident]bool{}}
	g.Objects[id].Declarations = append(g.Objects[id].Declarations, *f.site(tree.Name))
	return f, nil
}

// Use physical offsets even in the presence of //line directives.
func (f *source) pos(p token.Pos) contract.Position {
	t := f.file.PositionFor(p, false)
	line := f.data[t.Offset-t.Column+1 : t.Offset]
	col := 0
	for _, r := range string(line) {
		col += utf16.RuneLen(r)
	}
	return contract.Position{t.Line - 1, col}
}
func (f *source) span(n ast.Node) contract.Range {
	return contract.Range{Start: f.pos(n.Pos()), End: f.pos(n.End())}
}
func (f *source) site(n ast.Node) *contract.Location {
	return &contract.Location{File: f.path, Range: f.span(n)}
}

func (f *source) declare(name *ast.Ident, category, kind, parent string, extent ast.Node) string {
	return f.declareObject(f.info.Defs[name], name, category, kind, parent, extent)
}

func (f *source) declareObject(obj types.Object, name *ast.Ident, category, kind, parent string, extent ast.Node) string {
	if obj == nil {
		// go/types can reject a redeclaration while still checking its
		// body. Give the body an owner, but never a lookup target.
		f.skip[name] = true
		if category != "callable" {
			return ""
		}
	} else if id := f.ids[obj]; id != "" {
		return id
	}
	display := name.Name
	if display == "_" {
		// Blank functions and methods still own their parameters and body.
		// Keep the source marker for navigation without creating a name.
		if category != "callable" {
			return ""
		}
		display = ""
	}
	id := f.add(category, kind, display, parent, "")
	if obj != nil {
		f.ids[obj] = id
	}
	d := f.site(name)
	if extent != nil && extent.End() >= name.End() && extent.Pos() <= name.Pos() {
		r := f.span(extent)
		d.Extent = &r
	}
	f.Objects[id].Declarations = []contract.Location{*d}
	return id
}

func typeKind(spec *ast.TypeSpec) string {
	kind := "defined_type"
	switch spec.Type.(type) {
	case *ast.InterfaceType:
		kind = "interface"
	case *ast.StructType:
		kind = "struct"
	}
	if spec.Assign.IsValid() {
		kind = "type_alias"
	}
	return kind
}

func (f *source) typeDecl(spec *ast.TypeSpec, owner string, extent ast.Node) {
	f.owners[spec] = f.declare(spec.Name, "type", typeKind(spec), owner, extent)
}

// Register package types across all files before attaching methods.
func (f *source) types() {
	for _, decl := range f.tree.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.TYPE {
			continue
		}
		for _, s := range gen.Specs {
			spec := s.(*ast.TypeSpec)
			var extent ast.Node = spec
			if !gen.Lparen.IsValid() {
				extent = gen
			}
			f.typeDecl(spec, f.pkg, extent)
		}
	}
}

func (f *source) walk(visit func(ast.Node, string)) {
	stack := []string{f.pkg}
	ast.Inspect(f.tree, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		owner := stack[len(stack)-1]
		if id := f.owners[n]; id != "" {
			owner = id
		}
		visit(n, owner)
		if id := f.owners[n]; id != "" {
			owner = id
		}
		stack = append(stack, owner)
		return true
	})
}

// A receiver can use an alias of T, of *T or of the element in *T.
// Method ownership always follows the original named type.
func receiverBase(t types.Type) (*types.Named, string) {
	t = types.Unalias(t)
	receiver := "value"
	if ptr, ok := t.(*types.Pointer); ok {
		t, receiver = types.Unalias(ptr.Elem()), "pointer"
	}
	named, _ := t.(*types.Named)
	return named, receiver
}

func (g *graph) methodOwner(t types.Type, fallback string) (parent, kind, receiver string) {
	named, receiver := receiverBase(t)
	if named == nil {
		return fallback, "method", receiver
	}
	parent = g.target(named.Obj())
	if types.IsInterface(named) {
		return parent, "interface_method", ""
	}
	return parent, "method", receiver
}

// A short declaration can also assign to an existing variable. Preserve
// those writes and suppress only names rejected by the type checker.
func (f *source) skipRejectedName(expr ast.Expr) {
	if name, ok := expr.(*ast.Ident); ok && f.info.Defs[name] == nil && f.info.Uses[name] == nil {
		f.skip[name] = true
	}
}

func (f *source) declarations() {
	f.walk(func(n ast.Node, owner string) {
		switch x := n.(type) {
		case *ast.TypeSpec:
			if _, ok := f.owners[x]; !ok {
				f.typeDecl(x, owner, x)
			}
		case *ast.GenDecl:
			// Package initializers share an implicit execution region. Keep the
			// declared variables under the package, only reparent their RHS.
			if owner != f.pkg || x.Tok != token.VAR {
				return
			}
			for _, spec := range x.Specs {
				for _, rhs := range spec.(*ast.ValueSpec).Values {
					if f.initializers[f.pkg] == "" {
						f.initializers[f.pkg] = f.add("execution_region", "package_initializer", "", f.pkg, "implicit")
					}
					f.owners[rhs] = f.initializers[f.pkg]
				}
			}
		case *ast.ValueSpec:
			for _, name := range x.Names {
				f.skipRejectedName(name)
			}
		case *ast.AssignStmt:
			if x.Tok == token.DEFINE {
				for _, lhs := range x.Lhs {
					f.skipRejectedName(lhs)
				}
			}
		case *ast.RangeStmt:
			if x.Tok == token.DEFINE {
				f.skipRejectedName(x.Key)
				f.skipRejectedName(x.Value)
			}
		case *ast.LabeledStmt:
			f.skipRejectedName(x.Label)
		case *ast.FuncDecl:
			parent, kind, recv := owner, "function", ""
			if x.Recv != nil && len(x.Recv.List) > 0 {
				parent, kind, recv = f.methodOwner(f.info.TypeOf(x.Recv.List[0].Type), owner)
			}
			id := f.declare(x.Name, "callable", kind, parent, x)
			f.owners[x] = id
			if id != "" && recv != "" {
				f.Objects[id].Extensions = map[string]any{"go.receiver": recv}
			}
		case *ast.FuncLit:
			id := f.add("callable", "function_literal", "", owner, "")
			d := f.site(&ast.Ident{NamePos: x.Type.Func, Name: "func"})
			r := f.span(x)
			d.Extent = &r
			f.Objects[id].Declarations = []contract.Location{*d}
			f.owners[x] = id
		case *ast.CaseClause:
			// In a type switch each clause has a different variable, even
			// though they all share the declaration position in the guard.
			if v, ok := f.info.Implicits[x].(*types.Var); ok && v.Name() != "_" {
				name := &ast.Ident{NamePos: v.Pos(), Name: v.Name()}
				id := f.declareObject(v, name, "value", "local_variable", owner, nil)
				f.fact(id, f.typeID(v.Type()), "code.has_type")
			}
		case *ast.Field:
			for _, name := range x.Names {
				switch obj := f.info.Defs[name].(type) {
				case nil:
					f.skip[name] = true
				case *types.Func:
					f.owners[x] = f.declare(name, "callable", "interface_method", owner, x)
				case *types.Var:
					kind := "parameter"
					if obj.IsField() {
						kind = "field"
					}
					f.declare(name, "value", kind, owner, nil)
				}
			}
		case *ast.Ident:
			switch obj := f.info.Defs[x].(type) {
			case *types.TypeName:
				// This covers both type parameter fields and declarations
				// inside generic receiver expressions such as Box[T].
				if _, ok := obj.Type().(*types.TypeParam); ok {
					f.declare(x, "type", "type_parameter", owner, nil)
					f.skip[x] = true
				}
			case *types.Var:
				kind := "local_variable"
				if obj.IsField() {
					kind = "field"
				} else if owner == f.pkg {
					kind = "variable"
				}
				f.declare(x, "value", kind, owner, nil)
			case *types.Const:
				f.declare(x, "value", "constant", owner, nil)
			}
		}
	})
}

// Only project a dependency symbol when go/types supplies its identity.
func (g *graph) packageID(p *types.Package) string {
	if p == nil {
		return ""
	}
	if id := g.packages[p]; id != "" {
		return id
	}
	if g.selection != nil && g.selection.packagePos[p].IsValid() {
		id := g.contextObject("container", "package", p.Name(), "", g.selection.packagePos[p])
		g.packages[p] = id
		return id
	}
	id := g.add("container", "package", p.Path(), "", "external")
	g.packages[p] = id
	return id
}

func origin(obj types.Object) types.Object {
	if fn, ok := obj.(*types.Func); ok {
		return fn.Origin()
	} else if v, ok := obj.(*types.Var); ok {
		return v.Origin()
	}
	return obj
}

func (g *graph) target(obj types.Object) string {
	obj = origin(obj)
	if obj == nil || g.conflicts[obj] {
		return ""
	}
	if id := g.ids[obj]; id != "" {
		return id
	}
	context := g.selection.isContext(obj)
	if g.sourcePackages[obj.Pkg()] && !context {
		return ""
	}
	cat, kind := "", ""
	switch v := obj.(type) {
	case *types.Func:
		cat, kind = "callable", "function"
		if v.Signature().Recv() != nil {
			kind = "method"
		}
	case *types.Builtin:
		cat, kind = "callable", "builtin"
	case *types.TypeName:
		cat, kind = "type", "named_type"
	case *types.Const:
		cat, kind = "value", "constant"
	case *types.Var:
		cat, kind = "value", "variable"
		if v.IsField() {
			kind = "field"
		}
	default:
		return ""
	}
	if context {
		id := g.contextTarget(obj, cat, kind)
		g.ids[obj] = id
		return id
	}
	id := g.add(cat, kind, obj.Name(), g.packageID(obj.Pkg()), "external")
	g.ids[obj] = id
	return id
}
