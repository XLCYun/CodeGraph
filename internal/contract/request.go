// Package contract holds the wire types shared by the CLI and analyzers.
package contract

import (
	"encoding/json"
	"os"
)

const Protocol = 1

type Project struct {
	Root        string            `json:"root"`
	Language    string            `json:"language,omitempty"`
	ProjectFile string            `json:"projectFile,omitempty"`
	BuildSystem string            `json:"buildSystem,omitempty"`
	Environment map[string]string `json:"environment,omitempty"`
}

// Scope lists only public project coordinates. Environment paths and
// build-system options are not part of a project diagnostic.
func (p Project) Scope() *Project {
	return &Project{Root: p.Root, Language: p.Language, ProjectFile: p.ProjectFile}
}

type Request struct {
	Protocol    int     `json:"protocol"`
	ProjectRoot string  `json:"projectRoot"`
	Project     Project `json:"project"`
}

type Failure struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func Fail(code, message string) *Failure { return &Failure{code, message} }

func (err *Failure) Exit() {
	_ = json.NewEncoder(os.Stderr).Encode(err)
	switch err.Code {
	case "invalid_request", "unreadable_root", "invalid_configuration":
		os.Exit(2)
	default:
		os.Exit(1)
	}
}
