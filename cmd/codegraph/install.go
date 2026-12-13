package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/XLCYun/CodeGraph/internal/contract"
	"github.com/XLCYun/CodeGraph/internal/pack"
)

// Set by go run ./tools/build, never inferred from a downloaded file.
var binarySHA, archiveSHA string

func analyzer(ctx context.Context, language string, offline bool) (string, *contract.Failure) {
	if language != "go" {
		return "", contract.Fail("invalid_configuration", "当前版本仅支持 Go。")
	}
	spec := pack.Go
	spec.BinarySHA, spec.ArchiveSHA = binarySHA, archiveSHA
	exe, err := os.Executable()
	if err != nil {
		return "", contract.Fail("analysis_failed", "无法定位程序安装目录。")
	}
	cache, _ := os.UserCacheDir()
	client := &http.Client{Timeout: time.Minute, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if r.URL.Scheme != "https" || len(via) >= 5 {
			return pack.ErrUnavailable
		}
		return nil
	}}
	path, err := spec.Resolve(ctx, filepath.Dir(exe), cache, offline, client)
	if err == nil {
		return path, nil
	}
	msg := "无法下载或安装 Go 语言支持包，请检查网络、缓存目录和 Release 是否可用。"
	switch {
	case errors.Is(err, pack.ErrUnpinned):
		msg = "缺少语言包校验数据，请使用 go run ./tools/build 构建 CLI。"
	case errors.Is(err, pack.ErrIntegrity):
		msg = "Go 语言支持包校验失败，请重新安装匹配版本。"
	case offline:
		msg = "离线模式下未找到匹配的 Go 语言支持包，请将配套的 codegraph-go 放入 CLI 目录。"
	}
	return "", contract.Fail("analysis_failed", msg)
}
