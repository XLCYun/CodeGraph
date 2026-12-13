package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/XLCYun/CodeGraph/internal/contract"
	"github.com/XLCYun/CodeGraph/internal/pack"
	"github.com/XLCYun/CodeGraph/schema"
)

// One candidate set per executable. Only its planner can turn those
// candidates into actual projects and decide which files belong together.
type candidates struct {
	spec  pack.Spec
	input contract.PlanRequest
}

func configure(o options, registry pack.Registry) ([]candidates, *contract.Failure) {
	unreadable := contract.Fail("unreadable_root", "项目根目录不存在或不可读。")
	invalid := contract.Fail("invalid_configuration", "请检查项目配置、入口文件或语言注册信息。")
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

	groups := make([]candidates, len(registry.Packs))
	for i, s := range registry.Packs {
		groups[i] = candidates{s, contract.PlanRequest{Protocol: contract.Protocol, Operation: "plan", ProjectRoot: root}}
	}
	if len(config.Projects) == 0 {
		for i := range groups {
			if err := groups[i].discover(); err != nil {
				return nil, unreadable
			}
		}
	} else {
		for _, p := range config.Projects {
			rel, ok := contract.Within(root, filepath.Join(root, p.Root))
			if !ok {
				return nil, invalid
			}
			p.Root = rel
			match := -1
			var candidate contract.Project
			for i, g := range groups {
				if p.Language != "" && !slices.Contains(g.spec.Languages, p.Language) {
					continue
				}
				entry := g.entry(rel, p.ProjectFile)
				if entry == "" {
					continue
				}
				if match >= 0 {
					return nil, invalid
				}
				candidate = p
				candidate.ProjectFile = entry
				if candidate.Language == "" {
					candidate.Language = g.spec.Languages[0]
				}
				match = i
			}
			if match < 0 {
				return nil, invalid
			}
			in := &groups[match].input
			in.Projects = append(in.Projects, candidate)
		}
	}
	if failure := routeFiles(root, groups, o.files); failure != nil {
		return nil, failure
	}
	var selected []candidates
	for _, g := range groups {
		if len(g.input.Projects) > 0 && (o.files == nil || len(g.input.Files) > 0) {
			selected = append(selected, g)
		}
	}
	if len(selected) == 0 {
		return nil, contract.Fail("analysis_failed", "未发现已注册语言的项目入口。")
	}
	return selected, nil
}

func (g candidates) entry(dir, explicit string) string {
	for _, marker := range g.spec.Markers {
		if explicit != "" && explicit != marker {
			continue
		}
		path := filepath.Join(g.input.ProjectRoot, dir, marker)
		if fi, err := os.Stat(path); err == nil && fi.Mode().IsRegular() {
			if _, ok := contract.Within(g.input.ProjectRoot, path); ok {
				return marker
			}
		}
	}
	return ""
}

// A stop marker affects only its pack. Other languages can have projects
// below a workspace that this planner covers in a single pass.
func (g *candidates) discover() error {
	root := g.input.ProjectRoot
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			return nil
		}
		if path != root {
			if slices.Contains(g.spec.SkipDirectories, d.Name()) {
				return filepath.SkipDir
			}
			for _, prefix := range g.spec.SkipPrefixes {
				if strings.HasPrefix(d.Name(), prefix) {
					return filepath.SkipDir
				}
			}
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if file := g.entry(rel, ""); file != "" {
			g.input.Projects = append(g.input.Projects, contract.Project{Root: filepath.ToSlash(rel), Language: g.spec.Languages[0], ProjectFile: file})
			if file == g.spec.StopAt {
				return filepath.SkipDir
			}
		}
		return nil
	})
}

// Match file hints only against candidates actually in scope. The selected
// planner must still authorize every file against its own project model.
func routeFiles(root string, groups []candidates, files []string) *contract.Failure {
	invalid := contract.Fail("invalid_request", "指定文件必须位于项目内并匹配唯一的语言支持包。")
	seen := map[string]bool{}
	for _, name := range files {
		name = filepath.ToSlash(name)
		if !filepath.IsLocal(name) || strings.Contains("/"+name+"/", "/../") || strings.ContainsAny(name, "\\\x00") {
			return invalid
		}
		rel, ok := contract.Within(root, filepath.Join(root, name))
		if !ok {
			return invalid
		}
		if seen[rel] {
			continue
		}
		seen[rel] = true
		if info, err := os.Stat(filepath.Join(root, rel)); err != nil || !info.Mode().IsRegular() {
			return invalid
		}
		match := -1
		for i, g := range groups {
			if len(g.input.Projects) == 0 {
				continue
			}
			for _, suffix := range g.spec.Suffixes {
				if !strings.HasSuffix(rel, suffix) {
					continue
				}
				if match >= 0 {
					return invalid
				}
				match = i
				break
			}
		}
		if match < 0 {
			return invalid
		}
		groups[match].input.Files = append(groups[match].input.Files, rel)
	}
	return nil
}
