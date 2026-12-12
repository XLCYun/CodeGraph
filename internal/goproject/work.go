// Package goproject reads Go workspace membership without loading any code.
package goproject

import (
	"os"
	"path/filepath"

	"golang.org/x/mod/modfile"
)

// Workspace resolves relative use and replace paths against the source
// workspace before the analyzer moves its private copy to a temporary directory.
func Workspace(dir string) (*modfile.WorkFile, []string, error) {
	path := filepath.Join(dir, "go.work")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	work, err := modfile.ParseWork(path, data, nil)
	if err != nil {
		return nil, nil, err
	}
	var members []string
	for _, u := range work.Use {
		member := u.Path
		if !filepath.IsAbs(member) {
			member = filepath.Join(dir, member)
			if err := work.DropUse(u.Path); err != nil {
				return nil, nil, err
			}
			if err := work.AddUse(member, ""); err != nil {
				return nil, nil, err
			}
		}
		members = append(members, member)
	}
	for _, r := range work.Replace {
		if r.New.Version == "" && !filepath.IsAbs(r.New.Path) {
			if err := work.AddReplace(r.Old.Path, r.Old.Version, filepath.Join(dir, r.New.Path), ""); err != nil {
				return nil, nil, err
			}
		}
	}
	work.Cleanup()
	return work, members, nil
}
