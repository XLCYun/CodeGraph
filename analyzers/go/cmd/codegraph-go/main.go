// codegraph-go is invoked once per request by the codegraph CLI.
package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"

	"github.com/XLCYun/CodeGraph/analyzers/go/internal/goanalyzer"
	"github.com/XLCYun/CodeGraph/analyzers/go/internal/goproject"
	"github.com/XLCYun/CodeGraph/internal/contract"
	"github.com/XLCYun/CodeGraph/schema"
)

func main() {
	var input struct {
		contract.PlanRequest
		Project contract.Project `json:"project"`
	}
	data, err := io.ReadAll(os.Stdin)
	if err != nil || schema.Decode("protocol/request", data, &input) != nil || !filepath.IsAbs(input.ProjectRoot) {
		contract.Fail("invalid_request", "Go 分析器需要协议 v1 的项目请求。").Exit()
	}
	if input.Operation == "plan" {
		plan, failure := goproject.Plan(input.PlanRequest)
		if failure != nil {
			failure.Exit()
		}
		if json.NewEncoder(os.Stdout).Encode(plan) != nil {
			contract.Fail("analysis_failed", "无法交付分析计划。").Exit()
		}
		return
	}
	req := contract.Request{Protocol: input.Protocol, ProjectRoot: input.ProjectRoot, Project: input.Project, Files: input.Files}
	if failure := goproject.Validate(req.ProjectRoot, req.Project); failure != nil {
		failure.Exit()
	}
	if failure := goproject.ResolveEnvironment(&req); failure != nil {
		failure.Exit()
	}
	if err := run(req); err != nil {
		err.Exit()
	}
}

func run(req contract.Request) *contract.Failure {
	spool, err := contract.NewSpool()
	if err != nil {
		return contract.Fail("analysis_failed", "无法创建图的临时文件。")
	}
	defer spool.Close()
	if failure := goanalyzer.Stream(context.Background(), req, spool.Add); failure != nil {
		return failure
	}
	if err := spool.Write(os.Stdout); err != nil {
		return contract.Fail("analysis_failed", "无法交付分析结果。")
	}
	return nil
}
