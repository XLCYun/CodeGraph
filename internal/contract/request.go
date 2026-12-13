// Package contract holds the wire types shared by the CLI and analyzers.
package contract

import (
	"encoding/json"
	"errors"
	"os"
	"runtime"
	"strings"
)

const Protocol = 1

type Project struct {
	Root              string            `json:"root"`
	Language          string            `json:"language,omitempty"`
	ProjectFile       string            `json:"projectFile,omitempty"`
	BuildSystem       string            `json:"buildSystem,omitempty"`
	Environment       map[string]string `json:"environment,omitempty"`
	CallerEnvironment map[string]string `json:"callerEnvironment,omitempty"`
}

// EnvironmentVariable uses the caller's value for variables overridden
// during launch, including a missing value. Other variables are inherited.
func (p Project) EnvironmentVariable(name string) string {
	if runtime.GOOS == "windows" {
		name = strings.ToUpper(name)
	}
	if value, ok := p.CallerEnvironment[name]; ok {
		return value
	}
	return os.Getenv(name)
}

// Scope lists only public project coordinates. Environment paths and
// build-system options are not part of a project diagnostic.
func (p Project) Scope() *Project {
	return &Project{Root: p.Root, Language: p.Language, ProjectFile: p.ProjectFile}
}

type Request struct {
	TrustWorkspace bool     `json:"trustWorkspace,omitempty"`
	Protocol       int      `json:"protocol"`
	ProjectRoot    string   `json:"projectRoot"`
	Project        Project  `json:"project"`
	Files          FileList `json:"files,omitempty"`
}

// Absence means an unrestricted build. A supplied null or empty list must
// never accidentally trigger an unrestricted build.
type FileList []string

func (files *FileList) UnmarshalJSON(data []byte) error {
	var names []string
	if err := json.Unmarshal(data, &names); err != nil {
		return err
	}
	if len(names) == 0 {
		return errors.New("empty file selection")
	}
	*files = names
	return nil
}

type Failure struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func Fail(code, message string) *Failure { return &Failure{code, message} }

func (err *Failure) Exit() {
	_ = json.NewEncoder(os.Stderr).Encode(err)
	switch err.Code {
	case "invalid_request", "unreadable_root", "invalid_configuration", "workspace_trust_required":
		os.Exit(2)
	default:
		os.Exit(1)
	}
}
