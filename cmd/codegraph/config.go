package main

import (
	"errors"
	"io/fs"
	"maps"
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
				if errors.Is(err, errEntry) {
					return nil, invalid
				}
				return nil, unreadable
			}
		}
	} else {
		for _, p := range config.Projects {
			rel, ok := contract.Within(root, filepath.Join(root, p.Root))
			if !ok || !contract.NormalizedPath(rel) {
				return nil, invalid
			}
			p.Root = rel
			match := -1
			var candidate contract.Project
			for i, g := range groups {
				if p.Language != "" && !slices.Contains(g.spec.Languages, p.Language) {
					continue
				}
				entry, err := g.entry(p)
				if err != nil {
					return nil, invalid
				}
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
			groups[match].addConfigured(candidate)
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

// Collapse equivalent spellings before installation, even when the planner
// is unavailable. Only the planner can compare different environment paths.
func (g *candidates) addConfigured(p contract.Project) {
	for _, prev := range g.input.Projects {
		if prev.Root == p.Root && prev.ProjectFile == p.ProjectFile && prev.Language == p.Language &&
			prev.BuildSystem == p.BuildSystem && maps.Equal(prev.Environment, p.Environment) {
			return
		}
	}
	p.CallerEnvironment = callerEnvironment(p.Environment)
	g.input.Projects = append(g.input.Projects, p)
}

var errEntry = errors.New("invalid project entry")

func (g candidates) entry(p contract.Project) (string, error) {
	for _, marker := range g.spec.Markers {
		if p.ProjectFile != "" && p.ProjectFile != marker {
			continue
		}
		if p.BuildSystem != "" && !slices.Contains(g.spec.BuildSystems[p.BuildSystem], marker) {
			continue
		}
		path := filepath.Join(g.input.ProjectRoot, p.Root, marker)
		// Only an absent marker permits falling back to a lower priority one.
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return "", errEntry
		}
		if _, ok := contract.Within(g.input.ProjectRoot, path); !ok {
			return "", errEntry
		}
		if fi, err := os.Stat(path); err != nil || !fi.Mode().IsRegular() {
			return "", errEntry
		}
		return marker, nil
	}
	return "", nil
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
		p := contract.Project{Root: filepath.ToSlash(rel), Language: g.spec.Languages[0]}
		file, err := g.entry(p)
		if err != nil {
			return err
		}
		if file != "" {
			if !contract.NormalizedPath(p.Root) {
				return errEntry
			}
			p.ProjectFile = file
			g.input.Projects = append(g.input.Projects, p)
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
	paths, ok := contract.SourceFiles(root, files)
	if !ok {
		return invalid
	}
	for _, rel := range paths {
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
