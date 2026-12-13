package main

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/XLCYun/CodeGraph/internal/contract"
	"github.com/XLCYun/CodeGraph/internal/pack"
	"github.com/XLCYun/CodeGraph/schema"
)

type task struct {
	path    string
	req     contract.Request
	stage   string
	failure *contract.Failure
}

func plan(ctx context.Context, groups []candidates, o options) ([]task, *contract.Failure) {
	var tasks []task
	for _, g := range groups {
		var planned []task
		var failure *contract.Failure
		stage := "discovery"
		path, err := analyzer(ctx, g.spec, o.offline)
		if err == nil {
			planned, failure = g.jobs(ctx, path, o.timeout)
		} else {
			stage = "environment"
			name := g.spec.Entry()
			if errors.Is(err, pack.ErrUnpinned) || errors.Is(err, pack.ErrIntegrity) {
				return nil, contract.Fail("analysis_failed", "语言支持包 "+name+" 校验失败，请重新安装匹配版本。")
			}
			msg := "无法下载或安装语言支持包 " + name + "，请检查网络、缓存目录和 Release。"
			if o.offline {
				msg = "离线模式下未找到匹配的语言支持包，请将 " + name + " 放入 CLI 目录。"
			}
			failure = contract.Fail("analysis_failed", msg)
		}
		if failure != nil {
			if ctx.Err() != nil || failure.Code != "analysis_failed" || len(groups) == 1 {
				return nil, failure
			}
			for _, p := range g.failureScopes() {
				tasks = append(tasks, task{req: contract.Request{Project: p}, stage: stage, failure: failure})
			}
			continue
		}
		tasks = append(tasks, planned...)
	}
	return tasks, nil
}

// Without a plan the CLI cannot infer which project owns a requested file.
// A sibling workspace may own it, even if a module is closer on disk.
func (g candidates) failureScopes() []contract.Project {
	projects := g.input.Projects
	if g.input.Files == nil || len(projects) == 1 {
		return projects
	}
	scope := contract.Project{Root: ".", Language: projects[0].Language}
	for _, p := range projects[1:] {
		if p.Language != scope.Language {
			scope.Language = ""
			break
		}
	}
	return []contract.Project{scope}
}

func (g candidates) jobs(ctx context.Context, path string, timeout time.Duration) ([]task, *contract.Failure) {
	out := &output{limit: 16 << 20}
	if err := invoke(ctx, path, g.input, timeout, out); err != nil {
		return nil, err
	}
	invalid := contract.Fail("invalid_graph", "语言包的分析计划无效或超出请求范围。")
	var result contract.Plan
	if schema.Decode("protocol/plan", out.buf.Bytes(), &result) != nil {
		return nil, invalid
	}
	remaining := map[string]bool{}
	for _, file := range g.input.Files {
		remaining[file] = true
	}
	seen := map[int]bool{}
	var tasks []task
	for _, job := range result.Jobs {
		i := job.ProjectIndex
		if i < 0 || i >= len(g.input.Projects) || seen[i] || (g.input.Files == nil) != (job.Files == nil) {
			return nil, invalid
		}
		seen[i] = true
		for _, file := range job.Files {
			if !remaining[file] {
				return nil, invalid
			}
			delete(remaining, file)
		}
		p := g.input.Projects[i]
		t := task{path: path, stage: "analysis", req: contract.Request{
			Protocol: contract.Protocol, ProjectRoot: g.input.ProjectRoot, Project: p, Files: job.Files,
			TrustWorkspace: g.input.TrustWorkspace && slices.Contains(g.spec.TrustRequiredFor, p.ProjectFile),
		}}
		if job.EnvironmentUnavailable {
			t.stage = "environment"
			t.failure = contract.Fail("analysis_failed", "项目指定的分析环境不可用。")
		}
		tasks = append(tasks, t)
	}
	if len(remaining) != 0 {
		return nil, invalid
	}
	return tasks, nil
}
