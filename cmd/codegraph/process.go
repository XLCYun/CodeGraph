package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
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

// Keep stdout private until the child has successfully exited. A child that
// crashes after writing a partial graph cannot contaminate other projects.
func invoke(ctx context.Context, path string, req any, timeout time.Duration, stdout io.Writer) *contract.Failure {
	body, err := json.Marshal(req)
	if err != nil {
		return contract.Fail("invalid_request", "无法编码构建请求。")
	}
	dir, err := os.MkdirTemp("", "codegraph-run-*")
	if err != nil {
		return storageFailure()
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path)
	// Nested temporary files are also cleaned up if the child is killed.
	cmd.Env = append(os.Environ(), "TMPDIR="+dir, "TEMP="+dir, "TMP="+dir)
	stderr := &output{limit: 16 << 10}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(body), stdout, stderr
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return contract.Fail("analysis_failed", "分析超时或已取消。")
		}
		var failure contract.Failure
		if empty(stdout) && schema.Decode("build-error", stderr.buf.Bytes(), &failure) == nil {
			return &failure
		}
		return contract.Fail("analysis_failed", "分析器执行失败或错误输出超出限制。")
	}
	if stderr.buf.Len() != 0 {
		return invalidGraph()
	}
	return nil
}

func empty(stdout io.Writer) bool {
	switch out := stdout.(type) {
	case *output:
		return out.buf.Len() == 0
	case *os.File:
		stat, err := out.Stat()
		return err == nil && stat.Size() == 0
	}
	return false
}
