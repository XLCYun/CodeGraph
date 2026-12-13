// Package schema embeds the same v1 contracts used by external callers.
package schema

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"regexp"
	"strings"
	"unicode/utf8"

	js "github.com/santhosh-tekuri/jsonschema/v6"
)

//go:embed *.schema.json protocol/*.schema.json
var files embed.FS

// Decode checks wire data before converting it to a Go struct. In particular,
// encoding/json alone would silently overwrite duplicate object IDs.
func Decode(name string, data []byte, dst any) error {
	if !utf8.Valid(data) {
		return fmt.Errorf("invalid UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	value, err := readValue(dec, 0)
	if err != nil {
		return err
	}
	if _, err = dec.Token(); err != io.EOF {
		return fmt.Errorf("expected one JSON value")
	}
	path := name + ".schema.json"
	compiler, err := newCompiler(path)
	if err != nil {
		return err
	}
	validator, err := compiler.Compile(path)
	if err != nil {
		return err
	}
	if err = validator.Validate(value); err != nil {
		return err
	}
	return decodeValidated(data, value, dst)
}

// JSON Schema treats 1, 1.0 and 1e0 as the same integer. encoding/json
// rejects the latter spellings for int fields. Only retry a type mismatch,
// using exact arithmetic on the already schema-checked document.
func decodeValidated(raw []byte, value, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	err := dec.Decode(dst)
	if _, mismatch := err.(*json.UnmarshalTypeError); !mismatch {
		return err
	}
	normalized, err := json.Marshal(normalizeIntegers(value))
	if err != nil {
		return err
	}
	dec = json.NewDecoder(bytes.NewReader(normalized))
	dec.UseNumber()
	return dec.Decode(dst)
}

func normalizeIntegers(v any) any {
	switch x := v.(type) {
	case json.Number:
		if n, ok := new(big.Rat).SetString(string(x)); ok && n.IsInt() && n.Num().IsInt64() {
			return n.Num().Int64()
		}
	case map[string]any:
		for key, child := range x {
			x[key] = normalizeIntegers(child)
		}
	case []any:
		for i, child := range x {
			x[i] = normalizeIntegers(child)
		}
	}
	return v
}

func newCompiler(path string) (*js.Compiler, error) {
	f, err := files.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	doc, err := js.UnmarshalJSON(f)
	if err != nil {
		return nil, err
	}
	compiler := js.NewCompiler()
	compiler.UseRegexpEngine(func(pattern string) (js.Regexp, error) {
		// JSON Schema spells NUL as a Unicode escape; RE2 uses a hex escape.
		return regexp.Compile(strings.ReplaceAll(pattern, `\u0000`, `\x00`))
	})
	if err = compiler.AddResource(path, doc); err != nil {
		return nil, err
	}
	return compiler, nil
}

func readValue(d *json.Decoder, depth int) (any, error) {
	if depth > 128 {
		return nil, fmt.Errorf("excessive JSON nesting")
	}
	t, err := d.Token()
	if err != nil {
		return nil, err
	}
	switch t {
	case json.Delim('{'):
		out := map[string]any{}
		for d.More() {
			k, err := d.Token()
			if err != nil {
				return nil, err
			}
			name := k.(string)
			if _, exists := out[name]; exists {
				return nil, fmt.Errorf("duplicate field")
			}
			v, err := readValue(d, depth+1)
			if err != nil {
				return nil, err
			}
			out[name] = v
		}
		_, err = d.Token()
		return out, err
	case json.Delim('['):
		out := []any{}
		for d.More() {
			v, err := readValue(d, depth+1)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		_, err = d.Token()
		return out, err
	default:
		return t, nil
	}
}
