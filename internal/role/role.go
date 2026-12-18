package role

import (
	"github.com/Charg/rotor/internal/home"

	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// Env names the role of the terminal an agent runs in. rotor init sets it on the mgmt and planner
// terminals it starts, rotor job shape to Shaper on a shaping session's; `rotor role session`
// records the session only when it is set to one of them.
const Env = "ROTOR_ROLE"

// Shaper is Env's value on a draft job's shaping session (hc.RoleShaper). ShapingEnv names the job.
const Shaper = "shaper"

// Planner and Mgmt are Env's values on the project's planner and mgmt terminals.
const (
	Planner = "planner"
	Mgmt    = "mgmt"
)

// Director is Env's value on a goal director's tick: the CLI's caller is then ticket.Director
// (unless $ROTOR_JOB is also set), and GoalEnv and TickEnv name the goal and the tick, which the
// tick's commands log on every event they cause (internal/events) and stamp on the jobs it creates.
const Director = "director"

// GoalEnv is the slug of the goal a director's tick works toward.
const GoalEnv = "ROTOR_GOAL"

// TickEnv is the number of the director's tick, counted per goal from 1.
const TickEnv = "ROTOR_TICK"

// ShapingEnv is the serial (NNNNN) of the draft job a shaping session shapes.
const ShapingEnv = "ROTOR_SHAPING"

// ShapingProposalEnv names the proposal (P<n>) a done spike's triage session starts with, set
// only when `rotor job shape --proposal` gives one.
const ShapingProposalEnv = "ROTOR_SHAPING_PROPOSAL"

// ShapingGoalEnv is the slug of the draft goal a goal's shaping session shapes (rotor goal shape),
// set instead of ShapingEnv.
const ShapingGoalEnv = "ROTOR_SHAPING_GOAL"

// GoalShaper is the key of goal slug's shaping session record (ShaperPath, LoadShaper,
// SaveShaper): goal-<slug>, which no job serial can be.
func GoalShaper(slug string) string { return "goal-" + slug }

// ShapingRepoEnv and ShapingCheckoutEnv name the repo of the job a shaping session shapes and that
// repo's main checkout, set only when it isn't the project's primary repo: the session runs in the
// primary's checkout, where rotor init installs the hook, so it is told where the job's code is.
const (
	ShapingRepoEnv     = "ROTOR_SHAPING_REPO"
	ShapingCheckoutEnv = "ROTOR_SHAPING_CHECKOUT"
)

// Dir is where the roles' records live, relative to the project's data directory.
const Dir = home.State + "/roles"

// ShaperDir is where the shaping sessions' records live, one per job, relative to the project's
// data directory.
const ShaperDir = home.State + "/shapers"

// Record is a role's live session.
type Record struct {
	Session string `json:"session"`
}

// Path is role's record under the project's data directory data.
func Path(data, role string) string { return filepath.Join(data, Dir, role+".json") }

// ShaperPath is the record of job's shaping session (job being its NNNNN serial).
func ShaperPath(data, job string) string { return filepath.Join(data, ShaperDir, job+".json") }

// Load returns role's record. With no record it returns a zero Record and no error.
func Load(data, role string) (Record, error) { return load(Path(data, role)) }

// LoadShaper returns the record of job's shaping session, as Load.
func LoadShaper(data, job string) (Record, error) { return load(ShaperPath(data, job)) }

// Save writes role's record, only when its content changes: any write under state/ wakes the
// reconciler. It reports whether it wrote.
func Save(data, role string, r Record) (bool, error) { return save(Path(data, role), r) }

// SaveShaper writes the record of job's shaping session, as Save.
func SaveShaper(data, job string, r Record) (bool, error) { return save(ShaperPath(data, job), r) }

func load(path string) (Record, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Record{}, nil
	}
	if err != nil {
		return Record{}, err
	}
	var r Record
	if err := json.Unmarshal(b, &r); err != nil {
		return Record{}, fmt.Errorf("%s: %w", path, err)
	}
	return r, nil
}

func save(path string, r Record) (bool, error) {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return false, err
	}
	b = append(b, '\n')
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, b) {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return false, err
	}
	if err := os.Rename(tmp, path); err != nil {
		return false, errors.Join(err, os.Remove(tmp))
	}
	return true, nil
}

// Context is what `rotor role session` tells role's Claude Code session it is, as the
// SessionStart hook's additionalContext: a pointer to the role's skill, not a copy of it. The hook
// runs on every session start (startup, resume, /clear, compaction), so the session keeps its role
// through all of them. job is the serial a shaper shapes ($ROTOR_SHAPING), and repo and checkout
// the job's repo and its main checkout when it isn't the primary ($ROTOR_SHAPING_REPO,
// $ROTOR_SHAPING_CHECKOUT); other roles ignore them. It is empty for any role but mgmt, the
// planner, a goal director's tick (pointed at the rotor-director skill) and a shaper with a job.
func Context(role, job, repo, checkout string) string {
	switch role {
	case Shaper:
		if job == "" {
			return ""
		}
		c := "This terminal is a rotor shaping session for draft job " + job + ", and works on that " +
			"one job only. Read it with `rotor job show " + job + "`, and use the rotor-planner skill to " +
			"brainstorm, spec and shape it with the human; the job lives in rotor's local tracker under " +
			"$ROTOR_JOBS (outside the repository). Ready it only when the human agrees."
		if repo != "" && checkout != "" {
			c += " The job is the project's " + repo + " repo's, whose main checkout is " + checkout +
				": read that repo's code there, not in this checkout."
		}
		return c
	case Planner:
		return "This terminal is the project's rotor planner. For any request to create, file, add or " +
			"write a ticket, issue, bug, task or job, to shape, spec or ready one, or to work on the " +
			"concern inbox, use the rotor-planner skill. Tickets and jobs live in rotor's local tracker " +
			"under $ROTOR_JOBS (outside the repository), not in GitHub issues."
	case Director:
		return "This terminal is a rotor goal director's tick for goal $" + GoalEnv + " (tick $" + TickEnv + "): " +
			"work it with the rotor-director skill, acting only through rotor commands, and write your " +
			"result to $ROTOR_RESULT before you stop. Jobs live under $ROTOR_JOBS (outside the repository)."
	case Mgmt:
		return "This terminal is the project's rotor mgmt agent. For a line starting `rotor: ` or a " +
			"request to look after rotor jobs, use the rotor-mgmt skill. Planning jobs happens in the " +
			"planner tab, not here."
	}
	return ""
}

// hookOutput is Claude Code's JSON output for a SessionStart hook.
type hookOutput struct {
	HookSpecificOutput struct {
		HookEventName     string `json:"hookEventName"`
		AdditionalContext string `json:"additionalContext"`
	} `json:"hookSpecificOutput"`
}

// HookOutput is the SessionStart hook output that gives role's session its Context, as one line
// of JSON, or nil when role has none.
func HookOutput(role, job, repo, checkout string) []byte {
	return hook(Context(role, job, repo, checkout))
}

// TriageContext is what a shaping session of a done spike ($ROTOR_SHAPING naming a done job whose
// kind delivers a report) is told it is, in place of Context's draft wording: it triages spike
// job's proposals with the human. proposal is the one it starts with ($ROTOR_SHAPING_PROPOSAL,
// "P<n>"), "" for none; repo and checkout are as for Context. Empty for no job. The caller decides
// triage from the job's status, so this stays pure.
func TriageContext(job, proposal, repo, checkout string) string {
	if job == "" {
		return ""
	}
	c := "This terminal is a rotor triage session for done spike " + job + "'s proposals, and works on " +
		"that one spike only. Read them with `rotor proposal ls " + job + "` and the spike's report with " +
		"`rotor job report " + job + "`, and use the rotor-planner skill (Proposals) to triage them with the " +
		"human: decide which to take up (some, all or none), write the jobs, and close each proposal with " +
		"its outcome (`rotor proposal draft` for one good as written, `rotor proposal close <id> \"<note>\" " +
		"--jobs <NNNNN>,...`, or \"won't do: <reason>\"). Jobs live in rotor's local tracker under $ROTOR_JOBS " +
		"(outside the repository); ready one only when the human agrees."
	if proposal != "" {
		c += " Start with proposal " + job + "/" + proposal + "."
	}
	if repo != "" && checkout != "" {
		c += " The spike is the project's " + repo + " repo's, whose main checkout is " + checkout +
			": read that repo's code there, not in this checkout."
	}
	return c
}

// TriageHookOutput is the SessionStart hook output that gives a triage session its
// TriageContext, or nil for no job.
func TriageHookOutput(job, proposal, repo, checkout string) []byte {
	return hook(TriageContext(job, proposal, repo, checkout))
}

// GoalContext is what a goal's shaping session ($ROTOR_SHAPING_GOAL) is told it is, as Context is
// for a job's; empty for no slug.
func GoalContext(slug string) string {
	if slug == "" {
		return ""
	}
	return "This terminal is a rotor shaping session for draft goal " + slug + ", and works on that " +
		"one goal only. Read it with `rotor goal status " + slug + "`, and use the rotor-planner skill " +
		"(Writing a goal) to shape its goal.md with the human; it lives in rotor's data directory " +
		"beside $ROTOR_JOBS (outside the repository). Only a person starts a goal: never run rotor goal start."
}

// GoalHookOutput is the SessionStart hook output that gives a goal's shaping session its
// GoalContext, or nil for no slug.
func GoalHookOutput(slug string) []byte { return hook(GoalContext(slug)) }

func hook(c string) []byte {
	if c == "" {
		return nil
	}
	var o hookOutput
	o.HookSpecificOutput.HookEventName = "SessionStart"
	o.HookSpecificOutput.AdditionalContext = c
	b, err := json.Marshal(o)
	if err != nil {
		panic(err) // a struct of strings always marshals
	}
	return append(b, '\n')
}
