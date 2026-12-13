// Package pack resolves an analyzer using only build-time release metadata.
package pack

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

var (
	ErrUnavailable = errors.New("analyzer unavailable")
	ErrIntegrity   = errors.New("invalid analyzer")
	ErrUnpinned    = errors.New("missing build digests")
)

const platform = runtime.GOOS + "_" + runtime.GOARCH

func (s Spec) Entry() string {
	return s.EntryFor(runtime.GOOS)
}

func (s Spec) EntryFor(goos string) string {
	name := "codegraph-" + s.ID
	if goos == "windows" {
		name += ".exe"
	}
	return name
}
func (s Spec) Asset() string {
	return s.AssetFor(runtime.GOOS, runtime.GOARCH)
}

func (s Spec) AssetFor(goos, arch string) string {
	ext := ".tar.gz"
	if goos == "windows" {
		ext = ".zip"
	}
	return fmt.Sprintf("codegraph-%s_%s_%s_%s%s", s.ID, s.Version, goos, arch, ext)
}

func validDigest(s string) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == sha256.Size
}

func check(path, digest string, executable bool) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() ||
		executable && runtime.GOOS != "windows" && info.Mode().Perm()&0111 == 0 {
		return ErrIntegrity
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err = io.Copy(hash, file); err != nil {
		return err
	}
	if hex.EncodeToString(hash.Sum(nil)) != digest {
		return ErrIntegrity
	}
	return nil
}

// Once the executable exists, missing resources are integrity failures.
// Do not follow symlinks inside either an adjacent bundle or a cached one.
func (s Spec) checkBundle(root string) error {
	if info, err := os.Lstat(root); err != nil {
		return err
	} else if !info.IsDir() {
		return ErrIntegrity
	}
	if err := check(filepath.Join(root, s.Entry()), s.BinarySHA, true); err != nil {
		return err
	}
	// The bin directory may contain other programs. Each top-level resource
	// directory, however, belongs to this pack. Unpinned files there can
	// change module resolution even if every pinned file is still intact.
	dirs := make(map[string]bool)
	found := 0
	for name, digest := range s.Resources {
		dir, _, nested := strings.Cut(name, "/")
		if !nested {
			if check(filepath.Join(root, name), digest, false) != nil {
				return ErrIntegrity
			}
			found++
			continue
		}
		if dirs[dir] {
			continue
		}
		dirs[dir] = true
		err := filepath.WalkDir(filepath.Join(root, dir), func(file string, d fs.DirEntry, err error) error {
			if err != nil || d.Type()&fs.ModeSymlink != 0 {
				return ErrIntegrity
			}
			if d.IsDir() {
				return nil
			}
			rel, err := filepath.Rel(root, file)
			if err != nil {
				return err
			}
			want, ok := s.Resources[filepath.ToSlash(rel)]
			if !ok || check(file, want, false) != nil {
				return ErrIntegrity
			}
			found++
			return nil
		})
		if err != nil {
			return ErrIntegrity
		}
	}
	if found != len(s.Resources) {
		return ErrIntegrity
	}
	return nil
}

// Resolve never searches PATH for a language pack. The checksum is obtained
// from the CLI build, independently of the project and the download.
func (s Spec) Resolve(ctx context.Context, binDir, cache string, offline bool, client *http.Client) (string, error) {
	if !validDigest(s.BinarySHA) || !validDigest(s.ArchiveSHA) || !s.validResources() {
		return "", ErrUnpinned
	}
	adjacent := filepath.Join(binDir, s.Entry())
	if err := s.checkBundle(filepath.Clean(binDir)); !os.IsNotExist(err) {
		return adjacent, err
	}
	if !filepath.IsAbs(cache) {
		return "", ErrUnavailable
	}
	key := s.BinarySHA
	if len(s.Resources) > 0 {
		key = s.ArchiveSHA
	}
	dir := filepath.Join(cache, "codegraph", "analyzers", s.ID, s.Version, platform, key)
	path := filepath.Join(dir, s.Entry())
	if err := s.checkBundle(dir); !os.IsNotExist(err) {
		return path, err
	}
	if offline {
		return "", ErrUnavailable
	}
	url := fmt.Sprintf("https://github.com/XLCYun/CodeGraph/releases/download/analyzer-%s-v%s/%s", s.ID, s.Version, s.Asset())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	res, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", ErrUnavailable
	}
	parent := filepath.Dir(dir)
	if err = os.MkdirAll(parent, 0700); err != nil {
		return "", err
	}
	archive, err := os.CreateTemp(parent, ".download-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(archive.Name())
	defer archive.Close()
	hash := sha256.New()
	if _, err = io.Copy(io.MultiWriter(archive, hash), res.Body); err != nil {
		return "", err
	}
	if hex.EncodeToString(hash.Sum(nil)) != s.ArchiveSHA {
		return "", ErrIntegrity
	}
	if _, err = archive.Seek(0, io.SeekStart); err != nil {
		return "", err
	}

	staging, err := os.MkdirTemp(parent, ".install-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(staging)
	if err = s.extract(archive, staging, runtime.GOOS == "windows"); err != nil {
		return "", err
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	// Publish the entire verified directory at once. Another installer may
	// have won the race; use its result only if it also verifies.
	if err = os.Rename(staging, dir); err != nil {
		if e := s.checkBundle(dir); e != nil {
			return "", e
		}
	}
	return path, nil
}
