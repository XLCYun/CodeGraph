// codegraph-go is invoked once per request by the codegraph CLI.
package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"

	"github.com/XLCYun/CodeGraph/internal/contract"
	"github.com/XLCYun/CodeGraph/internal/goanalyzer"
)

func main() {
	var req contract.Request
	d := json.NewDecoder(os.Stdin)
	d.DisallowUnknownFields()
	if d.Decode(&req) != nil || d.Decode(new(any)) != io.EOF ||
		req.Protocol != contract.Protocol || !filepath.IsAbs(req.ProjectRoot) ||
		!filepath.IsLocal(req.Project.Root) || req.Project.Language != "go" || (req.Project.ProjectFile != "go.mod" && req.Project.ProjectFile != "go.work") {
		contract.Fail("invalid_request", "Go 分析器需要协议 v1 的项目请求。").Exit()
	}
	g, err := goanalyzer.Build(context.Background(), req)
	if err != nil {
		err.Exit()
	}
	if json.NewEncoder(os.Stdout).Encode(g) != nil {
		os.Exit(1)
	}
}
