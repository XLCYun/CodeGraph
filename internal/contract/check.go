package contract

import (
	"bytes"
	"os"
	"path/filepath"
	"unicode/utf16"
	"unicode/utf8"
)

// Check complements JSON Schema with constraints on identities and source files.
func (g *Graph) Check(root string) bool {
	files := map[string][][]byte{}
	valid := func(loc *Location) bool {
		if loc == nil {
			return true
		}
		lines, ok := files[loc.File]
		if !ok {
			path := filepath.Join(root, loc.File)
			if _, ok := Within(root, path); !ok {
				return false
			}
			info, err := os.Stat(path)
			if err != nil || !info.Mode().IsRegular() {
				return false
			}
			b, err := os.ReadFile(path)
			if err != nil || !utf8.Valid(b) {
				return false
			}
			lines = bytes.Split(b, []byte{'\n'})
			files[loc.File] = lines
		}
		onBoundary := func(p Position) bool {
			if p[0] < 0 || p[0] >= len(lines) {
				return false
			}
			col := p[1]
			for _, r := range string(bytes.TrimSuffix(lines[p[0]], []byte{'\r'})) {
				if col <= 0 {
					break
				}
				col -= utf16.RuneLen(r)
			}
			return col == 0
		}
		if !before(loc.Start, loc.End) || !onBoundary(loc.Start) || !onBoundary(loc.End) {
			return false
		}
		r := loc.Extent
		return r == nil || !before(loc.Start, r.Start) && !before(r.End, loc.End) && onBoundary(r.Start) && onBoundary(r.End)
	}
	// 1 = active chain, 2 = already verified. Parent links are the only DAG.
	state := make(map[string]int)
	for id, obj := range g.Objects {
		cur := id
		for cur != "" && state[cur] == 0 {
			if g.Objects[cur] == nil {
				return false
			}
			state[cur] = 1
			cur = g.Objects[cur].ParentID
		}
		if state[cur] == 1 {
			return false
		}
		for cur = id; cur != "" && state[cur] == 1; cur = g.Objects[cur].ParentID {
			state[cur] = 2
		}
		for _, d := range obj.Declarations {
			if !valid(&d) {
				return false
			}
		}
	}
	type edge struct {
		from, to, kind, semantic, receiver, file string
		span                                     Range
	}
	seen := map[edge]bool{}
	for _, r := range g.Relations {
		if g.Objects[r.SourceID] == nil || g.Objects[r.TargetID] == nil ||
			r.ReceiverID != "" && g.Objects[r.ReceiverID] == nil || !valid(r.Site) {
			return false
		}
		key := edge{from: r.SourceID, to: r.TargetID, kind: r.Kind, semantic: r.Semantic, receiver: r.ReceiverID}
		if r.Site != nil {
			key.file = r.Site.File
			key.span = r.Site.Range
		}
		if seen[key] {
			return false
		}
		seen[key] = true
	}
	for _, i := range g.Issues {
		if i.SourceID != "" && g.Objects[i.SourceID] == nil || !valid(i.Site) {
			return false
		}
	}
	return true
}

func before(a, b Position) bool { return a[0] < b[0] || a[0] == b[0] && a[1] < b[1] }
