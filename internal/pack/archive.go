package pack

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
)

// The registry is built into the CLI. Never use an unlisted archive path
// or allow a resource to shadow the executable on a different filesystem.
func (s Spec) validResources() bool {
	names := map[string]bool{strings.ToLower(s.EntryFor("windows")): true, strings.ToLower(s.EntryFor("linux")): true}
	for name, digest := range s.Resources {
		if !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\:\x00") || !filepath.IsLocal(name) || !validDigest(digest) || names[strings.ToLower(name)] {
			return false
		}
		names[strings.ToLower(name)] = true
	}
	for name := range names {
		for i := range name {
			if name[i] == '/' && names[name[:i]] {
				return false
			}
		}
	}
	return true
}

func (s Spec) extract(file *os.File, dir string, asZip bool) error {
	expected := map[string]string{s.Entry(): s.BinarySHA}
	maps.Copy(expected, s.Resources)
	write := func(name string, mode fs.FileMode, r io.Reader) error {
		// Only ordinary files are materialized, exclusively in a fresh directory.
		want, ok := expected[name]
		if !ok || !mode.IsRegular() {
			return ErrIntegrity
		}
		delete(expected, name)
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		perm := fs.FileMode(0600)
		if name == s.Entry() || mode.Perm()&0111 != 0 {
			perm = 0700
		}
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
		if err != nil {
			return err
		}
		h := sha256.New()
		_, err = io.Copy(io.MultiWriter(f, h), r)
		closeErr := f.Close()
		if err != nil || fmt.Sprintf("%x", h.Sum(nil)) != want {
			return ErrIntegrity
		}
		return closeErr
	}
	if asZip {
		stat, err := file.Stat()
		if err != nil {
			return err
		}
		z, err := zip.NewReader(file, stat.Size())
		if err != nil {
			return ErrIntegrity
		}
		for _, item := range z.File {
			if item.Mode().IsDir() && strings.HasSuffix(item.Name, "/") && fs.ValidPath(strings.TrimSuffix(item.Name, "/")) {
				continue
			}
			r, err := item.Open()
			if err != nil {
				return ErrIntegrity
			}
			err = write(item.Name, item.Mode(), r)
			r.Close()
			if err != nil {
				return err
			}
		}
	} else {
		gz, err := gzip.NewReader(file)
		if err != nil {
			return ErrIntegrity
		}
		defer gz.Close()
		t := tar.NewReader(gz)
		for {
			h, err := t.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return ErrIntegrity
			}
			if h.Typeflag == tar.TypeDir && fs.ValidPath(strings.TrimSuffix(h.Name, "/")) {
				continue
			}
			if h.Typeflag != tar.TypeReg {
				return ErrIntegrity
			}
			if err := write(h.Name, h.FileInfo().Mode(), t); err != nil {
				return err
			}
		}
		if _, err = io.Copy(io.Discard, gz); err != nil {
			return ErrIntegrity
		}
	}
	if len(expected) != 0 {
		return ErrIntegrity
	}
	return nil
}
