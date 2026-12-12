package main

import (
	"context"
	"encoding/json"
	"strconv"

	"github.com/XLCYun/CodeGraph/internal/contract"
)

// Each load owns its identities, including external symbols. Never reconcile
// declarations across projects by name, path or coincidentally equal local IDs.
func build(ctx context.Context, requests []contract.Request, offline bool) ([]byte, *contract.Failure) {
	path, err := analyzer(ctx, requests[0].Project.Language, offline)
	if err != nil {
		return nil, err
	}
	merged := contract.Graph{Objects: map[string]*contract.Object{}, Relations: []contract.Relation{}, Issues: []contract.Issue{}}
	success := 0
	for i, req := range requests {
		var graph *contract.Graph
		stage := "environment"
		failure := resolveEnvironment(req)
		if failure == nil {
			stage = "analysis"
			graph, failure = analyze(ctx, path, req)
		}
		if failure != nil {
			// Never absorb cancellation, a broken contract or bad input as
			// an ordinary per-project analysis gap.
			if len(requests) == 1 || ctx.Err() != nil || failure.Code != "analysis_failed" {
				return nil, failure
			}
			merged.Issues = append(merged.Issues, contract.Issue{
				Project: req.Project.Scope(), Stage: stage, Coverage: "none",
				Reason: "missing_context", Message: failure.Message,
			})
			continue
		}
		success++
		if len(requests) == 1 {
			return encode(graph)
		}
		merged.Append(strconv.Itoa(i)+"/", graph)
	}
	if success == 0 {
		return nil, contract.Fail("analysis_failed", "所有项目均未产生可信的分析结果。")
	}
	if !merged.Check(requests[0].ProjectRoot) {
		return nil, contract.Fail("invalid_graph", "合并结果未通过引用或位置校验。")
	}
	return encode(&merged)
}

func encode(graph *contract.Graph) ([]byte, *contract.Failure) {
	data, err := json.Marshal(graph)
	if err != nil {
		return nil, contract.Fail("invalid_graph", "无法编码分析结果。")
	}
	return data, nil
}
