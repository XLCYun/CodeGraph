package main

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/XLCYun/CodeGraph/internal/contract"
	"github.com/XLCYun/CodeGraph/internal/goproject"
	"github.com/XLCYun/CodeGraph/schema"
)

var envRef = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z_0-9]*)\}`)

func configure(o options) ([]contract.Request, *contract.Failure) {
	unreadable := contract.Fail("unreadable_root", "项目根目录不存在或不可读。")
	invalid := contract.Fail("invalid_configuration", "请检查配置文件、项目入口和环境字段。")
	root, err := filepath.Abs(o.root)
	if err != nil {
		return nil, unreadable
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return nil, unreadable
	}
	if _, err = os.ReadDir(root); err != nil {
		return nil, unreadable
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
			return nil, invalid
		}
	} else if schema.Decode("configuration", data, &config) != nil {
		return nil, invalid
	}
	if len(config.Projects) == 0 {
		config.Projects, err = discover(root)
		if err != nil {
			return nil, unreadable
		}
		if len(config.Projects) == 0 {
			return nil, contract.Fail("analysis_failed", "未发现可分析的 go.mod 或 go.work。")
		}
	}
	var requests []contract.Request
	seen := map[string]contract.Project{}
	for _, p := range config.Projects {
		if p.Language != "" && p.Language != "go" || p.BuildSystem != "" && p.BuildSystem != "go" ||
			p.ProjectFile != "" && p.ProjectFile != "go.mod" && p.ProjectFile != "go.work" {
			return nil, contract.Fail("invalid_configuration", "当前支持 Go 的 go.mod 和 go.work 项目。")
		}
		dir := filepath.Join(root, p.Root)
		rel, ok := contract.Within(root, dir)
		if !ok {
			return nil, invalid
		}
		p.Root, p.Language = rel, "go"
		if p.ProjectFile == "" {
			p.ProjectFile = entry(dir)
		}
		path := filepath.Join(dir, p.ProjectFile)
		name, ok := contract.Within(root, path)
		if fi, err := os.Stat(path); !ok || err != nil || !fi.Mode().IsRegular() {
			return nil, invalid
		}
		for key := range p.Environment {
			if key != "goRoot" && key != "goModCache" {
				return nil, invalid
			}
		}
		if old, ok := seen[name]; ok {
			if !sameEnvironment(root, old, p) {
				return nil, invalid
			}
			continue
		}
		seen[name] = p
		requests = append(requests, contract.Request{Protocol: contract.Protocol, ProjectRoot: root, Project: p})
	}
	return groupWorkspaces(requests, o.files)
}

// A workspace may live next to its members rather than above them. Deduplicate
// by resolved directory only for membership, never to join symbols.
func groupWorkspaces(requests []contract.Request, files []string) ([]contract.Request, *contract.Failure) {
	if len(requests) < 2 && files == nil {
		return requests, nil
	}
	owners := map[string]contract.Project{}
	conflict := contract.Fail("invalid_configuration", "Go 模块的工作区或环境配置冲突，请显式选择一个入口。")
	for _, req := range requests {
		p := req.Project
		if p.ProjectFile != "go.work" {
			continue
		}
		_, members, err := goproject.Workspace(filepath.Join(req.ProjectRoot, p.Root))
		if err != nil {
			continue
		} // analyzer reports unreadable or malformed workspaces
		for _, dir := range members {
			rel, ok := contract.Within(req.ProjectRoot, dir)
			if !ok {
				continue
			}
			if other, ok := owners[rel]; ok && other.Root != p.Root {
				return nil, conflict
			}
			owners[rel] = p
		}
	}
	out := requests[:0]
	for _, req := range requests {
		p := req.Project
		if w, ok := owners[p.Root]; ok && p.ProjectFile == "go.mod" {
			if len(p.Environment) > 0 && !sameEnvironment(req.ProjectRoot, w, p) {
				return nil, conflict
			}
			continue
		}
		out = append(out, req)
	}
	if files == nil {
		return out, nil
	}
	byModule, err := goproject.FilesByModule(requests[0].ProjectRoot, files)
	if err != nil {
		return nil, err
	}
	byProject := map[string][]string{}
	for module, paths := range byModule {
		key := filepath.Join(module, "go.mod")
		if owner, ok := owners[module]; ok {
			key = filepath.Join(owner.Root, owner.ProjectFile)
		}
		byProject[key] = append(byProject[key], paths...)
	}
	selected := out[:0]
	for _, req := range out {
		key := filepath.Join(req.Project.Root, req.Project.ProjectFile)
		if paths, ok := byProject[key]; ok {
			req.Files = paths
			selected = append(selected, req)
			delete(byProject, key)
		}
	}
	if len(byProject) != 0 {
		return nil, contract.Fail("invalid_request", "指定文件不属于选定的 Go 模块或工作区。")
	}
	return selected, nil
}

func entry(dir string) string {
	for _, name := range []string{"go.work", "go.mod"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); err == nil {
			return name
		}
	}
	return ""
}

// The workspace controls its own membership. Standalone modules may contain
// additional independent modules. Never descend into dependency/tool trees.
func discover(root string) ([]contract.Project, error) {
	var out []contract.Project
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			return nil
		}
		name := d.Name()
		if path != root && (strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") ||
			name == "vendor" || name == "node_modules" || name == "testdata") {
			return filepath.SkipDir
		}
		if file := entry(path); file != "" {
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			out = append(out, contract.Project{Root: filepath.ToSlash(rel), ProjectFile: file})
			if file == "go.work" {
				return filepath.SkipDir
			}
		}
		return nil
	})
	return out, err
}

// Resolve against the declaring entry, leaving the original expression
// untouched until that entry is selected for analysis.
func environmentPath(root, entry, value string) (string, bool) {
	missing := false
	value = envRef.ReplaceAllStringFunc(value, func(ref string) string {
		v := os.Getenv(ref[2 : len(ref)-1])
		if v == "" {
			missing = true
		}
		return v
	})
	if !filepath.IsAbs(value) {
		value = filepath.Join(root, entry, value)
	}
	return value, !missing
}

func sameEnvironment(root string, a, b contract.Project) bool {
	return maps.EqualFunc(a.Environment, b.Environment, func(x, y string) bool {
		left, leftOK := environmentPath(root, a.Root, x)
		right, rightOK := environmentPath(root, b.Root, y)
		if !leftOK || !rightOK {
			// The same missing variable fails at the environment stage
			// for this entry, without blocking unrelated projects.
			return x == y
		}
		if left == right {
			return true
		}
		leftInfo, leftErr := os.Stat(left)
		rightInfo, rightErr := os.Stat(right)
		return leftErr == nil && rightErr == nil && os.SameFile(leftInfo, rightInfo)
	})
}

func resolveEnvironment(req contract.Request) *contract.Failure {
	resolved := make(map[string]string, len(req.Project.Environment))
	for key, raw := range req.Project.Environment {
		value, ok := environmentPath(req.ProjectRoot, req.Project.Root, raw)
		if fi, err := os.Stat(value); !ok || err != nil || !fi.IsDir() {
			return contract.Fail("analysis_failed", "指定的 Go 环境不可用。")
		}
		resolved[key] = value
	}
	maps.Copy(req.Project.Environment, resolved)
	return nil
}
