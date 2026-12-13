package goanalyzer_test

import "testing"

func TestEmbeddedInterfaceMethodDoesNotImplementItself(t *testing.T) {
	sources := map[string]string{
		"store.go": `package app
type Store interface { Save() }
`,
		"wrapper.go": `package app
type Wrapped struct { Store }
var _ Store = Wrapped{}
`,
	}
	for _, tc := range []struct {
		name  string
		files []string
	}{
		{"full", nil},
		{"selected", []string{"wrapper.go"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := objectGraph(t, sources, tc.files...)
			typeEdges := 0
			for _, r := range g.Relations {
				if r.Semantic != "code.implements" {
					continue
				}
				from, to := g.Objects[r.SourceID], g.Objects[r.TargetID]
				if *from.Name != "Wrapped" || *to.Name != "Store" {
					t.Errorf("unexpected implementation %s -> %s", *from.Name, *to.Name)
					continue
				}
				typeEdges++
			}
			if typeEdges != 1 {
				t.Errorf("got %d implementations of Store by Wrapped, want one", typeEdges)
			}
			if tc.files != nil {
				for _, obj := range g.Objects {
					if obj.Name != nil && *obj.Name == "Save" {
						t.Error("unreferenced interface method leaked into selected graph")
					}
				}
			}
		})
	}
}
