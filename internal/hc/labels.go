package hc

import (
	"context"
	"maps"
)

// Labels rotor puts on the terminals it starts.
const (
	LabelProject = "rotor.project" // the project's name from rotor.toml
	LabelRole    = "rotor.role"    // one of the Role* values
	LabelJob     = "rotor.job"     // NNNNN, on a job's worker and its graders
	LabelGrades  = "rotor.grades"  // NNNNN/NN, on a grader: the ticket it grades; NNNNN for a whole-unit grader
)

// Values of LabelRole.
const (
	RoleMgmt   = "mgmt"
	RoleBoard  = "board"
	RoleWorker = "worker"
	RoleGrader = "grader"
	// RolePlanner is the human's tab for planning jobs. rotor never types into it.
	RolePlanner = "planner"
)

// Job returns the job serial the terminal is labelled with (LabelJob).
func (t Terminal) Job() string { return t.Label(LabelJob) }

// ListJob returns the terminals matching p that are labelled with job id (p.Labels plus
// LabelJob).
func ListJob(ctx context.Context, api API, p ListParams, id string) ([]Terminal, error) {
	p.Labels = maps.Clone(p.Labels)
	if p.Labels == nil {
		p.Labels = map[string]string{}
	}
	p.Labels[LabelJob] = id
	return api.List(ctx, p)
}
