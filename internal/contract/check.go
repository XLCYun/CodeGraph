package contract

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"unicode/utf16"
	"unicode/utf8"
)

// Checker validates references in any section order. Store integer handles for
// repeated IDs, paths and labels instead of retaining objects and source text.
type Checker struct {
	root     string
	ids      map[string]uint32
	parents  []uint32
	labels   map[string]uint32
	files    map[string]*sourceIndex
	selected map[string]bool
	edges    map[edge]struct{}
}

type edge struct {
	from, to, kind, semantic, receiver, file uint32
	span                                     Range
}

type sourceIndex struct {
	id    uint32
	width []int
	split map[Position]bool
}

const undeclared = ^uint32(0)

var errInvalid = errors.New("invalid graph identity or source location")

func NewChecker(root string, files ...string) *Checker {
	c := &Checker{root: root, ids: map[string]uint32{}, parents: []uint32{0},
		labels: map[string]uint32{}, files: map[string]*sourceIndex{}, edges: map[edge]struct{}{}}
	if len(files) > 0 {
		c.selected = make(map[string]bool, len(files))
		for _, path := range files {
			c.selected[path] = true
		}
	}
	return c
}

func (c *Checker) id(name string) uint32 {
	if name == "" {
		return 0
	}
	if v := c.ids[name]; v != 0 {
		return v
	}
	v := uint32(len(c.parents))
	c.ids[name] = v
	c.parents = append(c.parents, undeclared)
	return v
}

func (c *Checker) label(s string) uint32 {
	if c.labels[s] == 0 {
		c.labels[s] = uint32(len(c.labels) + 1)
	}
	return c.labels[s]
}

func (c *Checker) Object(name string, obj *Object) error {
	id := c.id(name)
	if obj == nil || id == 0 || c.parents[id] != undeclared {
		return errInvalid
	}
	parent := c.id(obj.ParentID)
	c.parents[id] = parent
	for i := range obj.Declarations {
		if c.selected != nil && !c.selected[obj.Declarations[i].File] && obj.Extensions[DeclarationOnly] != true {
			return errInvalid
		}
		if c.location(&obj.Declarations[i]) == nil {
			return errInvalid
		}
	}
	return nil
}

func (c *Checker) Relation(r *Relation) error {
	key := edge{from: c.id(r.SourceID), to: c.id(r.TargetID), kind: c.label(r.Kind), semantic: c.label(r.Semantic), receiver: c.id(r.ReceiverID)}
	if key.from == 0 || key.to == 0 {
		return errInvalid
	}
	if r.Site != nil {
		f := c.site(r.Site)
		if f == nil {
			return errInvalid
		}
		key.file, key.span = f.id, r.Site.Range
	}
	if _, ok := c.edges[key]; ok {
		return errInvalid
	}
	c.edges[key] = struct{}{}
	return nil
}

func (c *Checker) Issue(i *Issue) error {
	c.id(i.SourceID)
	if i.Site != nil && c.site(i.Site) == nil {
		return errInvalid
	}
	return nil
}

func (c *Checker) site(loc *Location) *sourceIndex {
	if c.selected != nil && !c.selected[loc.File] {
		return nil
	}
	return c.location(loc)
}

// Finish rejects dangling references and parent cycles. Only parent links
// must be acyclic. A forward reference stays undeclared until Object arrives.
func (c *Checker) Finish() error {
	state := make([]byte, len(c.parents))
	for i := 1; i < len(c.parents); i++ {
		id := uint32(i)
		for id != 0 && state[id] == 0 {
			if c.parents[id] == undeclared {
				return errInvalid
			}
			state[id] = 1
			id = c.parents[id]
		}
		if state[id] == 1 {
			return errInvalid
		}
		for id = uint32(i); id != 0 && state[id] == 1; id = c.parents[id] {
			state[id] = 2
		}
	}
	return nil
}

func (c *Checker) location(loc *Location) *sourceIndex {
	f := c.files[loc.File]
	if f == nil {
		path := filepath.Join(c.root, loc.File)
		if _, ok := Within(c.root, path); !ok {
			return nil
		}
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil || !utf8.Valid(data) {
			return nil
		}
		f = &sourceIndex{id: uint32(len(c.files) + 1), split: map[Position]bool{}}
		for row, line := range bytes.Split(data, []byte{'\n'}) {
			width := 0
			for _, r := range string(bytes.TrimSuffix(line, []byte{'\r'})) {
				if utf16.RuneLen(r) == 2 {
					f.split[Position{row, width + 1}] = true
					width++
				}
				width++
			}
			f.width = append(f.width, width)
		}
		c.files[loc.File] = f
	}
	boundary := func(p Position) bool {
		return p[0] >= 0 && p[0] < len(f.width) && p[1] >= 0 && p[1] <= f.width[p[0]] && !f.split[p]
	}
	if !before(loc.Start, loc.End) || !boundary(loc.Start) || !boundary(loc.End) {
		return nil
	}
	if r := loc.Extent; r != nil && (before(loc.Start, r.Start) || before(r.End, loc.End) || !boundary(r.Start) || !boundary(r.End)) {
		return nil
	}
	return f
}

func (g *Graph) Check(root string) bool {
	checker := NewChecker(root)
	for id, o := range g.Objects {
		if checker.Object(id, o) != nil {
			return false
		}
	}
	for i := range g.Relations {
		if checker.Relation(&g.Relations[i]) != nil {
			return false
		}
	}
	for i := range g.Issues {
		if checker.Issue(&g.Issues[i]) != nil {
			return false
		}
	}
	return checker.Finish() == nil
}

func before(a, b Position) bool { return a[0] < b[0] || a[0] == b[0] && a[1] < b[1] }
