package contract

import (
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// NormalizedPath checks the portable wire constraints left after filepath.Rel
// has resolved dot segments and filepath.ToSlash has converted separators.
func NormalizedPath(rel string) bool {
	drive := len(rel) >= 2 && rel[1] == ':' &&
		(rel[0] >= 'A' && rel[0] <= 'Z' || rel[0] >= 'a' && rel[0] <= 'z')
	return !drive && utf8.ValidString(rel) && strings.TrimSpace(rel) != "" && !strings.ContainsAny(rel, "\\\x00")
}

// Within returns a normalized relative path only if symlinks also stay under root.
// root must already be an absolute, resolved path.
func Within(root, path string) (string, bool) {
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", false
	}
	rel, err := filepath.Rel(root, path)
	return filepath.ToSlash(rel), err == nil && filepath.IsLocal(rel)
}

// SourceFiles checks the shared path boundary for both direct analyzer
// requests and CLI routing. Language-specific file eligibility comes later.
func SourceFiles(root string, files []string) ([]string, bool) {
	var out []string
	seen := map[string]bool{}
	for _, name := range files {
		name = filepath.ToSlash(name)
		// Accept the CLI's leading ./ shorthand, but never clean a directory
		// suffix, an empty segment or a traversal into a valid file name.
		name = strings.TrimPrefix(name, "./")
		if !filepath.IsLocal(name) || name == "." || filepath.ToSlash(filepath.Clean(name)) != name || !NormalizedPath(name) {
			return nil, false
		}
		rel, ok := Within(root, filepath.Join(root, name))
		if !ok || !NormalizedPath(rel) {
			return nil, false
		}
		if seen[rel] {
			continue
		}
		seen[rel] = true
		if info, err := os.Stat(filepath.Join(root, rel)); err != nil || !info.Mode().IsRegular() {
			return nil, false
		}
		out = append(out, rel)
	}
	return out, true
}
