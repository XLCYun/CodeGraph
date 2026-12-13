package schema

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"runtime"
	"sync"

	"github.com/XLCYun/CodeGraph/internal/contract"
	js "github.com/santhosh-tekuri/jsonschema/v6"
	"golang.org/x/text/encoding"
	"golang.org/x/text/transform"
)

// A GraphSink receives schema-checked records in wire order. The caller must
// discard its work on error and check identities across all three sections.
type GraphSink interface {
	Object(string, *contract.Object) error
	Relation(*contract.Relation) error
	Issue(*contract.Issue) error
}

var recordSchemas = sync.OnceValues(func() (map[string]*js.Schema, error) {
	const path = "codegraph.schema.json"
	c, err := newCompiler(path)
	if err != nil {
		return nil, err
	}
	rules := map[string]*js.Schema{}
	for key, fragment := range map[string]string{
		"id": "objects/propertyNames", "objects": "objects/additionalProperties",
		"relations": "relations/items", "issues": "issues/items",
	} {
		rules[key], err = c.Compile(path + "#/properties/" + fragment)
		if err != nil {
			return nil, err
		}
	}
	return rules, nil
})

var errGraph = errors.New("invalid graph envelope")

// ScanGraph enforces the v1 envelope without materializing whole arrays.
// Object IDs may be forward references, even across sections.
func ScanGraph(ctx context.Context, r io.Reader, sink GraphSink) error {
	rules, err := recordSchemas()
	if err != nil {
		return err
	}
	d := json.NewDecoder(transform.NewReader(r, encoding.UTF8Validator))
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return errGraph
	}
	remaining := map[string]json.Delim{"objects": '{', "relations": '[', "issues": '['}
	for d.More() {
		key, err := d.Token()
		name, ok := key.(string)
		open, known := remaining[name]
		if err != nil || !ok || !known {
			return errGraph
		}
		delete(remaining, name)
		if token, err := d.Token(); err != nil || token != open {
			return errGraph
		}
		switch name {
		case "objects":
			err = scanSection(ctx, d, rules[name], rules["id"], sink.Object)
		case "relations":
			err = scanSection(ctx, d, rules[name], nil, func(_ string, r *contract.Relation) error { return sink.Relation(r) })
		case "issues":
			err = scanSection(ctx, d, rules[name], nil, func(_ string, i *contract.Issue) error { return sink.Issue(i) })
		}
		if err != nil {
			return err
		}
		if _, err := d.Token(); err != nil { // Decoder enforces matching delimiters.
			return err
		}
	}
	if token, err := d.Token(); err != nil || token != json.Delim('}') || len(remaining) != 0 {
		return errGraph
	}
	if _, err := d.Token(); err != io.EOF {
		return errGraph
	}
	return ctx.Err()
}

// Validate independent records concurrently, then visit them in input order.
// Only the caller updates the identity index or writes to a temporary file.
func scanSection[T any](ctx context.Context, d *json.Decoder, rule, idRule *js.Schema, visit func(string, *T) error) error {
	type record struct {
		id    string
		raw   json.RawMessage
		value T
		err   error
	}
	batch := make([]record, 0, 256)
	for d.More() {
		if err := ctx.Err(); err != nil {
			return err
		}
		clear(batch)
		batch = batch[:0]
		size := 0
		for len(batch) < cap(batch) && size < 1<<20 && d.More() {
			var item record
			if idRule != nil {
				key, err := d.Token()
				id, ok := key.(string)
				if err != nil || !ok || idRule.Validate(id) != nil {
					return errGraph
				}
				item.id = id
			}
			if err := d.Decode(&item.raw); err != nil {
				return err
			}
			size += len(item.raw) + len(item.id)
			batch = append(batch, item)
		}
		n := min(runtime.GOMAXPROCS(0), 4, len(batch))
		var wg sync.WaitGroup
		wg.Add(n)
		for k := range n {
			go func() {
				defer wg.Done()
				for i := k; i < len(batch); i += n {
					batch[i].err = decodeRecord(rule, batch[i].raw, &batch[i].value)
				}
			}()
		}
		wg.Wait()
		for i := range batch {
			r := &batch[i]
			if r.err != nil {
				return r.err
			}
			if err := visit(r.id, &r.value); err != nil {
				return err
			}
		}
	}
	return nil
}

func decodeRecord(rule *js.Schema, raw []byte, out any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	value, err := readValue(dec, 2)
	if err != nil {
		return err
	}
	if err := rule.Validate(value); err != nil {
		return err
	}
	dec = json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber() // Preserve exact numeric values in language extensions.
	return dec.Decode(out)
}
