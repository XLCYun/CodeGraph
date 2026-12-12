package goanalyzer

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/XLCYun/CodeGraph/internal/contract"
	"github.com/XLCYun/CodeGraph/internal/goproject"
	"golang.org/x/tools/go/packages"
)

// An explicit file selection narrows package loading, function checking and
// graph traversal separately. The SDK still decides which files build together.
type fileSelection struct {
	root       string
	paths      map[string]bool
	patterns   []string
	fset       *token.FileSet
	packagePos map[*types.Package]token.Pos
	owners     map[types.Object]*types.TypeName
	kinds      map[*types.TypeName]string
	sources    map[*token.File]*source
	err        error
}

func selectFiles(req contract.Request) (*fileSelection, *contract.Failure) {
	if req.Files == nil {
		return nil, nil
	}
	groups, err := goproject.FilesByModule(req.ProjectRoot, req.Files)
	if err != nil {
		return nil, err
	}
	s := &fileSelection{
		root:       req.ProjectRoot,
		paths:      map[string]bool{},
		packagePos: map[*types.Package]token.Pos{},
		owners:     map[types.Object]*types.TypeName{},
		kinds:      map[*types.TypeName]string{},
		sources:    map[*token.File]*source{},
	}
	dirs := map[string]bool{}
	for _, names := range groups {
		for _, name := range names {
			path := filepath.Join(req.ProjectRoot, name)
			s.paths[path] = true
			rel, err := filepath.Rel(filepath.Join(req.ProjectRoot, req.Project.Root), filepath.Dir(path))
			if err != nil || strings.Contains(rel, "...") {
				return nil, contract.Fail("invalid_request", "无法确定所选 Go 包的目录。")
			}
			pattern := "./" + filepath.ToSlash(rel)
			if !dirs[pattern] {
				dirs[pattern] = true
				s.patterns = append(s.patterns, pattern)
			}
		}
	}
	sort.Strings(s.patterns)
	return s, nil
}

func (s *fileSelection) includes(path string) bool { return s == nil || s.paths[path] }

// packages.Load reports imports from the entire package. A missing import
// confined to a skipped body does not affect the selected files. Keep every
// selected import and those used in sibling declarations after body removal.
func (s *fileSelection) needsImport(pkg *packages.Package, path string) bool {
	if s == nil || pkg.TypesInfo == nil {
		return true
	}
	for _, file := range pkg.Syntax {
		for _, spec := range file.Imports {
			if name, err := strconv.Unquote(spec.Path.Value); err == nil && name == path {
				return true
			}
		}
	}
	for _, obj := range pkg.TypesInfo.Uses {
		if name, ok := obj.(*types.PkgName); ok && name.Imported() != nil && name.Imported().Path() == path {
			return true
		}
	}
	return false
}

// A directory argument preserves build constraints. Do not accept the
// synthetic command-line-arguments package produced by go list file.go.
func (s *fileSelection) covered(pkgs []*packages.Package, compiled bool) bool {
	found := map[string]bool{}
	for _, p := range pkgs {
		if p.Module == nil || !p.Module.Main {
			return false
		}
		files := p.GoFiles
		if compiled {
			files = p.CompiledGoFiles
		}
		for _, name := range files {
			if s.paths[name] {
				found[name] = true
			}
		}
	}
	return len(found) == len(s.paths)
}

// Remember package clauses and field ownership, not the dependency ASTs.
// Only objects reached from selected code receive graph IDs and locations.
func (s *fileSelection) index(p *packages.Package, files []*ast.File, info *types.Info) {
	if p.Types == nil || p.Module == nil || !p.Module.Main || info == nil {
		return
	}
	if _, ok := contract.Within(s.root, p.Module.Dir); !ok {
		return
	}
	s.packagePos[p.Types] = files[0].Name.Pos()
	for _, file := range files {
		if s.includes(s.fset.File(file.Pos()).Name()) {
			continue
		}
		for _, d := range file.Decls {
			gen, ok := d.(*ast.GenDecl)
			if !ok || gen.Tok != token.TYPE {
				continue
			}
			for _, item := range gen.Specs {
				spec := item.(*ast.TypeSpec)
				if owner, ok := info.Defs[spec.Name].(*types.TypeName); ok {
					s.indexType(spec, owner)
				}
			}
		}
	}
}

// A type defined as "type A B" shares B's underlying fields, but only
// the actual struct declaration owns those fields.
func (s *fileSelection) indexType(spec *ast.TypeSpec, owner *types.TypeName) {
	s.kinds[owner] = typeKind(spec)
	switch spec.Type.(type) {
	case *ast.StructType:
		if st, ok := owner.Type().Underlying().(*types.Struct); ok {
			for i := 0; i < st.NumFields(); i++ {
				s.owners[st.Field(i)] = owner
			}
		}
	case *ast.InterfaceType:
		if it, ok := owner.Type().Underlying().(*types.Interface); ok {
			for i := 0; i < it.NumExplicitMethods(); i++ {
				s.owners[it.ExplicitMethod(i)] = owner
			}
		}
	}
}

func (s *fileSelection) isContext(obj types.Object) bool {
	if s == nil || !s.packagePos[obj.Pkg()].IsValid() || !obj.Pos().IsValid() {
		return false
	}
	f := s.fset.File(obj.Pos())
	return f != nil && !s.includes(f.Name())
}

func (s *fileSelection) location(pos token.Pos, name string) contract.Location {
	file := s.fset.File(pos)
	if file == nil {
		s.err = fmt.Errorf("missing Go declaration")
		return contract.Location{}
	}
	f := s.sources[file]
	if f == nil {
		path, ok := contract.Within(s.root, file.Name())
		if !ok {
			s.err = fmt.Errorf("Go declaration outside project")
			return contract.Location{}
		}
		data, err := os.ReadFile(file.Name())
		if err != nil || len(data) != file.Size() {
			s.err = fmt.Errorf("cannot read Go declaration")
			return contract.Location{}
		}
		f = &source{file: file, data: data, path: path}
		s.sources[file] = f
	}
	return *f.site(&ast.Ident{Name: name, NamePos: pos})
}

func (g *graph) contextObject(category, kind, name, parent string, pos token.Pos) string {
	id := g.add(category, kind, name, parent, "")
	obj := g.Objects[id]
	obj.Declarations = []contract.Location{g.selection.location(pos, name)}
	obj.Extensions = map[string]any{contract.DeclarationOnly: true}
	return id
}

func (g *graph) contextTarget(obj types.Object, category, kind string) string {
	parent := g.packageID(obj.Pkg())
	receiver := ""
	if owner := g.selection.owners[obj]; owner != nil {
		parent = g.target(owner)
		if _, ok := obj.(*types.Func); ok {
			kind = "interface_method"
		}
	}
	switch v := obj.(type) {
	case *types.Func:
		if recv := v.Signature().Recv(); recv != nil && kind != "interface_method" {
			t := recv.Type()
			receiver = "value"
			if ptr, ok := t.(*types.Pointer); ok {
				t = ptr.Elem()
				receiver = "pointer"
			}
			if n, ok := t.(*types.Named); ok {
				parent = g.target(n.Obj())
				if types.IsInterface(n) {
					kind = "interface_method"
					receiver = ""
				}
			}
		}
	case *types.TypeName:
		if k := g.selection.kinds[v]; k != "" {
			kind = k
		}
	}
	id := g.contextObject(category, kind, obj.Name(), parent, obj.Pos())
	if receiver != "" {
		g.Objects[id].Extensions["go.receiver"] = receiver
	}
	return id
}
