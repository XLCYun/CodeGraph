// Package pack resolves an analyzer using only build-time release metadata.
package pack

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
)

type Spec struct {
	ID, Version           string
	BinarySHA, ArchiveSHA string
}

var Go = Spec{ID: "go", Version: "0.1.0-rc.1"}
var (
	ErrUnavailable = errors.New("analyzer unavailable")
	ErrIntegrity   = errors.New("invalid analyzer")
	ErrUnpinned    = errors.New("missing build digests")
)

const platform = runtime.GOOS + "_" + runtime.GOARCH
const maxArchive = 64 << 20
const maxExecutable = 128 << 20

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

func check(path, digest string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > maxExecutable ||
		runtime.GOOS != "windows" && info.Mode().Perm()&0111 == 0 {
		return ErrIntegrity
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err = io.Copy(hash, io.LimitReader(file, maxExecutable+1)); err != nil {
		return err
	}
	if hex.EncodeToString(hash.Sum(nil)) != digest {
		return ErrIntegrity
	}
	return nil
}

// Resolve never searches PATH for a language pack. The checksum is obtained
// from the CLI build, independently of the project and the download.
func (s Spec) Resolve(ctx context.Context, binDir, cache string, offline bool, client *http.Client) (string, error) {
	if !validDigest(s.BinarySHA) || !validDigest(s.ArchiveSHA) {
		return "", ErrUnpinned
	}
	adjacent := filepath.Join(binDir, s.Entry())
	if err := check(adjacent, s.BinarySHA); !os.IsNotExist(err) {
		return adjacent, err
	}
	if !filepath.IsAbs(cache) {
		return "", ErrUnavailable
	}
	dir := filepath.Join(cache, "codegraph", "analyzers", s.ID, s.Version, platform, s.BinarySHA)
	path := filepath.Join(dir, s.Entry())
	if err := check(path, s.BinarySHA); !os.IsNotExist(err) {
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
	data, err := readLimited(res.Body, maxArchive)
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(data)) != s.ArchiveSHA {
		return "", ErrIntegrity
	}
	payload, err := extract(data, s.Entry(), runtime.GOOS == "windows")
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(payload)) != s.BinarySHA {
		return "", ErrIntegrity
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	temp, err := os.CreateTemp(dir, ".install-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(temp.Name())
	_, err = temp.Write(payload)
	if err == nil {
		err = temp.Chmod(0700)
	}
	closeErr := temp.Close()
	if err != nil {
		return "", err
	}
	if closeErr != nil {
		return "", closeErr
	}
	if err = os.Rename(temp.Name(), path); err != nil {
		// A concurrent installer might already have published the same file.
		if check(path, s.BinarySHA) != nil {
			return "", err
		}
	}
	return path, check(path, s.BinarySHA)
}
