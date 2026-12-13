package goanalyzer

import (
	"os"
	"path/filepath"

	"github.com/XLCYun/CodeGraph/analyzers/go/internal/goproject"
	"github.com/XLCYun/CodeGraph/internal/contract"
	"golang.org/x/mod/modfile"
	"golang.org/x/tools/go/packages"
)

// Keep all go.work members in one Load. A private work file and sum let
// go list resolve dependencies without writing to the original workspace.
func projectPatterns(cfg *packages.Config, root, file, tmp string) ([]string, error) {
	sum := "go.sum"
	if file == "go.work" {
		sum = "go.work.sum"
	}
	b, err := os.ReadFile(filepath.Join(cfg.Dir, sum))
	if err == nil {
		err = os.WriteFile(filepath.Join(tmp, sum), b, 0600)
	}
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	dest := filepath.Join(tmp, file)
	if file == "go.mod" {
		data, err := os.ReadFile(filepath.Join(cfg.Dir, file))
		if err != nil {
			return nil, err
		}
		cfg.BuildFlags = append(cfg.BuildFlags, "-modfile="+dest)
		return []string{"./..."}, os.WriteFile(dest, data, 0600)
	}
	work, members, err := goproject.Workspace(cfg.Dir)
	if err != nil {
		return nil, err
	}
	var patterns []string
	for _, dir := range members {
		// External members can supply types, but never become source roots.
		if _, ok := contract.Within(root, dir); !ok {
			continue
		}
		rel, err := filepath.Rel(cfg.Dir, dir)
		if err != nil {
			return nil, err
		}
		if rel == "." {
			patterns = append(patterns, "./...")
		} else {
			patterns = append(patterns, "./"+filepath.ToSlash(rel)+"/...")
		}
	}
	cfg.Env = append(cfg.Env, "GOWORK="+dest)
	// Let the selected Go SDK decide whether this is a workspace vendor
	// directory. Only the private sibling of go.work is a new link.
	vendor := filepath.Join(cfg.Dir, "vendor")
	if info, err := os.Stat(vendor); err == nil && info.IsDir() {
		if err := os.Symlink(vendor, filepath.Join(tmp, "vendor")); err != nil {
			return nil, err
		}
	}
	return patterns, os.WriteFile(dest, modfile.Format(work.Syntax), 0600)
}
