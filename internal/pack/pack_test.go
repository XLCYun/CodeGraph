package pack

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func archive(t *testing.T, entry string, zipFile bool) []byte {
	t.Helper()
	var buf bytes.Buffer
	if zipFile {
		z := zip.NewWriter(&buf)
		w, err := z.Create(entry)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write([]byte("tool")); err != nil {
			t.Fatal(err)
		}
		if err = z.Close(); err != nil {
			t.Fatal(err)
		}
	} else {
		gz := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gz)
		if err := tw.WriteHeader(&tar.Header{Name: entry, Mode: 0755, Size: 4}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte("tool")); err != nil {
			t.Fatal(err)
		}
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := gz.Close(); err != nil {
			t.Fatal(err)
		}
	}
	return buf.Bytes()
}

type transport func(*http.Request) (*http.Response, error)

func (t transport) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

func TestDownloadVerifiedAndOffline(t *testing.T) {
	var count int
	dir, cache := t.TempDir(), t.TempDir()
	s := Spec{ID: "sample", Version: "1.2.3"}
	body := archive(t, s.Entry(), runtime.GOOS == "windows")
	s.ArchiveSHA = fmt.Sprintf("%x", sha256.Sum256(body))
	s.BinarySHA = fmt.Sprintf("%x", sha256.Sum256([]byte("tool")))
	c := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		count++
		expected := "https://github.com/XLCYun/CodeGraph/releases/download/analyzer-sample-v1.2.3/" + s.Asset()
		if r.URL.String() != expected || r.Method != "GET" {
			t.Fatalf("unexpected request %v", r)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(body))}, nil
	})}
	resolve := func(spec Spec, offline bool) (string, error) {
		return spec.Resolve(context.Background(), dir, cache, offline, c)
	}
	if _, err := resolve(s, true); err == nil || count != 0 {
		t.Fatal("offline must not fetch")
	}
	bad := s
	bad.ArchiveSHA = s.BinarySHA
	if _, err := resolve(bad, false); err == nil {
		t.Fatal("accepted bad archive")
	}
	bad = s
	bad.BinarySHA = s.ArchiveSHA
	if _, err := resolve(bad, false); err == nil {
		t.Fatal("accepted bad binary")
	}
	path, err := resolve(s, false)
	if err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "tool" {
		t.Fatal("missing installed file", err)
	}
	for _, offline := range []bool{true, false} {
		if p, err := resolve(s, offline); err != nil || p != path || count != 3 {
			t.Fatal("failed cache hit", err, count)
		}
	}
	if err = os.WriteFile(path, []byte("edited"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err = resolve(s, true); err == nil {
		t.Fatal("ran modified cache entry")
	}
	if err = os.WriteFile(filepath.Join(dir, s.Entry()), []byte("tool"), 0700); err != nil {
		t.Fatal(err)
	}
	if p, err := resolve(s, true); err != nil || p != filepath.Join(dir, s.Entry()) {
		t.Fatal("missing adjacent tool")
	}
}

func TestArchiveEntry(t *testing.T) {
	s := Spec{ID: "sample", BinarySHA: fmt.Sprintf("%x", sha256.Sum256([]byte("tool")))}
	for _, asZip := range []bool{false, true} {
		for _, name := range []string{s.Entry(), "../tool", "/tool", "folder/tool", "other"} {
			dir := t.TempDir()
			filename := filepath.Join(dir, "archive")
			if err := os.WriteFile(filename, archive(t, name, asZip), 0600); err != nil {
				t.Fatal(err)
			}
			f, err := os.Open(filename)
			if err != nil {
				t.Fatal(err)
			}
			err = s.extract(f, dir, asZip)
			f.Close()
			b, _ := os.ReadFile(filepath.Join(dir, s.Entry()))
			if name == s.Entry() {
				if err != nil || string(b) != "tool" {
					t.Fatal(err)
				}
			} else if err == nil {
				t.Errorf("accepted %q", name)
			}
		}
	}
}

func TestDownloadBundleAndValidateEveryResource(t *testing.T) {
	dir, cache := t.TempDir(), t.TempDir()
	s := Spec{ID: "sample", Version: "1.0.0"}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, data := range map[string]string{s.Entry(): "tool", "runtime/lib.d.ts": "types", "runtime/bin/node": "runtime"} {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0755, Size: int64(len(data))}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(tw, data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		t.Skip("tar.gz distribution")
	}
	s.ArchiveSHA = fmt.Sprintf("%x", sha256.Sum256(buf.Bytes()))
	s.BinarySHA = fmt.Sprintf("%x", sha256.Sum256([]byte("tool")))
	s.Resources = map[string]string{"runtime/lib.d.ts": fmt.Sprintf("%x", sha256.Sum256([]byte("types"))), "runtime/bin/node": fmt.Sprintf("%x", sha256.Sum256([]byte("runtime")))}
	c := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(buf.Bytes()))}, nil
	})}
	entry, err := s.Resolve(context.Background(), dir, cache, false, c)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Resolve(context.Background(), dir, cache, true, c); err != nil {
		t.Fatal(err)
	}
	lib := filepath.Join(filepath.Dir(entry), "runtime", "lib.d.ts")
	extra := filepath.Join(filepath.Dir(lib), "package.json")
	if err := os.WriteFile(extra, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Resolve(context.Background(), dir, cache, true, c); err != ErrIntegrity {
		t.Fatal("unexpected resource", err)
	}
	if err := os.Remove(extra); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(lib); err != nil || string(b) != "types" {
		t.Fatalf("missing types %s %v", b, err)
	}
	if err := os.WriteFile(lib, []byte("edited"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Resolve(context.Background(), dir, cache, true, c); err != ErrIntegrity {
		t.Fatal("tampered resource", err)
	}
}

// The old implementation rejected archives over 64 MiB and programs over
// 128 MiB. Generate the stream incrementally, including the archive itself.
func TestLargeDistribution(t *testing.T) {
	if testing.Short() || runtime.GOOS == "windows" {
		t.Skip("large tar.gz fixture")
	}
	dir := t.TempDir()
	temp, err := os.CreateTemp(dir, "large-*")
	if err != nil {
		t.Fatal(err)
	}
	defer temp.Close()
	s := Spec{ID: "large", Version: "1.0.0"}
	packageHash, entryHash := sha256.New(), sha256.New()
	gz, err := gzip.NewWriterLevel(io.MultiWriter(temp, packageHash), gzip.NoCompression)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(gz)
	const size = 129 << 20
	if err = tw.WriteHeader(&tar.Header{Name: s.Entry(), Size: size, Mode: 0700}); err != nil {
		t.Fatal(err)
	}
	chunk := make([]byte, 1<<20)
	dest := io.MultiWriter(tw, entryHash)
	for i := 0; i < size; i += len(chunk) {
		if _, err = dest.Write(chunk); err != nil {
			t.Fatal(err)
		}
	}
	if err = tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err = gz.Close(); err != nil {
		t.Fatal(err)
	}
	s.ArchiveSHA = fmt.Sprintf("%x", packageHash.Sum(nil))
	s.BinarySHA = fmt.Sprintf("%x", entryHash.Sum(nil))
	client := &http.Client{Transport: transport(func(*http.Request) (*http.Response, error) {
		src, err := os.Open(temp.Name())
		if err != nil {
			return nil, err
		}
		return &http.Response{StatusCode: 200, Body: src}, nil
	})}
	path, err := s.Resolve(context.Background(), dir, dir, false, client)
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Size() != size {
		t.Fatal("wrong entry", err)
	}
	if _, err = s.Resolve(context.Background(), dir, dir, true, client); err != nil {
		t.Fatal(err)
	}
}
