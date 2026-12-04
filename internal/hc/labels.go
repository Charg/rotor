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

// labelFeature is LabelJob's name before the unit was called a job. rotor no longer puts it on
// terminals, but still finds a job's terminals by it (Terminal.Job, ListJob), so workers started
// before the rename are found after an upgrade.
const labelFeature = "rotor.feature"

// Values of LabelRole.
const (
	RoleMgmt   = "mgmt"
	RoleBoard  = "board"
	RoleWorker = "worker"
	RoleGrader = "grader"
	// RolePlanner is the human's tab for planning jobs. rotor never types into it.
	RolePlanner = "planner"
)

// Job returns the job serial the terminal is labelled with: its LabelJob, else its label from
// before the rename.
func (t Terminal) Job() string {
	if v := t.Label(LabelJob); v != "" {
		return v
	}
	return t.Label(labelFeature)
}

// ListJob returns the terminals matching p that are labelled with job id (p.Labels plus
// LabelJob), including those that carry only the label from before the rename, each once.
func ListJob(ctx context.Context, api API, p ListParams, id string) ([]Terminal, error) {
	var out []Terminal
	seen := map[string]bool{}
	for _, key := range []string{LabelJob, labelFeature} {
		q := p
		q.Labels = maps.Clone(p.Labels)
		if q.Labels == nil {
			q.Labels = map[string]string{}
		}
		q.Labels[key] = id
		terms, err := api.List(ctx, q)
		if err != nil {
			return nil, err
		}
		for _, t := range terms {
			if !seen[t.Address] {
				seen[t.Address] = true
				out = append(out, t)
			}
		}
	}
	return out, nil
}
