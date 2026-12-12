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

func Build(ctx context.Context, req contract.Request) (*contract.Graph, *contract.Failure) {
	p := req.Project
	dir := filepath.Join(req.ProjectRoot, p.Root)
	if _, ok := contract.Within(req.ProjectRoot, filepath.Join(dir, "go.mod")); !ok {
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
	failed := contract.Fail("analysis_failed", "无法加载 Go 模块，请检查本机 SDK、go.mod 和已准备的依赖。")
	if err != nil {
		return nil, failed
	}
	defer os.RemoveAll(tmp)
	for _, name := range []string{"go.mod", "go.sum"} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if name == "go.sum" && os.IsNotExist(err) {
			continue
		}
		if err != nil || os.WriteFile(filepath.Join(tmp, name), data, 0600) != nil {
			return nil, failed
		}
	}
	cfg := &packages.Config{Context: ctx, Dir: dir, Env: env, Mode: packages.LoadSyntax | packages.NeedModule,
		BuildFlags: []string{"-mod=readonly", "-modfile=" + filepath.Join(tmp, "go.mod"), "-buildvcs=false"}}
	pkgs, err := packages.Load(cfg, "./...")
	if err != nil || len(pkgs) == 0 {
		return nil, failed
	}
	g := newGraph()
	var files []*source
	partial := false
	for _, pkg := range pkgs {
		if len(pkg.Syntax) == 0 || pkg.TypesInfo == nil || pkg.Types == nil || pkg.Name == "" {
			partial = true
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
	for _, pkg := range pkgs {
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
	}
	if partial || g.missingContext {
		p.Environment = nil
		g.Issues = append(g.Issues, contract.Issue{Project: &p, Stage: "analysis", Coverage: "partial", Reason: "missing_context",
			Message: "部分包或类型信息不可用，请检查源码、依赖和构建条件。"})
	}
	return &g.Graph, nil
}
