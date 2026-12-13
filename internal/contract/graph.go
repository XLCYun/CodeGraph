package contract

type Graph struct {
	Objects   map[string]*Object `json:"objects"`
	Relations []Relation         `json:"relations"`
	Issues    []Issue            `json:"issues"`
}

type Position [2]int

type Range struct {
	Start Position `json:"start"`
	End   Position `json:"end"`
}

type Location struct {
	File string `json:"file"`
	Range
	Extent *Range `json:"extent,omitempty"`
}

// DeclarationOnly marks a project symbol retained for a reference or its
// ownership chain, without expanding the source file that defines it.
const DeclarationOnly = "code.declaration_only"

type Object struct {
	Language     string         `json:"language"`
	Category     string         `json:"category"`
	Kind         string         `json:"kind"`
	Name         *string        `json:"name"`
	ParentID     string         `json:"parentId,omitempty"`
	Declarations []Location     `json:"declarations"`
	Origin       string         `json:"origin,omitempty"`
	Signature    string         `json:"signature,omitempty"`
	Extensions   map[string]any `json:"extensions,omitempty"`
}

type Relation struct {
	Extensions map[string]any `json:"extensions,omitempty"`
	SourceID   string         `json:"sourceId"`
	Kind       string         `json:"kind"`
	TargetID   string         `json:"targetId"`
	Semantic   string         `json:"semantic,omitempty"`
	ReceiverID string         `json:"receiverId,omitempty"`
	Site       *Location      `json:"site,omitempty"`
}

type Issue struct {
	SourceID string    `json:"sourceId,omitempty"`
	Kind     string    `json:"kind,omitempty"`
	Site     *Location `json:"site,omitempty"`
	Reason   string    `json:"reason"`
	Message  string    `json:"message"`
	Project  *Project  `json:"project,omitempty"`
	Stage    string    `json:"stage,omitempty"`
	Coverage string    `json:"coverage,omitempty"`
}
