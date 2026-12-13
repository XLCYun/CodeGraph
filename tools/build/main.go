// Build native executables independently or package a release matrix.
package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/XLCYun/CodeGraph/internal/contract"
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

func (t target) build(dir, entry, module, pkg, flags string, release bool) []byte {
	path, err := filepath.Abs(filepath.Join(dir, entry))
	must(err)
	args := []string{"build", "-trimpath", "-buildvcs=false", "-mod=readonly"}
	if release {
		args = append(args, "-modfile=release.mod")
	}
	cmd := exec.Command("go", append(args, "-ldflags", flags, "-o", path, pkg)...)
	cmd.Dir = module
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

func goSpec() pack.Spec {
	data, err := os.ReadFile("analyzers/go/pack.json")
	must(err)
	var s pack.Spec
	must(json.Unmarshal(data, &s))
	return s
}

func (t target) platform() string { return t.os + "_" + t.arch }

// Only this producer needs the language package's build command. Publishing
// another executable requires registry data, not a change in the CLI.
func (t target) analyzer(bin, out string, release bool) (asset, []byte) {
	s := goSpec()
	entry := s.EntryFor(t.os)
	exe := t.build(bin, entry, "analyzers/go", "./cmd/codegraph-go", "", release)
	a := t.archive(out, "analyzer", s.AssetFor(t.os, t.arch), entry, exe)
	s.BinarySHA, s.ArchiveSHA = a.BinarySHA256, a.SHA256
	reg, err := json.MarshalIndent(pack.Registry{Protocol: contract.Protocol, Platform: t.platform(), Packs: []pack.Spec{s}}, "", "  ")
	must(err)
	return a, append(reg, '\n')
}

func (t target) cli(bin string, reg []byte) (string, []byte) {
	_, err := pack.ParseRegistry(reg, t.platform())
	must(err)
	name := "codegraph"
	if t.os == "windows" {
		name += ".exe"
	}
	flags := "-X main.registryData=" + base64.RawStdEncoding.EncodeToString(reg)
	return name, t.build(bin, name, ".", "./cmd/codegraph", flags, false)
}

var report = flag.String("sdk-report", "", "attach SDK validation results to the release")

func main() {
	release := flag.Bool("release", false, "build all release archives")
	analyzerOnly := flag.Bool("analyzer-only", false, "build and package only the Go analyzer")
	cliOnly := flag.Bool("cli-only", false, "build only the CLI from a trusted platform registry")
	registry := flag.String("registry", "", "trusted platform registry for -cli-only")
	bin := flag.String("bin", "bin", "native executable output directory")
	out := flag.String("out", "dist", "native analyzer distribution directory")
	flag.Parse()
	if flag.NArg() != 0 || *cliOnly && *analyzerOnly || *cliOnly != (*registry != "") ||
		*release && (*cliOnly || *analyzerOnly || *bin != "bin" || *out != "dist") || !*release && *report != "" {
		log.Fatal("use the default build, -analyzer-only, -cli-only -registry <file>, or -release")
	}
	if *release {
		buildRelease()
		return
	}
	t := target{runtime.GOOS, runtime.GOARCH}
	must(os.MkdirAll(*bin, 0755))
	var reg []byte
	if *cliOnly {
		data, err := os.ReadFile(*registry)
		must(err)
		reg = data
	} else {
		must(os.MkdirAll(*out, 0755))
		a, data := t.analyzer(*bin, *out, false)
		reg = data
		path := filepath.Join(*out, "registry.json")
		must(os.WriteFile(path, reg, 0644))
		fmt.Println(filepath.Join(*bin, a.Entrypoint))
		fmt.Println(filepath.Join(*out, a.Name))
		fmt.Println(path)
	}
	if !*analyzerOnly {
		name, _ := t.cli(*bin, reg)
		fmt.Println(filepath.Join(*bin, name))
	}
}
