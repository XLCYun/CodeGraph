// The native entry point authenticates the request before starting a JVM.
// The JVM runs only packaged code using the caller's JDK, never a program
// selected by a repository's configuration file.
package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/XLCYun/CodeGraph/internal/contract"
	"github.com/XLCYun/CodeGraph/schema"
)

//go:embed pack.json
var metadata []byte

// Populated from the verified pack at build time. Never load *.jar.
var jars string

func main() {
	body, err := io.ReadAll(os.Stdin)
	var req struct {
		contract.PlanRequest
		Project *contract.Project
	}
	if err != nil || schema.Decode("protocol/request", body, &req) != nil || !filepath.IsAbs(req.ProjectRoot) {
		contract.Fail("invalid_request", "Invalid Java request.").Exit()
	}
	var spec struct{ BuildSystems map[string][]string }
	if json.Unmarshal(metadata, &spec) != nil {
		contract.Fail("analysis_failed", "Invalid Java pack.").Exit()
	}
	projects := req.Projects
	if req.Project != nil {
		projects = []contract.Project{*req.Project}
	}
	for _, p := range projects {
		system := "maven"
		if slices.Contains(spec.BuildSystems["gradle"], p.ProjectFile) {
			if !req.TrustWorkspace {
				contract.Fail("workspace_trust_required", "Confirm the workspace and pass --trust-workspace.").Exit()
			}
			system = "gradle"
		}
		if p.Language != "java" || !slices.Contains(spec.BuildSystems[system], p.ProjectFile) || p.BuildSystem != "" && p.BuildSystem != system {
			contract.Fail("invalid_configuration", "Invalid Java entry.").Exit()
		}
	}
	if err := launch(body); err != nil {
		err.Exit()
	}
}

func launch(body []byte) *contract.Failure {
	unavailable := contract.Fail("analysis_failed", "Java requires a local JDK 17 or later.")
	exe, err := os.Executable()
	if err != nil || jars == "" {
		return unavailable
	}
	home := os.Getenv("JAVA_HOME")
	java := "java"
	if home != "" {
		if !filepath.IsAbs(home) {
			return unavailable
		}
		java = filepath.Join(home, "bin", "java")
		if runtime.GOOS == "windows" {
			java += ".exe"
		}
	}
	lib := filepath.Join(filepath.Dir(exe), "codegraph-java.d")
	if strings.ContainsRune(lib, os.PathListSeparator) {
		return unavailable
	}
	var cp []string
	for _, name := range strings.Split(jars, ",") {
		cp = append(cp, filepath.Join(lib, name))
	}
	cmd := exec.Command(java, "-Dfile.encoding=UTF-8", "-Djava.io.tmpdir="+os.TempDir(), "-cp", strings.Join(cp, string(os.PathListSeparator)), "codegraph.Main", lib)
	for _, item := range os.Environ() {
		name, _, _ := strings.Cut(item, "=")
		switch strings.ToUpper(name) {
		case "JAVA_TOOL_OPTIONS", "JDK_JAVA_OPTIONS", "_JAVA_OPTIONS", "CLASSPATH":
			continue
		}
		cmd.Env = append(cmd.Env, item)
	}
	var diagnostics bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(body), os.Stdout, &diagnostics
	if cmd.Run() != nil {
		var failure contract.Failure
		if schema.Decode("build-error", diagnostics.Bytes(), &failure) == nil {
			return &failure
		}
		return unavailable
	}
	return nil
}
