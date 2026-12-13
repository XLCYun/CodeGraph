package goproject

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/XLCYun/CodeGraph/internal/contract"
)

// FilesByModule resolves paths once against the common source root. An
// enclosing module must not claim a file owned by a nested module.
func FilesByModule(root string, files []string) (map[string][]string, *contract.Failure) {
	invalid := contract.Fail("invalid_request", "请指定项目根目录内存在的普通 Go 源文件，使用相对路径。")
	paths, ok := contract.SourceFiles(root, files)
	if !ok || len(paths) == 0 {
		return nil, invalid
	}
	byModule := map[string][]string{}
	for _, rel := range paths {
		if !strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, "_test.go") || strings.Contains("/"+rel, "/vendor/") {
			return nil, invalid
		}
		dir := filepath.Dir(rel)
		for {
			if info, err := os.Stat(filepath.Join(root, dir, "go.mod")); err == nil && info.Mode().IsRegular() {
				break
			}
			if dir == "." {
				return nil, invalid
			}
			dir = filepath.Dir(dir)
		}
		module := filepath.ToSlash(dir)
		byModule[module] = append(byModule[module], rel)
	}
	return byModule, nil
}
