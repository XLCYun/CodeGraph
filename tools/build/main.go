// Build the native analyzer first, then pin both hashes inside the corresponding
// CLI. Local verification and Release packaging use the exact same artifacts.
package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/XLCYun/CodeGraph/internal/pack"
)

func must(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func build(args ...string) {
	cmd := exec.Command("go", append([]string{"build", "-trimpath", "-buildvcs=false"}, args...)...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOWORK=off", "GOTOOLCHAIN=local")
	must(cmd.Run())
}

func main() {
	spec := pack.Go
	must(os.MkdirAll("bin", 0755))
	must(os.MkdirAll("dist", 0755))
	path := filepath.Join("bin", spec.Entry())
	build("-o", path, "./cmd/codegraph-go")
	exe, err := os.ReadFile(path)
	must(err)
	var archive bytes.Buffer
	cli := "codegraph"
	if runtime.GOOS == "windows" {
		cli += ".exe"
		z := zip.NewWriter(&archive)
		file, err := z.Create(spec.Entry())
		must(err)
		_, err = file.Write(exe)
		must(err)
		must(z.Close())
	} else {
		gz := gzip.NewWriter(&archive)
		t := tar.NewWriter(gz)
		must(t.WriteHeader(&tar.Header{Name: spec.Entry(), Size: int64(len(exe)), Mode: 0755}))
		_, err = t.Write(exe)
		must(err)
		must(t.Close())
		must(gz.Close())
	}
	artifact := filepath.Join("dist", spec.Asset())
	must(os.WriteFile(artifact, archive.Bytes(), 0644))
	flags := fmt.Sprintf("-X main.binarySHA=%x -X main.archiveSHA=%x", sha256.Sum256(exe), sha256.Sum256(archive.Bytes()))
	build("-ldflags", flags, "-o", filepath.Join("bin", cli), "./cmd/codegraph")
	fmt.Printf("%s\n%s\n%s\n", filepath.Join("bin", cli), path, artifact)
}
