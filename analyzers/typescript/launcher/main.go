// The launcher only locates the packaged runtime. Project loading, semantic
// binding and the wire protocol live in the JavaScript program.
package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

func main() {
	exe, err := os.Executable()
	if err == nil {
		base := filepath.Join(filepath.Dir(exe), "codegraph-typescript.d")
		node := filepath.Join(base, "node")
		if runtime.GOOS == "windows" {
			node += ".exe"
		}
		args := []string{node, filepath.Join(base, "main.cjs")}
		var env []string
		for _, item := range os.Environ() {
			name, _, _ := strings.Cut(item, "=")
			if !strings.HasPrefix(strings.ToUpper(name), "NODE_") {
				env = append(env, item)
			}
		}
		if runtime.GOOS != "windows" {
			err = syscall.Exec(node, args, env)
		} else {
			cmd := exec.Command(node, args[1:]...)
			cmd.Stdin, cmd.Stdout, cmd.Stderr, cmd.Env = os.Stdin, os.Stdout, os.Stderr, env
			err = cmd.Run()
			if exit, ok := err.(*exec.ExitError); ok {
				os.Exit(exit.ExitCode())
			}
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "{\"code\":\"analysis_failed\",\"message\":\"Cannot start the TypeScript runtime.\"}")
		os.Exit(1)
	}
}
