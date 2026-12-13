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
	for _, asZip := range []bool{false, true} {
		for _, name := range []string{"tool", "../tool", "/tool", "folder/tool", "other"} {
			b, err := extract(archive(t, name, asZip), "tool", asZip)
			if name == "tool" {
				if err != nil || string(b) != "tool" {
					t.Fatal(err)
				}
			} else if err == nil {
				t.Errorf("accepted %q", name)
			}
		}
	}
}
