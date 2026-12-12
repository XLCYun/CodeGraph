package goanalyzer_test

import "testing"

func TestRejectedCallableStillOwnsItsBody(t *testing.T) {
	for _, tc := range []struct{ kind, parent, receiver, call string }{
		{"function", "app", "", "Save(1)"},
		{"method", "Disk", "(Disk) ", "d.Save(1)"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			sources := map[string]string{
				"a.go": "package app\ntype Disk struct{}\nfunc Next(int) {}\nfunc " + tc.receiver + "Save(x int) {}\n",
				"save.go": "package app\nfunc " + tc.receiver + "Save(x int) { n := x; Next(n) }\n" +
					"func Run(d Disk) { " + tc.call + " }\n",
			}
			for _, files := range [][]string{nil, {"save.go"}} {
				g := objectGraphWithDiagnostics(t, sources, files...)
				var owner string
				for _, r := range g.Relations {
					if r.Kind == "call" {
						if *g.Objects[r.TargetID].Name != "Next" || owner != "" {
							t.Fatalf("selection %v: unexpected call %+v", files, r)
						}
						owner = r.SourceID
					}
				}
				fn := g.Objects[owner]
				if fn == nil || fn.Kind != tc.kind || *fn.Name != "Save" || fn.Declarations[0].File != "save.go" ||
					fn.Declarations[0].Extent == nil || *g.Objects[fn.ParentID].Name != tc.parent {
					t.Fatalf("selection %v: wrong caller of Next: %+v", files, fn)
				}
				want := map[string]string{"x": "parameter", "n": "local_variable"}
				for _, o := range g.Objects {
					if o.ParentID == owner && o.Name != nil && want[*o.Name] == o.Kind {
						delete(want, *o.Name)
					}
				}
				if len(want) != 0 {
					t.Errorf("selection %v: unowned values %v", files, want)
				}
				ambiguous := 0
				for _, issue := range g.Issues {
					if issue.Site == nil {
						continue
					}
					if issue.Kind != "call" || issue.Reason != "ambiguous" || issue.Site.File != "save.go" || issue.Site.Start[0] != 2 {
						t.Errorf("unexpected reference diagnostic at %+v", issue.Site)
					}
					ambiguous++
				}
				if ambiguous != 1 {
					t.Errorf("expected one ambiguous call: %+v", g.Issues)
				}
			}
		})
	}
}

func TestRejectedNamesAreNotReferences(t *testing.T) {
	g := objectGraphWithDiagnostics(t, map[string]string{"decl.go": `package app
type T int
type T string
var V int
var V string
const C = 1
const C = 2
type Embedded struct{}
type Record struct { Embedded; F int; F string }
var _ = Unknown
func Read() { x, x := 1, 2; _ = x }
func Init() int { return 1 }
var V = Init()
func Loop() { for i, i := range []int{1} { _ = i } }
func Label() { L: L: return }
func Reuse(k int) { k, v := 2, 3; _ = v }
`})
	var unresolved, embedded, initializers, writes int
	for _, i := range g.Issues {
		if i.Site != nil {
			if i.Reason != "unresolved" || i.Site.Start[0] != 9 {
				t.Errorf("declaration misreported as reference at %+v", i.Site)
			}
			unresolved++
		}
	}
	for _, r := range g.Relations {
		if r.Semantic == "code.type_use" && *g.Objects[r.TargetID].Name == "Embedded" {
			embedded++
		}
		if r.Kind == "call" && g.Objects[r.SourceID].Kind == "package_initializer" && *g.Objects[r.TargetID].Name == "Init" {
			initializers++
		}
		if r.Semantic == "code.writes" && *g.Objects[r.TargetID].Name == "k" {
			writes++
		}
	}
	if unresolved != 1 || embedded != 1 {
		t.Errorf("got %d unresolved references, %d embedded type uses", unresolved, embedded)
	}
	if initializers != 1 {
		t.Errorf("expected one package initializer call, got %d", initializers)
	}
	if writes != 1 {
		t.Errorf("expected one short declaration write to k, got %d", writes)
	}
}
