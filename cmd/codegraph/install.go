package main

import (
	"context"
	"encoding/base64"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/XLCYun/CodeGraph/internal/contract"
	"github.com/XLCYun/CodeGraph/internal/pack"
)

// Set by the trusted CLI build. Never read a registry from the project.
var registryData string

func registry() (pack.Registry, *contract.Failure) {
	raw, err := base64.RawStdEncoding.DecodeString(registryData)
	if err == nil {
		if r, e := pack.ParseRegistry(raw, runtime.GOOS+"_"+runtime.GOARCH); e == nil {
			return r, nil
		}
	}
	return pack.Registry{}, contract.Fail("analysis_failed", "缺少当前平台的有效语言包注册信息，请使用配套构建工具。")
}

func analyzer(ctx context.Context, spec pack.Spec, offline bool) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	cache, _ := os.UserCacheDir()
	client := &http.Client{Timeout: time.Minute, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if r.URL.Scheme != "https" || len(via) >= 5 {
			return pack.ErrUnavailable
		}
		return nil
	}}
	return spec.Resolve(ctx, filepath.Dir(exe), cache, offline, client)
}
