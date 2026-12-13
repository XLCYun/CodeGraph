package contract

// A planner can select candidates and partition files, but cannot inject
// paths, executable names, credentials or additional projects.
type PlanRequest struct {
	TrustWorkspace bool      `json:"trustWorkspace,omitempty"`
	Protocol       int       `json:"protocol"`
	Operation      string    `json:"operation"`
	ProjectRoot    string    `json:"projectRoot"`
	Projects       []Project `json:"projects"`
	Files          FileList  `json:"files,omitempty"`
}

type Plan struct {
	Protocol int   `json:"protocol"`
	Jobs     []Job `json:"jobs"`
}

type Job struct {
	ProjectIndex           int      `json:"projectIndex"`
	Files                  FileList `json:"files,omitempty"`
	EnvironmentUnavailable bool     `json:"environmentUnavailable,omitempty"`
}
