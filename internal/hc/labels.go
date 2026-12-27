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
	// LabelReviewer names the reviewer a code review terminal runs (config.Reviewer.Name), or
	// "judge" on the judge.
	LabelReviewer = "rotor.reviewer"
	// LabelGoal names the goal (its slug) a goal's shaping session shapes (rotor goal shape), or
	// whose measure a measurer runs (rotor goal measure).
	LabelGoal = "rotor.goal"
	// LabelTick is a goal director's tick number, on its RoleDirector terminal.
	LabelTick = "rotor.tick"
	// LabelRepo names the repo (its [[repo]] name) a RoleShipper terminal builds or delivers.
	LabelRepo = "rotor.repo"
	// LabelPreview names the job (NNNNN) whose preview a RolePreviewer terminal builds or delivers.
	// It is not LabelJob: a previewer is neither the job's worker nor one of its judges.
	LabelPreview = "rotor.preview"
)

// Values of LabelRole.
const (
	RoleMgmt   = "mgmt"
	RoleBoard  = "board"
	RoleWorker = "worker"
	RoleGrader = "grader"
	// RolePlanner is the human's tab for planning jobs. rotor never types into it.
	RolePlanner = "planner"
	// RoleReviewer is a code reviewer of a job in review; RoleJudge the judge of its findings.
	RoleReviewer = "reviewer"
	RoleJudge    = "judge"
	// RoleShaper is a person's session shaping one draft job (rotor job shape), labelled with
	// LabelJob, or one draft goal (rotor goal shape), labelled with LabelGoal. It works no job and
	// judges none.
	RoleShaper = "shaper"
	// RoleVerifier runs a job's verify commands on the commit an auto-accept would push
	// (local_accept auto, merge.Verifier), labelled with LabelJob, in its landing worktree.
	RoleVerifier = "verifier"
	// RoleMeasurer runs a goal's measure (rotor goal measure --run) in its measure worktree,
	// labelled with LabelGoal, never LabelJob.
	RoleMeasurer = "measurer"
	// RoleDirector is a goal director's tick, labelled with LabelGoal and LabelTick, never LabelJob:
	// it works toward a goal, not on a job.
	RoleDirector = "director"
	// RoleFork is a person's fork of a director tick's session, questioning it from the board (c
	// in the Goals view, rotor goal tick --fork), labelled with LabelGoal and LabelTick. It is no
	// tick: the director's guards and the reconciler leave it alone.
	RoleFork = "fork"
	// RoleShipper builds or delivers a repo's default branch (rotor ship run, internal/ship),
	// labelled with LabelRepo, never LabelJob: it works no job and judges none.
	RoleShipper = "shipper"
	// RolePreviewer builds or delivers a merging job's preview (rotor ship run --job,
	// internal/ship), labelled with LabelRepo and LabelPreview, never LabelJob.
	RolePreviewer = "previewer"
)

// Judges reports whether the terminal judges a job's work rather than doing it: a grader, a
// reviewer, a judge, a landing verifier or a goal's measurer. A job's other terminals are its
// worker's.
func (t Terminal) Judges() bool {
	switch t.Label(LabelRole) {
	case RoleGrader, RoleReviewer, RoleJudge, RoleVerifier, RoleMeasurer:
		return true
	}
	return false
}

// Shapes reports whether the terminal is a person's shaping session of a draft job (RoleShaper).
// It carries LabelJob but is neither the job's worker nor one of its judges: code that finds a
// job's worker or leftovers among its terminals skips it.
func (t Terminal) Shapes() bool { return t.Label(LabelRole) == RoleShaper }

// Measures reports whether the terminal is live and runs goal slug's measure (RoleMeasurer,
// LabelGoal).
func (t Terminal) Measures(slug string) bool {
	return t.Label(LabelRole) == RoleMeasurer && t.Label(LabelGoal) == slug && t.Live()
}

// Ships reports whether the terminal is live and builds or delivers repo's default branch
// (RoleShipper, LabelRepo).
func (t Terminal) Ships(repo string) bool {
	return t.Label(LabelRole) == RoleShipper && t.Label(LabelRepo) == repo && t.Live()
}

// Previews reports whether the terminal is live and builds or delivers job id's preview
// (RolePreviewer, LabelPreview).
func (t Terminal) Previews(id string) bool {
	return t.Label(LabelRole) == RolePreviewer && t.Label(LabelPreview) == id && t.Live()
}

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
