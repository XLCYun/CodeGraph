// Package goanalyzer projects Go source and static bindings into a CodeGraph.
package goanalyzer

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/XLCYun/CodeGraph/internal/contract"
	"golang.org/x/tools/go/packages"
)

// SourceFiles returns the Go loader's ordinary source set for coverage checks.
// Inventory does not require parsing or type checking the entire workspace.
func SourceFiles(ctx context.Context, req contract.Request) ([]string, *contract.Failure) {
	pkgs, err := load(ctx, req, packages.NeedName|packages.NeedFiles|packages.NeedModule)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var files []string
	for _, pkg := range pkgs {
		if len(pkg.Errors) > 0 {
			return nil, contract.Fail("analysis_failed", "无法获得完整的 Go 文件清单。")
		}
		for _, path := range pkg.GoFiles {
			rel, ok := contract.Within(req.ProjectRoot, path)
			if !ok {
				return nil, contract.Fail("analysis_failed", "包文件超出分析范围。")
			}
			if !seen[rel] {
				files = append(files, rel)
				seen[rel] = true
			}
		}
	}
	return files, nil
}

func load(ctx context.Context, req contract.Request, mode packages.LoadMode, selection ...string) ([]*packages.Package, *contract.Failure) {
	p := req.Project
	dir := filepath.Join(req.ProjectRoot, p.Root)
	if _, ok := contract.Within(req.ProjectRoot, filepath.Join(dir, p.ProjectFile)); !ok {
		return nil, contract.Fail("invalid_configuration", "Go 项目入口不可用。")
	}
	// Never execute a program selected by a repository. goRoot can assert the
	// SDK chosen by the caller's PATH, not replace it.
	env := append(os.Environ(), "GOTOOLCHAIN=local", "GOWORK=off", "GOENV=off", "GOFLAGS=",
		"GOPACKAGESDRIVER=off", "GOPROXY=off", "GONOPROXY=none", "GOVCS=*:off", "GOSUMDB=off",
		"GOPRIVATE=", "CGO_ENABLED=0", "GO111MODULE=on")
	if cache := p.Environment["goModCache"]; cache != "" {
		env = append(env, "GOMODCACHE="+cache)
	}
	if root := p.Environment["goRoot"]; root != "" {
		cmd := exec.CommandContext(ctx, "go", "env", "GOROOT")
		cmd.Env = env
		data, err := cmd.Output()
		a, e1 := os.Stat(root)
		b, e2 := os.Stat(strings.TrimSpace(string(data)))
		if err != nil || e1 != nil || e2 != nil || !os.SameFile(a, b) {
			return nil, contract.Fail("analysis_failed", "请在 PATH 中选择与 goRoot 匹配的 Go SDK。")
		}
	}
	// Even a readonly module query may update sums. Give it private copies.
	tmp, err := os.MkdirTemp("", "codegraph-go-*")
	failed := contract.Fail("analysis_failed", "无法加载 Go 模块，请检查本机 SDK、项目入口和已准备的依赖。")
	if err != nil {
		return nil, failed
	}
	defer os.RemoveAll(tmp)
	cfg := &packages.Config{Context: ctx, Dir: dir, Env: env, Mode: mode,
		BuildFlags: []string{"-buildvcs=false"}}
	patterns, err := projectPatterns(cfg, req.ProjectRoot, p.ProjectFile, tmp)
	if err != nil || len(patterns) == 0 {
		return nil, failed
	}
	if len(selection) > 0 {
		patterns = selection
	}
	pkgs, err := packages.Load(cfg, patterns...)
	if err != nil || len(pkgs) == 0 {
		return nil, failed
	}
	return pkgs, nil
}

// Build uses all discovered package roots in production. The optional
// selection lets offline regression runs project a bounded set of packages
// while retaining the complete module and workspace context.
func Build(ctx context.Context, req contract.Request, selection ...string) (*contract.Graph, *contract.Failure) {
	pkgs, failure := load(ctx, req, packages.LoadSyntax|packages.NeedModule, selection...)
	if failure != nil {
		return nil, failure
	}
	failed := contract.Fail("analysis_failed", "项目没有可用的 Go 包或源码不可读取。")
	g := newGraph()
	var files []*source
	unavailable := map[*packages.Package]bool{}
	for _, pkg := range pkgs {
		if len(pkg.Syntax) == 0 || pkg.TypesInfo == nil || pkg.Types == nil || pkg.Name == "" {
			// Packages with only test files are intentionally outside this load.
			unavailable[pkg] = len(pkg.Errors) > 0 || len(pkg.CompiledGoFiles) > 0
			continue
		}
		for _, e := range pkg.TypeErrors {
			g.typeErrors[e.Pos] = true
		}
		for _, tree := range pkg.Syntax {
			f, err := g.source(req.ProjectRoot, pkg, tree)
			if err != nil {
				return nil, failed
			}
			files = append(files, f)
			f.types()
		}
	}
	if len(files) == 0 {
		return nil, failed
	}
	for _, f := range files {
		f.declarations()
	}
	for _, f := range files {
		f.bindings()
	}
	reported := map[string]bool{}
	for _, pkg := range pkgs {
		partial := unavailable[pkg] || g.missingContext[pkg.Types]
		for _, e := range pkg.Errors {
			// go list -export can repeat a type diagnostic as a package log.
			// Keep the precise go/types diagnostic instead of counting it twice.
			if e.Kind == packages.ListError && e.Pos == "" && len(pkg.TypeErrors) > 0 && strings.HasPrefix(e.Msg, "# "+pkg.PkgPath+"\n") {
				continue
			}
			if !g.reported[e.Pos] {
				partial = true
			}
		}
		if !partial {
			continue
		}
		scope := req.Project.Scope()
		if scope.ProjectFile == "go.work" && pkg.Module != nil && pkg.Module.Dir != "" {
			if rel, ok := contract.Within(req.ProjectRoot, pkg.Module.Dir); ok {
				scope.Root = rel
				scope.ProjectFile = "go.mod"
			}
		}
		key := filepath.Join(scope.Root, scope.ProjectFile)
		if reported[key] {
			continue
		}
		reported[key] = true
		g.Issues = append(g.Issues, contract.Issue{Project: scope, Stage: "analysis", Coverage: "partial", Reason: "missing_context",
			Message: "部分包或类型信息不可用，请检查源码、依赖和构建条件。"})
	}
	return &g.Graph, nil
}
