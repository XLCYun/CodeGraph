package main

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"

	"github.com/XLCYun/CodeGraph/internal/contract"
	"github.com/XLCYun/CodeGraph/schema"
)

var envRef = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z_0-9]*)\}`)

func configure(o options) (contract.Request, *contract.Failure) {
	var req contract.Request
	unreadable := contract.Fail("unreadable_root", "项目根目录不存在或不可读。")
	invalid := contract.Fail("invalid_configuration", "请检查配置文件、项目入口和环境字段。")
	root, err := filepath.Abs(o.root)
	if err != nil {
		return req, unreadable
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return req, unreadable
	}
	if _, err = os.ReadDir(root); err != nil {
		return req, unreadable
	}
	file := o.config
	if file == "" {
		file = "codegraph.json"
	}
	if !filepath.IsAbs(file) {
		file = filepath.Join(root, file)
	}
	var config struct {
		Projects []contract.Project `json:"projects"`
	}
	data, err := os.ReadFile(file)
	if err != nil {
		if o.config != "" || !errors.Is(err, os.ErrNotExist) {
			return req, invalid
		}
	} else if schema.Decode("configuration", data, &config) != nil {
		return req, invalid
	}
	p := contract.Project{Root: "."}
	if len(config.Projects) > 1 {
		return req, contract.Fail("invalid_configuration", "当前版本每次支持一个 Go 项目。")
	}
	if len(config.Projects) == 1 {
		p = config.Projects[0]
	}
	if p.Language != "" && p.Language != "go" || p.BuildSystem != "" && p.BuildSystem != "go" || p.ProjectFile != "" && p.ProjectFile != "go.mod" {
		return req, contract.Fail("invalid_configuration", "当前版本仅支持 go.mod 项目。")
	}
	dir := filepath.Join(root, p.Root)
	rel, ok := contract.Within(root, dir)
	if !ok {
		return req, invalid
	}
	p.Root = rel
	if p.ProjectFile == "" {
		if _, err := os.Stat(filepath.Join(dir, "go.work")); err == nil {
			return req, contract.Fail("analysis_failed", "暂未支持 go.work。请显式指定独立的 go.mod。")
		}
	}
	if _, ok := contract.Within(root, filepath.Join(dir, "go.mod")); !ok {
		if len(config.Projects) > 0 {
			return req, invalid
		}
		return req, contract.Fail("analysis_failed", "未发现可分析的 go.mod。")
	}
	p.Language = "go"
	p.ProjectFile = "go.mod"
	for key, value := range p.Environment {
		if key != "goRoot" && key != "goModCache" {
			return req, invalid
		}
		missing := false
		value = envRef.ReplaceAllStringFunc(value, func(ref string) string {
			v := os.Getenv(ref[2 : len(ref)-1])
			if v == "" {
				missing = true
			}
			return v
		})
		if !filepath.IsAbs(value) {
			value = filepath.Join(dir, value)
		}
		if fi, err := os.Stat(value); missing || err != nil || !fi.IsDir() {
			return req, contract.Fail("analysis_failed", "指定的 Go 环境不可用。")
		}
		p.Environment[key] = value
	}
	return contract.Request{Protocol: contract.Protocol, ProjectRoot: root, Project: p}, nil
}
