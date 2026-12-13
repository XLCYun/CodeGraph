package goanalyzer_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/XLCYun/CodeGraph/analyzers/go/internal/goanalyzer"
	"github.com/XLCYun/CodeGraph/internal/contract"
)

func objectGraph(t *testing.T, sources map[string]string, files ...string) *contract.Graph {
	t.Helper()
	g := objectGraphWithDiagnostics(t, sources, files...)
	if len(g.Issues) != 0 {
		t.Fatalf("unexpected issues: %+v", g.Issues)
	}
	return g
}

func objectGraphWithDiagnostics(t *testing.T, sources map[string]string, files ...string) *contract.Graph {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.org/project\ngo 1.23.0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for path, src := range sources {
		if err := os.WriteFile(filepath.Join(root, path), []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	g, failure := goanalyzer.Build(context.Background(), contract.Request{
		Protocol: contract.Protocol, ProjectRoot: root, Files: files,
		Project: contract.Project{Root: ".", Language: "go", ProjectFile: "go.mod"},
	})
	if failure != nil {
		t.Fatal(failure)
	}
	if !g.Check(root) {
		t.Fatal("invalid graph")
	}
	return g
}

func TestTypeSwitchCaseBindings(t *testing.T) {
	g := objectGraph(t, map[string]string{"run.go": `package app
type Store interface { Save() }
type Disk struct{}
func (Disk) Save() {}
func Run(input Store) {
	switch v := input.(type) {
	case Disk: v.Save()
	case *Disk, nil: v.Save()
	default: v.Save()
	}
}
`})
	types := map[string]string{}
	reads := map[int]string{}
	for _, r := range g.Relations {
		switch r.Semantic {
		case "code.has_type":
			types[r.SourceID] = r.TargetID
		case "code.reads":
			reads[r.Site.Start[0]] = r.TargetID
		}
	}
	seen := map[string]bool{}
	expected := map[int]string{6: "Disk", 7: "Store", 8: "Store"}
	for _, r := range g.Relations {
		if r.Kind != "call" {
			continue
		}
		id, row := r.ReceiverID, r.Site.Start[0]
		v := g.Objects[id]
		if v == nil || seen[id] || reads[row] != id || v.Kind != "local_variable" || *v.Name != "v" || v.ParentID != r.SourceID {
			t.Fatalf("missing or shared case variable at line %d: %+v", row, r)
		}
		seen[id] = true
		if len(v.Declarations) != 1 || v.Declarations[0].Start != (contract.Position{5, 8}) || v.Declarations[0].End != (contract.Position{5, 9}) {
			t.Fatalf("wrong location for type switch guard: %+v", v.Declarations)
		}
		obj := g.Objects[types[id]]
		if obj == nil || *obj.Name != expected[row] || types[id] != g.Objects[r.TargetID].ParentID {
			t.Errorf("wrong static type or method for line %d: %+v", row, obj)
		}
	}
	if len(seen) != len(expected) {
		t.Fatalf("got %d distinct case receivers", len(seen))
	}
}

func TestGenericReceiverTypeParameters(t *testing.T) {
	g := objectGraph(t, map[string]string{"box.go": `package app
type Box[T any] struct{ item T }
func (b *Box[T]) Echo(x T) T { y := x; return y }
`})
	var receiverType, boxType string
	for id, obj := range g.Objects {
		if obj.Kind == "type_parameter" && *obj.Name == "T" {
			switch *g.Objects[obj.ParentID].Name {
			case "Echo":
				receiverType = id
				if pos := obj.Declarations[0].Start; pos != (contract.Position{2, 13}) {
					t.Fatalf("wrong receiver parameter location %v", pos)
				}
			case "Box":
				boxType = id
			}
		}
	}
	if receiverType == "" || boxType == "" || receiverType == boxType {
		t.Fatalf("expected independent type parameters, got %q and %q", boxType, receiverType)
	}
	want := map[string]string{"x": receiverType, "y": receiverType, "item": boxType}
	for _, r := range g.Relations {
		if r.Semantic == "code.has_type" {
			name := *g.Objects[r.SourceID].Name
			if want[name] == r.TargetID {
				delete(want, name)
			}
		}
	}
	if len(want) != 0 {
		t.Errorf("missing type edges: %v", want)
	}
}

func TestMethodOwnersAcrossSelection(t *testing.T) {
	sources := map[string]string{
		"model.go": `package app
type Disk struct{}
type Alias = Disk
type Ptr = *Disk
func (Alias) Save() {}
func (*Alias) Reset() {}
func (Ptr) Erase() {}
type Box[T any] struct{}
func (*Box[T]) Clear() {}
type Store interface{ Flush() }
`,
		"run.go": `package app
func Run(d Disk, b Box[int], s Store) { d.Save(); d.Reset(); d.Erase(); b.Clear(); s.Flush() }
`,
	}
	for _, files := range [][]string{nil, {"run.go"}} {
		g := objectGraph(t, sources, files...)
		want := map[string]struct{ owner, kind, recv string }{
			"Save":  {"Disk", "method", "value"},
			"Reset": {"Disk", "method", "pointer"},
			"Erase": {"Disk", "method", "pointer"},
			"Clear": {"Box", "method", "pointer"},
			"Flush": {"Store", "interface_method", ""},
		}
		for _, r := range g.Relations {
			if r.Kind != "call" {
				continue
			}
			method := g.Objects[r.TargetID]
			expected := want[*method.Name]
			parent := g.Objects[method.ParentID]
			recv, _ := method.Extensions["go.receiver"].(string)
			if parent == nil || *parent.Name != expected.owner || recv != expected.recv || method.Kind != expected.kind {
				t.Errorf("selection %v: wrong owner or receiver for %s: %+v", files, *method.Name, method)
			}
			delete(want, *method.Name)
		}
		if len(want) != 0 {
			t.Errorf("selection %v: missing calls %v", files, want)
		}
	}
}

func TestBlankCallableOwners(t *testing.T) {
	sources := map[string]string{
		"model.go": `package app
type Disk struct{}
func Save(int) {}
func initFn() int { return 1 }
`,
		"run.go": `package app
func _(x int) { n := x; Save(n) }
func _(_ int) { Save(0) }
func (d *Disk) _(z int) { Save(z) }
var _ = initFn()
`,
	}
	for _, files := range [][]string{nil, {"run.go"}} {
		g := objectGraph(t, sources, files...)
		callers := map[int]string{}
		for _, r := range g.Relations {
			if r.Kind != "call" {
				continue
			}
			row := r.Site.Start[0]
			callers[row] = r.SourceID
			o := g.Objects[r.SourceID]
			parent := g.Objects[o.ParentID]
			target := *g.Objects[r.TargetID].Name
			if row == 4 {
				if o.Kind != "package_initializer" || parent == nil || parent.Kind != "package" || target != "initFn" {
					t.Errorf("blank package initializer has wrong owner or target: %+v", r)
				}
				continue
			}
			kind, owner, column := "function", "app", 5
			if row == 3 {
				kind, owner, column = "method", "Disk", 15
			}
			if target != "Save" || o.Kind != kind || o.Name != nil || parent == nil || *parent.Name != owner {
				t.Fatalf("line %d: wrong blank callable or parent: %+v", row, o)
			}
			d := o.Declarations[0]
			if d.Start != (contract.Position{row, column}) || d.End != (contract.Position{row, column + 1}) || d.Extent == nil {
				t.Errorf("blank callable must locate its underscore and body: %+v", d)
			}
		}
		if len(callers) != 4 || callers[1] == callers[2] {
			t.Fatalf("expected distinct blank functions and an initializer: %v", callers)
		}
		wanted := map[string]string{"x": callers[1], "n": callers[1], "d": callers[3], "z": callers[3]}
		for _, o := range g.Objects {
			if o.Category == "value" {
				if o.Name == nil || wanted[*o.Name] != o.ParentID {
					t.Fatalf("unexpected value or wrong owner: %+v", o)
				}
				delete(wanted, *o.Name)
			}
		}
		if len(wanted) != 0 {
			t.Errorf("missing variables: %v", wanted)
		}
	}
}
