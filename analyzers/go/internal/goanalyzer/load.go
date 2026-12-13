// Package goanalyzer projects Go source and static bindings into a CodeGraph.
package goanalyzer

import (
	"context"
	"go/token"
	"maps"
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
	tmp, e := os.MkdirTemp("", "codegraph-go-*")
	if e != nil {
		return nil, storageFailure()
	}
	defer os.RemoveAll(tmp)
	focus, err := selectFiles(req)
	if err != nil {
		return nil, err
	}
	pkgs, err := load(ctx, req, tmp, focus, packages.NeedName|packages.NeedFiles|packages.NeedModule)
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
			if !focus.includes(path) {
				continue
			}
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

func load(ctx context.Context, req contract.Request, tmp string, focus *fileSelection, mode packages.LoadMode, selection ...string) ([]*packages.Package, *contract.Failure) {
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
	failed := contract.Fail("analysis_failed", "无法加载 Go 模块，请检查本机 SDK、项目入口和已准备的依赖。")
	cfg := &packages.Config{Context: ctx, Dir: dir, Env: env, Mode: mode,
		BuildFlags: []string{"-buildvcs=false"}}
	patterns, err := projectPatterns(cfg, req.ProjectRoot, p.ProjectFile, tmp)
	if err != nil || len(patterns) == 0 {
		return nil, failed
	}
	if focus != nil {
		patterns = focus.patterns
	} else if len(selection) > 0 {
		patterns = selection
	}
	pkgs, err := packages.Load(cfg, patterns...)
	if err != nil || len(pkgs) == 0 {
		return nil, failed
	}
	if focus != nil && !focus.covered(pkgs, mode&packages.NeedCompiledGoFiles != 0) {
		return nil, contract.Fail("invalid_request", "指定文件未被当前 Go 项目或构建条件选中。")
	}
	return pkgs, nil
}

// Build keeps a graph in memory for bounded selections such as the reference
// tests. The analyzer binary uses Stream to release each package after use.
func Build(ctx context.Context, req contract.Request, selection ...string) (*contract.Graph, *contract.Failure) {
	result := contract.Graph{Objects: map[string]*contract.Object{}, Relations: []contract.Relation{}, Issues: []contract.Issue{}}
	err := Stream(ctx, req, func(part *contract.Graph) error {
		maps.Copy(result.Objects, part.Objects)
		result.Relations = append(result.Relations, part.Relations...)
		result.Issues = append(result.Issues, part.Issues...)
		return nil
	}, selection...)
	if err != nil {
		return nil, err
	}
	return &result, nil
}

func storageFailure() *contract.Failure {
	return contract.Fail("analysis_failed", "无法暂存构图结果，请检查临时目录和可用空间。")
}

// Stream retains one shared package identity per import graph. Check dependencies
// first so all cross-package references can use their original declarations.
func Stream(ctx context.Context, req contract.Request, emit func(*contract.Graph) error, selection ...string) *contract.Failure {
	tmp, err := os.MkdirTemp("", "codegraph-go-*")
	if err != nil {
		return storageFailure()
	}
	defer os.RemoveAll(tmp)
	const mode = packages.NeedName | packages.NeedFiles | packages.NeedCompiledGoFiles | packages.NeedImports | packages.NeedDeps | packages.NeedModule | packages.NeedTypesSizes
	focus, failure := selectFiles(req)
	if failure != nil {
		return failure
	}
	pkgs, failure := load(ctx, req, tmp, focus, mode, selection...)
	if failure != nil {
		return failure
	}
	roots := make(map[*packages.Package]bool, len(pkgs))
	for _, p := range pkgs {
		roots[p] = true
	}
	failed := contract.Fail("analysis_failed", "项目没有可用的 Go 包或源码不可读取。")
	g := newGraph()
	fset := token.NewFileSet()
	g.selection = focus
	if focus != nil {
		focus.fset = fset
	}
	reported := map[string]bool{}
	count := 0
	packages.Visit(pkgs, func(*packages.Package) bool { return failure == nil }, func(pkg *packages.Package) {
		if failure != nil {
			return
		}
		if ctx.Err() != nil {
			failure = failed
			return
		}
		isRoot := roots[pkg]
		g.checkPackage(pkg, fset, isRoot)
		// A dependency may still export usable declarations after a type
		// error. Propagate gaps through external imports to their first
		// project consumer, without discarding proven bindings or marking
		// unrelated workspace members as incomplete.
		for path, dep := range pkg.Imports {
			if !roots[dep] && (dep.IllTyped || dep.Types == nil) && focus.needsImport(pkg, path) {
				if isRoot {
					g.missingContext[pkg.Types] = true
				}
				pkg.IllTyped = true
				break
			}
		}
		if !isRoot {
			return
		}
		if len(pkg.Syntax) > 0 && pkg.TypesInfo != nil && pkg.Types != nil && pkg.Name != "" {
			if err := g.project(req.ProjectRoot, pkg); err != nil || focus != nil && focus.err != nil {
				failure = failed
				return
			}
			count++
		}
		if g.incomplete(pkg) {
			scope := req.Project.Scope()
			if scope.ProjectFile == "go.work" && pkg.Module != nil && pkg.Module.Dir != "" {
				if rel, ok := contract.Within(req.ProjectRoot, pkg.Module.Dir); ok {
					scope.Root = rel
					scope.ProjectFile = "go.mod"
				}
			}
			key := filepath.Join(scope.Root, scope.ProjectFile)
			if !reported[key] {
				reported[key] = true
				issue := contract.Issue{Project: scope, Stage: "analysis", Coverage: "partial", Reason: "missing_context"}
				issue.Message = issue.PublicMessage()
				g.Issues = append(g.Issues, issue)
			}
		}
		if err := emit(&g.Graph); err != nil {
			failure = storageFailure()
			return
		}
		g.Graph = contract.Graph{Objects: map[string]*contract.Object{}}
		pkg.Syntax, pkg.TypesInfo, pkg.TypeErrors = nil, nil, nil
		if focus != nil {
			clear(focus.sources)
		}
		clear(g.typeErrors)
		clear(g.reported)
	})
	if failure != nil {
		return failure
	}
	if count == 0 {
		return failed
	}
	return nil
}

func (g *graph) project(root string, pkg *packages.Package) error {
	for _, e := range pkg.TypeErrors {
		g.typeErrors[e.Pos] = true
	}
	files := make([]*source, 0, len(pkg.Syntax))
	for _, tree := range pkg.Syntax {
		f, err := g.source(root, pkg, tree)
		if err != nil {
			return err
		}
		files = append(files, f)
		f.types()
	}
	for _, f := range files {
		f.declarations()
	}
	for _, f := range files {
		f.bindings()
	}
	return nil
}

func (g *graph) incomplete(pkg *packages.Package) bool {
	if len(pkg.Syntax) == 0 && len(pkg.CompiledGoFiles) > 0 || g.missingContext[pkg.Types] {
		return true
	}
	for _, e := range pkg.Errors {
		if !g.reported[e.Pos] {
			return true
		}
	}
	return false
}
