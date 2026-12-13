package contract

import "path/filepath"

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
