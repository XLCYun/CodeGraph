package goanalyzer_test

import (
	"maps"
	"testing"
)

func TestImplementationEvidenceFromValues(t *testing.T) {
	const declarations = `package app
type Store interface { Save() }
type Disk struct{}
func (Disk) Save() {}
func Pair() (Disk, int) { return Disk{}, 1 }
func Two() (Disk, Disk) { return Disk{}, Disk{} }
`
	for _, tc := range []struct {
		name, code string
		want       bool
	}{
		{"return", "func Run() (Store, int) { return Pair() }", true},
		{"assignment", "func Run() { var s Store; s, _ = Pair(); _ = s }", true},
		{"declaration", "var a, b Store = Two()", true},
		{"mixed short declaration", "func Run(s Store) { s, n := Disk{}, 4; _, _ = s, n }", true},
		{"mixed short tuple", "func Run(s Store) { s, n := Pair(); _, _ = s, n }", true},
		{"shadowing", "func Run(s Store) { { s, n := Pair(); _, _ = s, n } }", false},
		{"inferred declaration", "var s, n = Pair()", false},
		{"call", "func Use(s Store, n int) {}; func Run() { Use(Pair()) }", true},
		{"variadic call", "func Use(x Disk, ss ...Store) {}; func Run() { Use(Two()) }", true},
		{"slice expansion", "func Use(s Store, n ...int) {}; func Run(ns []int) { Use(Disk{}, ns...) }", true},
		{"single map value", "func Run(m map[int]Disk) Store { return m[0] }", true},
		{"map lookup", "func Run(s Store, m map[int]Disk) { s, ok := m[0]; _, _ = s, ok }", true},
		{"type assertion", "func Run(s Store, x any) { s, ok := x.(Disk); _, _ = s, ok }", true},
		{"receive", "func Run(s Store, ch chan Disk) { s, ok := <-ch; _, _ = s, ok }", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := objectGraph(t, map[string]string{"run.go": declarations + tc.code})
			got := make(map[string]int)
			for _, r := range g.Relations {
				if r.Semantic == "code.implements" {
					got[*g.Objects[r.SourceID].Name+" -> "+*g.Objects[r.TargetID].Name]++
				}
			}
			want := map[string]int{}
			if tc.want {
				want = map[string]int{"Disk -> Store": 1, "Save -> Save": 1}
			}
			if !maps.Equal(got, want) {
				t.Fatalf("implementation edges %v, want %v", got, want)
			}
		})
	}
}
