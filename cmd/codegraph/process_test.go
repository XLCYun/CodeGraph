package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XLCYun/CodeGraph/internal/contract"
)

// Reuse the test binary as a faulty child on every host, without a shell.
func TestMain(m *testing.M) {
	if response := os.Getenv("CODEGRAPH_TEST_RESPONSE"); response != "" {
		var req contract.Request
		if json.NewDecoder(os.Stdin).Decode(&req) != nil || req.Protocol != 1 {
			os.Exit(2)
		}
		if response == "large" {
			chunk := strings.Repeat("T", 64<<10)
			fmt.Fprint(os.Stdout, `{"objects":{`)
			for i := 0; i < 1024; i++ {
				if i > 0 {
					fmt.Fprint(os.Stdout, ",")
				}
				fmt.Fprintf(os.Stdout, `"%d":{"language":"go","category":"type","kind":"struct","name":"T","origin":"external","declarations":[],"signature":"%s"}`, i, chunk)
			}
			fmt.Fprint(os.Stdout, `},"relations":[],"issues":[]}`)
			os.Exit(0)
		}
		if response == "crash" {
			fmt.Fprint(os.Stdout, "{")
			fmt.Fprintln(os.Stderr, "sensitive debug output")
			os.Exit(1)
		}
		if response == "mixed" {
			if req.Project.Root == "first" {
				response = `{"objects":{"x":{"language":"go","category":"type","kind":"struct","origin":"external","name":"X","declarations":[]}},"relations":[],"issues":[]}`
			} else {
				// An object in the first project must never satisfy this reference.
				response = `{"relations":[{"sourceId":"x","targetId":"x","kind":"structural","semantic":"code.implements"}],"objects":{},"issues":[]}`
			}
		}
		fmt.Fprint(os.Stdout, response)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestRejectBadResults(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "x.go"), []byte("a😀z"), 0600); err != nil {
		t.Fatal(err)
	}
	req := contract.Request{Protocol: contract.Protocol, ProjectRoot: root}
	good := `{"objects":{"x":{"language":"go","category":"type","kind":"struct","name":"a","declarations":[{"file":"x.go","start":[0,0],"end":[0,1]}]}},"relations":[],"issues":[]}`
	obj := strings.TrimSuffix(strings.TrimPrefix(good, `{"objects":{`), `},"relations":[],"issues":[]}`)
	edge := `{"sourceId":"x","targetId":"x","kind":"structural","semantic":"code.implements"}`
	for name, body := range map[string]string{
		"valid":            good,
		"forward":          `{"relations":[` + edge + `],"issues":[],"objects":{` + obj + `}}`,
		"duplicate id":     strings.Replace(good, obj, obj+","+obj, 1),
		"duplicate edge":   strings.Replace(good, `"relations":[]`, `"relations":[`+edge+","+edge+`]`, 1),
		"nested duplicate": strings.Replace(good, `"file":`, `"file":"x.go","file":`, 1),
		"unknown field":    strings.Replace(good, `"kind":`, `"unexpected":1,"kind":`, 1),
		"invalid name":     strings.Replace(good, `"name":"a"`, `"name":""`, 1),
		"invalid edge":     strings.Replace(good, `"relations":[]`, `"relations":[{"sourceId":"x","targetId":"x","kind":"call"}]`, 1),
		"bad issue":        strings.Replace(good, `"issues":[]`, `"issues":[{"reason":"dynamic"}]`, 1),
		"crash":            "crash",
		"trailing":         good + good,
		"bad schema":       "{}",
		"duplicate":        strings.Replace(good, `"objects"`, `"objects":{},"objects"`, 1),
		"cycle":            strings.Replace(good, `"name":`, `"parentId":"x","name":`, 1),
		"surrogate":        strings.Replace(good, "[0,1]", "[0,2]", 1),
		"outside":          strings.Replace(good, "x.go", "../x.go", 1),
		"dangling":         strings.Replace(good, `"relations":[]`, `"relations":[{"sourceId":"x","targetId":"missing","kind":"structural","semantic":"code.implements"}]`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("CODEGRAPH_TEST_RESPONSE", body)
			var out bytes.Buffer
			failure := runFixture(exe, []contract.Request{req}, &out)
			if name == "valid" || name == "forward" {
				var data contract.Graph
				if failure != nil || json.Unmarshal(out.Bytes(), &data) != nil || data.Objects["x"] == nil || *data.Objects["x"].Name != "a" {
					t.Fatal(failure)
				}
				return
			}
			code := "invalid_graph"
			if name == "crash" {
				code = "analysis_failed"
			}
			if out.Len() != 0 || failure == nil || failure.Code != code || strings.Contains(failure.Message, "sensitive") {
				t.Fatal(failure)
			}
		})
	}
}

func TestRejectOutOfScopeResults(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"run.go", "save.go"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("Save"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	req := contract.Request{Protocol: contract.Protocol, ProjectRoot: root, Files: contract.FileList{"run.go"}}
	const site = `{"file":"save.go","start":[0,0],"end":[0,4]}`
	const obj = `{"language":"go","category":"callable","kind":"function","name":"Save","declarations":[` + site + `]`
	const stub = obj + `,"extensions":{"code.declaration_only":true}}`
	for name, body := range map[string]string{
		"expanded": `{"objects":{"x":` + obj + `}},"relations":[],"issues":[]}`,
		"call":     `{"objects":{"x":` + stub + `},"relations":[{"sourceId":"x","targetId":"x","kind":"call","site":` + site + `}],"issues":[]}`,
		"issue":    `{"objects":{"x":` + stub + `},"relations":[],"issues":[{"sourceId":"x","kind":"call","site":` + site + `,"reason":"dynamic","message":"unknown"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("CODEGRAPH_TEST_RESPONSE", body)
			var out bytes.Buffer
			err := runFixture(exe, []contract.Request{req}, &out)
			if err == nil || err.Code != "invalid_graph" || out.Len() != 0 {
				t.Fatal("unexpected result outside the requested files", err)
			}
		})
	}
}

func TestRejectCrossProjectReferenceBeforeDelivery(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEGRAPH_TEST_RESPONSE", "mixed")
	root := t.TempDir()
	requests := []contract.Request{
		{Protocol: 1, ProjectRoot: root, Project: contract.Project{Root: "first"}},
		{Protocol: 1, ProjectRoot: root, Project: contract.Project{Root: "second"}},
	}
	var out bytes.Buffer
	failure := runFixture(exe, requests, &out)
	if failure == nil || failure.Code != "invalid_graph" || out.Len() != 0 {
		t.Fatalf("failure=%v, stdout=%d bytes", failure, out.Len())
	}
}

func TestLargeAnalyzerResponse(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEGRAPH_TEST_RESPONSE", "large")
	root := t.TempDir()
	failure := runFixture(exe, []contract.Request{{Protocol: contract.Protocol, ProjectRoot: root}}, io.Discard)
	if failure != nil {
		t.Fatalf("valid response over 64 MiB was rejected: %v", failure)
	}
}

func runFixture(exe string, requests []contract.Request, out io.Writer) *contract.Failure {
	var tasks []task
	for _, req := range requests {
		tasks = append(tasks, task{path: exe, req: req, stage: "analysis"})
	}
	return build(context.Background(), tasks, defaultTimeout, out)
}
