// Build a native development pair, or cross-compile release pairs with one
// locked dependency graph. Each CLI pins its own host's analyzer and archive.
package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/XLCYun/CodeGraph/internal/pack"
)

type target struct{ os, arch string }

type asset struct {
	Role         string `json:"role"`
	OS           string `json:"os"`
	Arch         string `json:"arch"`
	Name         string `json:"name"`
	Entrypoint   string `json:"entrypoint"`
	Size         int    `json:"size"`
	SHA256       string `json:"sha256"`
	BinarySHA256 string `json:"binarySha256"`
}

func must(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func (t target) build(dir, entry, pkg, flags string, release bool) []byte {
	path := filepath.Join(dir, entry)
	args := []string{"build", "-trimpath", "-buildvcs=false", "-mod=readonly"}
	if release {
		args = append(args, "-modfile=tools/release.mod")
	}
	cmd := exec.Command("go", append(args, "-ldflags", flags, "-o", path, pkg)...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOWORK=off", "GOTOOLCHAIN=local",
		"GOOS="+t.os, "GOARCH="+t.arch, "GOFLAGS=", "GOENV=off")
	must(cmd.Run())
	data, err := os.ReadFile(path)
	must(err)
	return data
}

func digest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func (t target) archive(out, role, name, entry string, exe []byte) asset {
	var archive bytes.Buffer
	if t.os == "windows" {
		z := zip.NewWriter(&archive)
		file, err := z.Create(entry)
		must(err)
		_, err = file.Write(exe)
		must(err)
		must(z.Close())
	} else {
		gz := gzip.NewWriter(&archive)
		tw := tar.NewWriter(gz)
		must(tw.WriteHeader(&tar.Header{Name: entry, Size: int64(len(exe)), Mode: 0755}))
		_, err := tw.Write(exe)
		must(err)
		must(tw.Close())
		must(gz.Close())
	}
	must(os.WriteFile(filepath.Join(out, name), archive.Bytes(), 0644))
	return asset{Role: role, OS: t.os, Arch: t.arch, Name: name, Entrypoint: entry, Size: archive.Len(), SHA256: digest(archive.Bytes()), BinarySHA256: digest(exe)}
}

func (t target) pair(bin, out string, release bool) []asset {
	must(os.MkdirAll(bin, 0755))
	must(os.MkdirAll(out, 0755))
	spec := pack.Go
	entry := spec.EntryFor(t.os)
	name := spec.AssetFor(t.os, t.arch)
	payload := t.build(bin, entry, "./cmd/codegraph-go", "", release)
	analyzer := t.archive(out, "analyzer", name, entry, payload)
	flags := fmt.Sprintf("-X main.binarySHA=%s -X main.archiveSHA=%s", analyzer.BinarySHA256, analyzer.SHA256)
	cli := "codegraph" + filepath.Ext(entry)
	core := t.build(bin, cli, "./cmd/codegraph", flags, release)
	if !release {
		fmt.Printf("%s\n%s\n%s\n", filepath.Join(bin, cli), filepath.Join(bin, entry), filepath.Join(out, name))
		return nil
	}
	cliName := strings.Replace(name, "codegraph-go_", "codegraph_", 1)
	return []asset{analyzer, t.archive(out, "cli", cliName, cli, core)}
}

var report = flag.String("sdk-report", "", "attach SDK validation results to the release")

func main() {
	release := flag.Bool("release", false, "build all candidate CLI and Go analyzer archives")
	flag.Parse()
	if flag.NArg() != 0 {
		log.Fatal("unexpected argument")
	}
	if *release {
		buildRelease()
		return
	}
	target{runtime.GOOS, runtime.GOARCH}.pair("bin", "dist", false)
}
