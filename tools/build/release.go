package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/XLCYun/CodeGraph/internal/contract"
)

const releaseGo = "go1.27.5"

func output(name string, args ...string) string {
	cmd := exec.Command(name, args...)
	cmd.Stderr = os.Stderr
	b, err := cmd.Output()
	must(err)
	return strings.TrimSpace(string(b))
}

func notices() []byte {
	licenses := map[string]string{"Go " + releaseGo: runtime.GOROOT()}
	format := "{{if and .Module (not .Module.Main) (not .Module.Replace)}}{{.Module.Path}}@{{.Module.Version}}\t{{.Module.Dir}}{{end}}"
	modules := output("go", "list", "-mod=readonly", "-deps", "-f", format, "./cmd/...") + "\n" +
		output("go", "-C", "analyzers/go", "list", "-mod=readonly", "-modfile=release.mod", "-deps", "-f", format, "./cmd/...")
	for _, line := range strings.Split(modules, "\n") {
		if name, dir, ok := strings.Cut(line, "\t"); ok {
			licenses[name] = dir
		}
	}
	var names []string
	for name := range licenses {
		names = append(names, name)
	}
	sort.Strings(names)
	var buf bytes.Buffer
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(licenses[name], "LICENSE"))
		must(err)
		fmt.Fprintf(&buf, "%s\n\n%s\n\n", name, data)
	}
	return buf.Bytes()
}

func buildRelease() {
	if runtime.Version() != releaseGo || output("go", "env", "GOVERSION") != releaseGo {
		log.Fatalf("release builds require %s in PATH", releaseGo)
	}
	s := goSpec()
	tag := "analyzer-" + s.ID + "-v" + s.Version
	dir := filepath.Join("dist", tag)
	var assets []asset
	var sums bytes.Buffer
	for _, osname := range []string{"darwin", "linux", "windows"} {
		for _, arch := range []string{"amd64", "arm64"} {
			t := target{osname, arch}
			bin := filepath.Join("bin", tag, osname+"_"+arch)
			fmt.Println("Building", osname, arch)
			must(os.MkdirAll(bin, 0755))
			must(os.MkdirAll(dir, 0755))
			analyzer, reg := t.analyzer(bin, dir, true)
			writeAsset(dir, "registry_"+t.platform()+".json", reg, &sums)
			entry, exe := t.cli(bin, reg)
			name := strings.Replace(analyzer.Name, "codegraph-"+s.ID+"_", "codegraph_", 1)
			cli := t.archive(dir, "cli", name, entry, exe)
			for _, a := range []asset{analyzer, cli} {
				assets = append(assets, a)
				fmt.Fprintf(&sums, "%s  %s\n", a.SHA256, a.Name)
			}
		}
	}
	manifest := map[string]any{
		"id": s.ID, "version": s.Version, "languages": s.Languages,
		"protocolMajor": contract.Protocol, "graphVersion": 1, "configurationVersions": []int{1},
		"builtWith": releaseGo, "sourceCommit": output("git", "rev-parse", "HEAD"), "assets": assets,
	}
	// Attach only measurements taken against an actual analyzer in this set.
	if *report != "" {
		data, err := os.ReadFile(*report)
		must(err)
		var results struct {
			BinarySHA string `json:"binarySha256"`
			Checks    []struct{ SDK, Platform string }
		}
		must(json.Unmarshal(data, &results))
		var platform string
		for _, a := range assets {
			if a.Role == "analyzer" && a.BinarySHA256 == results.BinarySHA {
				platform = a.OS + "/" + a.Arch
			}
		}
		if platform == "" || len(results.Checks) == 0 {
			log.Fatal("SDK report does not match this build")
		}
		var sdks []string
		for _, check := range results.Checks {
			if check.Platform != platform || check.SDK == "" {
				log.Fatal("invalid SDK report")
			}
			sdks = append(sdks, check.SDK)
		}
		manifest["testedSDKs"] = sdks
		manifest["sdkTestHost"] = platform
		writeAsset(dir, "compatibility.json", data, &sums)
	}
	data, err := json.MarshalIndent(manifest, "", "  ")
	must(err)
	writeAsset(dir, "manifest.json", append(data, '\n'), &sums)
	writeAsset(dir, "THIRD_PARTY_NOTICES.txt", notices(), &sums)
	must(os.WriteFile(filepath.Join(dir, "SHA256SUMS"), sums.Bytes(), 0644))
	fmt.Println(dir)
}

func writeAsset(dir, name string, data []byte, sums *bytes.Buffer) {
	must(os.WriteFile(filepath.Join(dir, name), data, 0644))
	fmt.Fprintf(sums, "%s  %s\n", digest(data), name)
}
