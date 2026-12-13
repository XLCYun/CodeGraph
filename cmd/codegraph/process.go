package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/XLCYun/CodeGraph/internal/contract"
	"github.com/XLCYun/CodeGraph/schema"
)

type output struct {
	buf      bytes.Buffer
	limit    int
	overflow bool
}

var tempVariables = [...]string{"TMPDIR", "TEMP", "TMP"}

// Only snapshot variables that this process will override and that the
// project actually references. Planning and analysis share the snapshot.
func callerEnvironment(paths map[string]string) map[string]string {
	var saved map[string]string
	for _, path := range paths {
		if runtime.GOOS == "windows" {
			path = strings.ToUpper(path)
		}
		for _, key := range tempVariables {
			if strings.Contains(path, "${"+key+"}") {
				if saved == nil {
					saved = make(map[string]string)
				}
				saved[key] = os.Getenv(key)
			}
		}
	}
	return saved
}

func (b *output) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.buf.Len() {
		b.overflow = true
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
	cmd.Env = os.Environ()
	for _, key := range tempVariables {
		cmd.Env = append(cmd.Env, key+"="+dir)
	}
	stderr := &output{limit: 16 << 10}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(body), stdout, stderr
	cmd.WaitDelay = 2 * time.Second
	err = cmd.Run()
	if out, ok := stdout.(*output); ok && out.overflow {
		return contract.Fail("invalid_graph", "语言支持包的分析计划超过大小限制。")
	}
	if err != nil {
		if ctx.Err() != nil {
			return contract.Fail("analysis_failed", "分析超时或已取消。")
		}
		var failure contract.Failure
		if !stderr.overflow && empty(stdout) && schema.Decode("build-error", stderr.buf.Bytes(), &failure) == nil {
			return childFailure(failure.Code, req)
		}
		return contract.Fail("analysis_failed", "分析器执行失败或错误输出超出限制。")
	}
	if stderr.buf.Len() != 0 {
		return invalidGraph()
	}
	return nil
}

// BuildError.message is free text. Never copy a child's local paths, logs
// or environment values into either a CLI error or a coverage diagnostic.
func childFailure(code string, req any) *contract.Failure {
	switch code {
	case "workspace_trust_required":
		return trustRequired()
	case "invalid_request":
		return contract.Fail(code, "语言支持包拒绝请求，请检查文件选择和构建条件。")
	case "invalid_configuration":
		return contract.Fail(code, "请检查项目入口、工作区归属和环境配置。")
	case "unreadable_root":
		return contract.Fail(code, "语言支持包无法读取项目根目录。")
	case "invalid_graph":
		return invalidGraph()
	}
	if project, ok := req.(contract.Request); ok && len(project.Project.Environment) > 0 {
		keys := slices.Sorted(maps.Keys(project.Project.Environment))
		return contract.Fail(code, "项目分析失败，请检查本机工具链和环境配置项 "+strings.Join(keys, "、")+"。")
	}
	return contract.Fail(code, "语言支持包执行失败，请检查项目入口、本机工具链和依赖。")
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
