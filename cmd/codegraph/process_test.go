package main

import (
	"context"
	"encoding/json"
	"fmt"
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
		if response == "crash" {
			fmt.Fprint(os.Stdout, "{")
			fmt.Fprintln(os.Stderr, "sensitive debug output")
			os.Exit(1)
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
	for name, body := range map[string]string{
		"valid":      good,
		"crash":      "crash",
		"trailing":   good + good,
		"bad schema": "{}",
		"duplicate":  strings.Replace(good, `"objects"`, `"objects":{},"objects"`, 1),
		"cycle":      strings.Replace(good, `"name":`, `"parentId":"x","name":`, 1),
		"surrogate":  strings.Replace(good, "[0,1]", "[0,2]", 1),
		"outside":    strings.Replace(good, "x.go", "../x.go", 1),
		"dangling":   strings.Replace(good, `"relations":[]`, `"relations":[{"sourceId":"x","targetId":"missing","kind":"structural","semantic":"code.implements"}]`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("CODEGRAPH_TEST_RESPONSE", body)
			data, failure := analyze(context.Background(), exe, req)
			if name == "valid" {
				if failure != nil || data == nil || data.Objects["x"] == nil || *data.Objects["x"].Name != "a" {
					t.Fatal(failure)
				}
				return
			}
			code := "invalid_graph"
			if name == "crash" {
				code = "analysis_failed"
			}
			if data != nil || failure == nil || failure.Code != code || strings.Contains(failure.Message, "sensitive") {
				t.Fatal(failure)
			}
		})
	}
}
