package pack

import (
	"errors"
	"slices"
	"strings"

	"github.com/XLCYun/CodeGraph/schema"
)

// Registry is pinned into the CLI at build time. A project can choose a
// registered language but never a program, download location or digest.
type Registry struct {
	Protocol int    `json:"protocol"`
	Platform string `json:"platform"`
	Packs    []Spec `json:"packs"`
}

type Spec struct {
	ID               string              `json:"id"`
	Version          string              `json:"version"`
	Languages        []string            `json:"languages"`
	Markers          []string            `json:"markers"`
	TrustRequiredFor []string            `json:"trustRequiredFor,omitempty"`
	BuildSystems     map[string][]string `json:"buildSystems,omitempty"`
	StopAt           string              `json:"stopAt,omitempty"`
	SkipDirectories  []string            `json:"skipDirectories,omitempty"`
	SkipPrefixes     []string            `json:"skipPrefixes,omitempty"`
	Suffixes         []string            `json:"suffixes"`
	BinarySHA        string              `json:"binarySha256"`
	ArchiveSHA       string              `json:"archiveSha256"`
	Resources        map[string]string   `json:"resources,omitempty"`
}

func ParseRegistry(data []byte, target string) (Registry, error) {
	var reg Registry
	if err := schema.Decode("protocol/registry", data, &reg); err != nil {
		return Registry{}, err
	}
	if reg.Platform != target {
		return Registry{}, errors.New("registry platform mismatch")
	}
	ids, languages := map[string]bool{}, map[string]bool{}
	owners := map[string]string{"codegraph": ".cli", "codegraph.exe": ".cli"}
	for _, s := range reg.Packs {
		if ids[s.ID] || s.StopAt != "" && !slices.Contains(s.Markers, s.StopAt) {
			return Registry{}, errors.New("duplicate pack or unknown stop marker")
		}
		ids[s.ID] = true
		for _, marker := range s.TrustRequiredFor {
			if !slices.Contains(s.Markers, marker) {
				return Registry{}, errors.New("unknown workspace trust marker")
			}
		}
		if !s.validResources() {
			return Registry{}, errors.New("invalid analyzer resource manifest")
		}
		// Adjacent installations share a bin directory. Pack-specific roots
		// must not overlap any other executable or resource directory.
		for _, entry := range []string{s.EntryFor("linux"), s.EntryFor("windows")} {
			if owners[entry] != "" {
				return Registry{}, errors.New("analyzer entry conflicts with resource")
			}
			owners[entry] = s.ID
		}
		for name := range s.Resources {
			dir, _, _ := strings.Cut(strings.ToLower(name), "/")
			if owner := owners[dir]; owner != "" && owner != s.ID {
				return Registry{}, errors.New("analyzer resource ownership conflict")
			}
			owners[dir] = s.ID
		}
		for _, markers := range s.BuildSystems {
			for _, marker := range markers {
				if !slices.Contains(s.Markers, marker) {
					return Registry{}, errors.New("unknown build system marker")
				}
			}
		}
		for _, lang := range s.Languages {
			if languages[lang] {
				return Registry{}, errors.New("multiple packs registered for a language")
			}
			languages[lang] = true
		}
	}
	return reg, nil
}
