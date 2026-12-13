package goproject

import (
	"maps"
	"os"
	"path/filepath"
	"regexp"

	"github.com/XLCYun/CodeGraph/internal/contract"
)

var envRef = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z_0-9]*)\}`)

func Validate(root string, p contract.Project) *contract.Failure {
	invalid := contract.Fail("invalid_configuration", "Go 项目入口或环境字段无效。")
	if !filepath.IsAbs(root) || !filepath.IsLocal(p.Root) || p.Language != "go" ||
		p.BuildSystem != "" && p.BuildSystem != "go" ||
		p.ProjectFile != "go.mod" && p.ProjectFile != "go.work" {
		return invalid
	}
	path := filepath.Join(root, p.Root, p.ProjectFile)
	if _, ok := contract.Within(root, path); !ok {
		return invalid
	}
	if fi, err := os.Stat(path); err != nil || !fi.Mode().IsRegular() {
		return invalid
	}
	for key := range p.Environment {
		if key != "goRoot" && key != "goModCache" {
			return invalid
		}
	}
	return nil
}

func Plan(in contract.PlanRequest) (contract.Plan, *contract.Failure) {
	out := contract.Plan{Protocol: contract.Protocol}
	if len(in.Projects) == 0 || in.Operation != "plan" || in.Protocol != contract.Protocol {
		return out, contract.Fail("invalid_request", "无效的项目规划请求。")
	}
	var requests []contract.Request
	index := map[string]int{}
	for i, p := range in.Projects {
		if failure := Validate(in.ProjectRoot, p); failure != nil {
			return out, failure
		}
		name, _ := contract.Within(in.ProjectRoot, filepath.Join(in.ProjectRoot, p.Root, p.ProjectFile))
		if prev, ok := index[name]; ok {
			if !sameEnvironment(in.ProjectRoot, in.Projects[prev], p) {
				return out, contract.Fail("invalid_configuration", "重复入口的 Go 环境配置冲突。")
			}
			continue
		}
		index[name] = i
		requests = append(requests, contract.Request{Protocol: contract.Protocol, ProjectRoot: in.ProjectRoot, Project: p})
	}
	jobs, failure := groupWorkspaces(requests, in.Files)
	if failure != nil {
		return out, failure
	}
	for _, req := range jobs {
		name, _ := contract.Within(in.ProjectRoot, filepath.Join(in.ProjectRoot, req.Project.Root, req.Project.ProjectFile))
		job := contract.Job{ProjectIndex: index[name], Files: req.Files}
		job.EnvironmentUnavailable = ResolveEnvironment(&req) != nil
		out.Jobs = append(out.Jobs, job)
	}
	return out, nil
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
		_, members, err := Workspace(filepath.Join(req.ProjectRoot, p.Root))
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
	byModule, err := FilesByModule(requests[0].ProjectRoot, files)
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

// Resolve against the declaring entry, leaving the original expression
// untouched until that entry is selected for analysis.
func environmentPath(root string, project contract.Project, value string) (string, bool) {
	missing := false
	value = envRef.ReplaceAllStringFunc(value, func(ref string) string {
		v := project.EnvironmentVariable(ref[2 : len(ref)-1])
		if v == "" {
			missing = true
		}
		return v
	})
	if !filepath.IsAbs(value) {
		value = filepath.Join(root, project.Root, value)
	}
	return value, !missing
}

func sameEnvironment(root string, a, b contract.Project) bool {
	return maps.EqualFunc(a.Environment, b.Environment, func(x, y string) bool {
		left, leftOK := environmentPath(root, a, x)
		right, rightOK := environmentPath(root, b, y)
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

func ResolveEnvironment(req *contract.Request) *contract.Failure {
	resolved := make(map[string]string, len(req.Project.Environment))
	for key, raw := range req.Project.Environment {
		value, ok := environmentPath(req.ProjectRoot, req.Project, raw)
		if fi, err := os.Stat(value); !ok || err != nil || !fi.IsDir() {
			return contract.Fail("analysis_failed", "指定的 Go 环境不可用。")
		}
		resolved[key] = value
	}
	req.Project.Environment = resolved
	return nil
}
