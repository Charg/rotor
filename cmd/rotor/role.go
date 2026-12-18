package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/role"
	"github.com/Charg/rotor/skills"
)

func newRoleCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:    "role",
		Short:  "Commands the mgmt, planner and shaping sessions run",
		Hidden: true,
	}
	cmd.AddCommand(newRoleSessionCmd(a))
	return cmd
}

// sessionStart is the part of Claude Code's SessionStart hook input rotor reads.
type sessionStart struct {
	SessionID string `json:"session_id"`
	Cwd       string `json:"cwd"`
}

func newRoleSessionCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "session",
		Short: "Record the role's live Claude Code session and tell it its role (its SessionStart hook)",
		Long: "Record the role's live Claude Code session: Claude Code's SessionStart hook, which rotor init\n" +
			"installs in .claude/settings.local.json. It reads the hook's JSON from stdin and, when $" + role.Env + "\n" +
			"is mgmt or planner, writes the session id to state/roles/<role>.json in the project's data\n" +
			"directory (for shaper, to state/shapers/<NNNNN>.json, $" + role.ShapingEnv + " naming the job, or\n" +
			"state/shapers/goal-<slug>.json, $" + role.ShapingGoalEnv + " naming the goal) and\n" +
			"prints the hook's JSON output, whose additionalContext tells the session its role and skill\n" +
			"(stdout goes into the agent's context). It prints that even when recording fails. For those\n" +
			"roles it also brings the skills installed in the main checkout up to date with this rotor, as\n" +
			"rotor init does. For any other\n" +
			"role it does nothing and prints nothing. It always exits 0; errors go to stderr.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := recordRoleSession(cmd, a); err != nil {
				fmt.Fprintln(a.stderr, "rotor role session:", err)
			}
			out := role.HookOutput(os.Getenv(role.Env), shapingJob(),
				os.Getenv(role.ShapingRepoEnv), os.Getenv(role.ShapingCheckoutEnv))
			if os.Getenv(role.Env) == role.Shaper && triaging(cmd, a) {
				out = role.TriageHookOutput(shapingJob(), os.Getenv(role.ShapingProposalEnv),
					os.Getenv(role.ShapingRepoEnv), os.Getenv(role.ShapingCheckoutEnv))
			}
			if os.Getenv(role.Env) == role.Shaper && shapingGoal() != "" {
				out = role.GoalHookOutput(shapingGoal())
			}
			if out != nil {
				if _, err := a.stdout.Write(out); err != nil {
					fmt.Fprintln(a.stderr, "rotor role session:", err)
				}
			}
			return nil
		},
	}
}

// shapingJob is the job a shaping session shapes, $ROTOR_SHAPING as NNNNN, or "" when it isn't a
// job serial.
func shapingJob() string {
	n, err := job.ParseSerial(os.Getenv(role.ShapingEnv))
	if err != nil {
		return ""
	}
	return job.FormatSerial(n)
}

// triaging reports whether the shaping session's job (shapingJob) is a done spike, whose session
// triages its proposals (action.Triage) rather than shapes a draft. A job that can't be read is
// shaped, the draft wording.
func triaging(cmd *cobra.Command, a *app) bool {
	n, err := job.ParseSerial(shapingJob())
	if err != nil {
		return false
	}
	data, err := a.data(cmd.Context())
	if err != nil {
		return false
	}
	f, err := job.Find(data, n)
	return err == nil && action.Triage(f)
}

// shapingGoal is the goal a goal's shaping session shapes, $ROTOR_SHAPING_GOAL, or "" when it isn't
// a goal slug.
func shapingGoal() string {
	slug := os.Getenv(role.ShapingGoalEnv)
	if goal.CheckSlug(slug) != nil {
		return ""
	}
	return slug
}

func recordRoleSession(cmd *cobra.Command, a *app) error {
	r := os.Getenv(role.Env)
	if r != hc.RoleMgmt && r != hc.RolePlanner && r != hc.RoleShaper {
		return nil
	}
	// A shaper's record is per job (its serial) or per goal (role.GoalShaper).
	shaping := shapingJob()
	if g := shapingGoal(); g != "" {
		shaping = role.GoalShaper(g)
	}
	if r == hc.RoleShaper && shaping == "" {
		return fmt.Errorf("$%s is %q, not a job serial, and $%s names no goal", role.ShapingEnv, os.Getenv(role.ShapingEnv), role.ShapingGoalEnv)
	}
	b, err := io.ReadAll(cmd.InOrStdin())
	if err != nil {
		return err
	}
	var in sessionStart
	if err := json.Unmarshal(b, &in); err != nil {
		return fmt.Errorf("hook input: %w", err)
	}
	if in.SessionID == "" {
		return errors.New("hook input has no session_id")
	}
	dir := a.dir
	if in.Cwd != "" {
		dir = in.Cwd
	}
	// Opened like any command: recording in an unmigrated checkout would put state in the data
	// directory rotor migrate moves .rotor/ into.
	a.dir = dir
	cfg, err := a.open(cmd.Context())
	if err != nil {
		return err
	}
	rec := role.Record{Session: in.SessionID}
	if r == hc.RoleShaper {
		_, err = role.SaveShaper(cfg.Data, shaping, rec)
	} else {
		_, err = role.Save(cfg.Data, r, rec)
	}
	return errors.Join(err, refreshSkills(cfg))
}

// refreshSkills brings the skills installed in the project's primary repo, where init installs
// them, up to date with this rotor (skills.Install), so an upgrade reaches mgmt, the planner and
// shaping sessions at their next start. It prints nothing: stdout goes into the agent's context.
func refreshSkills(cfg config.Config) error {
	prim, err := cfg.ForRepo("")
	if err != nil {
		return err
	}
	if _, err := skills.Install(prim.Root); err != nil {
		return fmt.Errorf("refresh skills: %w", err)
	}
	return nil
}
