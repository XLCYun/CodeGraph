package contract

import (
	"bufio"
	"encoding/json"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
)

// Spool assembles one v1 graph from successive packages or independent
// projects. Nothing is visible to the consumer until Write is called.
type Spool struct {
	dir      string
	sections [3]section
}

type section struct {
	file    *os.File
	buf     *bufio.Writer
	started bool
}

func NewSpool() (*Spool, error) {
	dir, err := os.MkdirTemp("", "codegraph-parts-*")
	if err != nil {
		return nil, err
	}
	s := &Spool{dir: dir}
	for i, name := range []string{"objects", "relations", "issues"} {
		f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if err != nil {
			s.Close()
			return nil, err
		}
		s.sections[i] = section{file: f, buf: bufio.NewWriterSize(f, 128<<10)}
	}
	return s, nil
}

func (s *Spool) Close() {
	for _, part := range s.sections {
		if part.file != nil {
			part.file.Close()
		}
	}
	os.RemoveAll(s.dir)
}

func (p *section) add(key string, value any) error {
	if p.started {
		if err := p.buf.WriteByte(','); err != nil {
			return err
		}
	}
	p.started = true
	if key != "" {
		k, err := json.Marshal(key)
		if err != nil {
			return err
		}
		if _, err = p.buf.Write(k); err != nil {
			return err
		}
		if err = p.buf.WriteByte(':'); err != nil {
			return err
		}
	}
	b, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = p.buf.Write(b)
	return err
}

func (s *Spool) Object(id string, o *Object) error { return s.sections[0].add(id, o) }
func (s *Spool) Relation(r *Relation) error        { return s.sections[1].add("", r) }
func (s *Spool) Issue(i *Issue) error              { return s.sections[2].add("", i) }

func (s *Spool) Add(g *Graph) error {
	for _, k := range slices.Sorted(maps.Keys(g.Objects)) {
		if err := s.Object(k, g.Objects[k]); err != nil {
			return err
		}
	}
	for i := range g.Relations {
		if err := s.Relation(&g.Relations[i]); err != nil {
			return err
		}
	}
	for i := range g.Issues {
		if err := s.Issue(&g.Issues[i]); err != nil {
			return err
		}
	}
	return nil
}

// Flush all three sections before emitting even the opening brace. In
// particular a full temporary filesystem must fail before JSON delivery.
func (s *Spool) Write(w io.Writer) error {
	for _, p := range s.sections {
		if err := p.buf.Flush(); err != nil {
			return err
		}
		if _, err := p.file.Seek(0, io.SeekStart); err != nil {
			return err
		}
	}
	for i, prefix := range []string{`{"objects":{`, `},"relations":[`, `],"issues":[`} {
		if _, err := io.WriteString(w, prefix); err != nil {
			return err
		}
		if _, err := io.Copy(w, s.sections[i].file); err != nil {
			return err
		}
	}
	_, err := io.WriteString(w, "]}\n")
	return err
}
