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
	if len(files) == 0 {
		return nil, invalid
	}
	byModule := map[string][]string{}
	seen := map[string]bool{}
	for _, name := range files {
		name = filepath.ToSlash(name)
		if !filepath.IsLocal(name) || strings.Contains("/"+name+"/", "/../") || strings.ContainsAny(name, "\\\x00") {
			return nil, invalid
		}
		rel, ok := contract.Within(root, filepath.Join(root, name))
		if !ok || !strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, "_test.go") || strings.Contains("/"+rel, "/vendor/") {
			return nil, invalid
		}
		if seen[rel] {
			continue
		}
		seen[rel] = true
		if info, err := os.Stat(filepath.Join(root, rel)); err != nil || !info.Mode().IsRegular() {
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
