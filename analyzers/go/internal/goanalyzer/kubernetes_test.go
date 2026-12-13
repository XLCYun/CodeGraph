package goanalyzer_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/XLCYun/CodeGraph/analyzers/go/internal/goanalyzer"
	"github.com/XLCYun/CodeGraph/internal/contract"
	"github.com/XLCYun/CodeGraph/schema"
)

// The fixture is never fetched or modified by this test. Target the same
// platform even when running the test executable on a different host.
func kubernetes(t *testing.T) contract.Request {
	t.Helper()
	path := os.Getenv("CODEGRAPH_KUBERNETES_ROOT")
	if path == "" {
		t.Skip("set CODEGRAPH_KUBERNETES_ROOT to the v1.32.0 checkout")
	}
	root, err := filepath.EvalSymlinks(path)
	if err != nil || !filepath.IsAbs(root) {
		t.Fatal("expected an absolute Kubernetes checkout path")
	}
	t.Setenv("GOOS", "linux")
	t.Setenv("GOARCH", "amd64")
	return contract.Request{Protocol: contract.Protocol, ProjectRoot: root, Project: contract.Project{Root: ".", Language: "go", ProjectFile: "go.work"}}
}

func TestKubernetesFiles(t *testing.T) {
	req := kubernetes(t)
	paths, failure := goanalyzer.SourceFiles(context.Background(), req)
	if failure != nil {
		t.Fatal(failure)
	}
	sort.Strings(paths)
	// Sorted, unique project-relative paths from the independent go list
	// baseline in proposals/go-analyzer/kubernetes.md, one LF per path.
	got := fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(paths, "\n")+"\n")))
	t.Logf("files=%d sha256=%s", len(paths), got)
	if len(paths) != 8017 || got != "2d33997475ff07c0013a34f816f5de6a98666d3f83e0e3c45a85e9b8c6db39cf" {
		t.Fatal("file set differs from the pinned baseline")
	}
}

func TestKubernetesBindings(t *testing.T) {
	req := kubernetes(t)
	g, failure := goanalyzer.Build(context.Background(), req,
		"./staging/src/k8s.io/sample-controller/...",
		"./staging/src/k8s.io/client-go/util/workqueue",
		"./staging/src/k8s.io/client-go/listers/apps/v1",
		"./staging/src/k8s.io/client-go/kubernetes/typed/apps/v1",
		"./staging/src/k8s.io/client-go/kubernetes")
	if failure != nil {
		t.Fatal(failure)
	}
	graph, data := checkKubernetesGraph(t, req, g)
	const foo = "staging/src/k8s.io/sample-controller/pkg/generated/listers/samplecontroller/v1alpha1/foo.go"
	var value, iface, pointer string
	for id, o := range graph.Objects {
		if len(o.Declarations) == 0 || o.Declarations[0].File != foo || o.Name == nil {
			continue
		}
		switch *o.Name {
		case "fooLister":
			value = id
		case "FooLister":
			iface = id
		}
	}
	for _, r := range graph.Relations {
		if r.Semantic == "go.element_type" && r.TargetID == value {
			pointer = r.SourceID
		}
	}
	var count int
	for _, r := range graph.Relations {
		if r.Semantic == "code.implements" && r.TargetID == iface {
			if r.SourceID == value {
				t.Error("value incorrectly implements FooLister")
			}
			if r.SourceID == pointer {
				count++
			}
		}
	}
	if count != 1 {
		t.Errorf("expected one *fooLister implementation, got %d", count)
	}
	if output := os.Getenv("CODEGRAPH_KUBERNETES_GRAPH"); output != "" && !t.Failed() {
		if err := os.WriteFile(output, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestKubernetesSelectedFile(t *testing.T) {
	req := kubernetes(t)
	const file = "staging/src/k8s.io/sample-controller/controller.go"
	req.Files = contract.FileList{file}
	names, failure := goanalyzer.SourceFiles(context.Background(), req)
	if failure != nil || len(names) != 1 || names[0] != file {
		t.Fatalf("incorrect selection %v: %v", names, failure)
	}
	g, failure := goanalyzer.Build(context.Background(), req)
	if failure != nil {
		t.Fatal(failure)
	}
	graph, _ := checkKubernetesGraph(t, req, g)
	for _, obj := range graph.Objects {
		for _, d := range obj.Declarations {
			if (d.File != file) != (obj.Extensions["code.declaration_only"] == true) {
				t.Fatalf("unexpected declaration scope: %+v", obj)
			}
		}
	}
	for _, edge := range graph.Relations {
		if edge.Site != nil && edge.Site.File != file {
			t.Fatalf("unexpected reference outside selection: %+v", edge)
		}
	}
	for _, issue := range graph.Issues {
		if issue.Site != nil && issue.Site.File != file {
			t.Fatalf("unexpected diagnostic outside selection: %+v", issue)
		}
	}
}

func checkKubernetesGraph(t *testing.T, req contract.Request, g *contract.Graph) (*contract.Graph, []byte) {
	t.Helper()
	raw, err := os.ReadFile("../../../../proposals/go-analyzer/kubernetes.calls.json")
	if err != nil {
		t.Fatal(err)
	}
	var expected struct {
		Calls []struct {
			Name              string
			Site, Declaration contract.Location
		}
	}
	if err = json.Unmarshal(raw, &expected); err != nil || len(expected.Calls) != 15 {
		t.Fatal("invalid baseline", err)
	}
	data, err := json.Marshal(g)
	if err != nil {
		t.Fatal(err)
	}
	var graph contract.Graph
	if err = schema.Decode("codegraph", data, &graph); err != nil {
		t.Fatal(err)
	}
	if !graph.Check(req.ProjectRoot) {
		t.Fatal("invalid graph references or source positions")
	}
	reasons := map[string]int{}
	for _, issue := range graph.Issues {
		reasons[issue.Reason]++
		if issue.Reason == "missing_context" {
			t.Errorf("missing project context: %+v", issue)
		}
	}
	t.Logf("objects=%d relations=%d bytes=%d issues=%v", len(graph.Objects), len(graph.Relations), len(data), reasons)
	for _, want := range expected.Calls {
		var targets []*contract.Object
		for _, r := range graph.Relations {
			if r.Kind == "call" && *r.Site == want.Site {
				targets = append(targets, graph.Objects[r.TargetID])
			}
		}
		if len(targets) != 1 {
			t.Errorf("%s at %v has %d targets", want.Name, want.Site, len(targets))
			continue
		}
		target := targets[0]
		found := false
		for _, d := range target.Declarations {
			if d.File == want.Declaration.File && d.Range == want.Declaration.Range {
				found = true
			}
		}
		if !found || target.Name == nil || *target.Name != want.Name {
			t.Errorf("%s at %v: wrong target %+v", want.Name, want.Site.Start, target)
		}
	}
	return &graph, data
}
