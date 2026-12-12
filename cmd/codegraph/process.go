package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"time"

	"github.com/XLCYun/CodeGraph/internal/contract"
	"github.com/XLCYun/CodeGraph/schema"
)

type output struct {
	buf   bytes.Buffer
	limit int
}

func (b *output) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.buf.Len() {
		return 0, errors.New("process output too large")
	}
	return b.buf.Write(p)
}

func analyze(ctx context.Context, path string, req contract.Request) ([]byte, *contract.Failure) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, contract.Fail("invalid_request", "无法编码构建请求。")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, path)
	stdout, stderr := &output{limit: 64 << 20}, &output{limit: 16 << 10}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(body), stdout, stderr
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, contract.Fail("analysis_failed", "分析超时或已取消。")
		}
		var failure contract.Failure
		if stdout.buf.Len() == 0 && schema.Decode("build-error", stderr.buf.Bytes(), &failure) == nil {
			return nil, &failure
		}
		return nil, contract.Fail("analysis_failed", "分析器执行失败或输出超出限制。")
	}
	var graph contract.Graph
	if stderr.buf.Len() != 0 || schema.Decode("codegraph", stdout.buf.Bytes(), &graph) != nil || !graph.Check(req.ProjectRoot) {
		return nil, contract.Fail("invalid_graph", "分析结果未通过图结构、对象引用或源码位置校验。")
	}
	return bytes.TrimSpace(stdout.buf.Bytes()), nil
}
