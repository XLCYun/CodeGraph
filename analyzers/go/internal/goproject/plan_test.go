package goproject

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/XLCYun/CodeGraph/internal/contract"
)

func TestConfigureEnvironmentIdentity(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"app/sdk", "sdk", "cache", "${LITERAL}"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for path, data := range map[string]string{
		"go.work":    "go 1.23.0\nuse ./app\n",
		"app/go.mod": "module example.org/app\ngo 1.23.0\n",
	} {
		if err := os.WriteFile(filepath.Join(root, path), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("CG_SDK", "sdk")
	t.Setenv("CG_CACHE", "${LITERAL}")
	t.Setenv("LITERAL", "unexpected")
	t.Setenv("CG_UNSET", "")
	for _, tc := range []struct {
		name, projects string
		conflict       bool
	}{
		{"different roots", `{"root":".","environment":{"goRoot":"sdk"}},
			{"root":"app","environment":{"goRoot":"sdk"}}`, true},
		{"missing member cache", `{"root":".","environment":{"goModCache":"cache"}},
			{"root":"app","environment":{"goModCache":"cache"}}`, true},
		{"same directory", `{"root":".","environment":{"goRoot":"${CG_SDK}"}},
			{"root":"app","environment":{"goRoot":"../sdk"}}`, false},
		{"duplicate entry", `{"root":"app","environment":{"goRoot":"${CG_SDK}"}},
			{"root":"app","projectFile":"go.mod","environment":{"goRoot":"./sdk"}}`, false},
		{"missing expansion", `{"root":".","environment":{"goRoot":"sdk"}},
			{"root":"app","environment":{"goRoot":"${CG_UNSET}../sdk"}}`, true},
		{"single expansion", `{"root":".","environment":{"goModCache":"${CG_CACHE}"}},
			{"root":"app","environment":{"goModCache":"../${CG_CACHE}"}}`, false},
		{"symlink", `{"root":".","environment":{"goRoot":"sdk"}},
			{"root":"app","environment":{"goRoot":"link"}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "symlink" {
				if err := os.Symlink(filepath.Join(root, "sdk"), filepath.Join(root, "app/link")); err != nil {
					t.Skipf("cannot create directory symlinks: %v", err)
				}
			}
			config := `{"projects":[` + tc.projects + `]}`
			if err := os.WriteFile(filepath.Join(root, "codegraph.json"), []byte(config), 0600); err != nil {
				t.Fatal(err)
			}
			reqs, failure := planConfig(t, root, nil)
			if tc.conflict {
				if failure == nil || failure.Code != "invalid_configuration" {
					t.Fatalf("expected an environment conflict, got %v", failure)
				}
				return
			}
			if failure != nil || len(reqs) != 1 {
				t.Fatalf("expected one entry, got %d, %v", len(reqs), failure)
			}
			if failure := ResolveEnvironment(&reqs[0]); failure != nil {
				t.Fatal(failure)
			}
		})
	}
}

func TestUnavailableEnvironmentStaysLocalToItsProject(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CG_UNSET", "")
	for path, data := range map[string]string{
		"go.work":     "go 1.23.0\nuse ./app\n",
		"app/go.mod":  "module example.org/app\ngo 1.23.0\n",
		"lib/go.mod":  "module example.org/lib\ngo 1.23.0\n",
		"lib/code.go": "package lib\n",
		"codegraph.json": `{"projects":[
			{"root":".","environment":{"goRoot":"${CG_UNSET}"}},
			{"root":"app","environment":{"goRoot":"${CG_UNSET}"}},
			{"root":"lib"}
		]}`,
	} {
		name := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	reqs, failure := planConfig(t, root, nil)
	if failure != nil || len(reqs) != 2 {
		t.Fatalf("expected two entries, got %d, %v", len(reqs), failure)
	}
	if failure = ResolveEnvironment(&reqs[0]); failure == nil || failure.Code != "analysis_failed" {
		t.Fatalf("expected a project environment failure, got %v", failure)
	}
	reqs, failure = planConfig(t, root, []string{"lib/code.go"})
	if failure != nil || len(reqs) != 1 || reqs[0].Project.Root != "lib" {
		t.Fatalf("expected only the selected project, got %v, %v", reqs, failure)
	}
}

func planConfig(t *testing.T, root string, files []string) ([]contract.Request, *contract.Failure) {
	t.Helper()
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, "codegraph.json"))
	if err != nil {
		t.Fatal(err)
	}
	input := contract.PlanRequest{Protocol: 1, Operation: "plan", ProjectRoot: root, Files: files}
	if err := json.Unmarshal(data, &input); err != nil {
		t.Fatal(err)
	}
	for i := range input.Projects {
		p := &input.Projects[i]
		p.Language = "go"
		p.ProjectFile = "go.mod"
		if p.Root == "." {
			p.ProjectFile = "go.work"
		}
	}
	plan, failure := Plan(input)
	var requests []contract.Request
	for _, job := range plan.Jobs {
		requests = append(requests, contract.Request{ProjectRoot: root, Project: input.Projects[job.ProjectIndex], Files: job.Files})
	}
	return requests, failure
}
