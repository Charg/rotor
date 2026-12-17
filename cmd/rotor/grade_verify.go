package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/touches"
)

// newGradeVerifyCmd is `rotor grade verify`, the plain command rotor runs instead of a grader agent
// for a kind graded by verify alone (job.GradeVerify).
func newGradeVerifyCmd(a *app) *cobra.Command {
	var base string
	var landing bool
	cmd := &cobra.Command{
		Use:   "verify <NNNNN>",
		Short: "Grade a job by running verify in its worktree (run by rotor, not by hand)",
		Long: "Run each verify command from rotor.toml, in order, in the worktree this runs in, check the files the\n" +
			"branch changes since --base against the job's touches, and write the verdict to $" + grade.EnvVerdict + "\n" +
			"(else " + grade.VerdictDir + "/<NNNNN>.json): satisfied when every command passes, else needs_revision.\n" +
			"Files outside touches are a warning, not a failure. With --landing it verifies the commit an auto-accept\n" +
			"would push instead, with no touches check, and writes the verdict to $" + grade.EnvVerdict + ".",
		Hidden: true,
		Args:   cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			id, err := jobArg(args)
			if err != nil {
				return err
			}
			cfg, err := a.open(ctx)
			if err != nil {
				return err
			}
			f, err := job.Find(cfg.Data, id.Job)
			if err != nil {
				return err
			}
			// The job's repo's verify commands and main checkout, whichever repo --dir is in.
			if cfg, err = cfg.ForRepo(f.Repo); err != nil {
				return err
			}
			dir, err := a.git.Run(ctx, a.dir, "rev-parse", "--show-toplevel")
			if err != nil {
				return err
			}
			if landing {
				return verifyLanding(cmd, a, cfg.Verify, dir, id.String())
			}
			if base == "" {
				if base, err = a.git.Run(ctx, cfg.Root, "rev-parse", "--abbrev-ref", "HEAD"); err != nil {
					return fmt.Errorf("find the base branch: %w", err)
				}
			}
			out, err := a.git.Run(ctx, dir, "diff", "--name-only", base+"...HEAD", "--")
			if err != nil {
				return fmt.Errorf("list the changed files: %w", err)
			}
			var changed []string
			for line := range strings.SplitSeq(out, "\n") {
				if line != "" {
					changed = append(changed, line)
				}
			}
			globs := f.Touches()
			check := grade.VerifyCheck{Dir: dir, Commands: cfg.Verify, Touches: len(globs) > 0, Out: a.stdout}
			if check.Touches {
				check.Outside = touches.Outside(globs, changed)
			}
			v := grade.RunVerify(ctx, check)
			path := os.Getenv(grade.EnvVerdict)
			if path == "" {
				path = grade.VerdictPath(cfg.Data, id)
			}
			if err := writeVerdict(path, v); err != nil {
				return err
			}
			fmt.Fprintf(a.stdout, "%s: %s (%d/%d criteria met)\n", id, v.Verdict, v.Met(), len(v.Criteria))
			return nil
		},
	}
	cmd.Flags().StringVar(&base, "base", "", "the branch the job's changes are diffed against (default: the main checkout's branch)")
	cmd.Flags().BoolVar(&landing, "landing", false, "verify the commit an auto-accept would push, checked out here: no touches check, verdict to $"+grade.EnvVerdict)
	return cmd
}

// verifyLanding runs commands in dir, the landing worktree of job id (an auto-accept's pre-push
// verify, merge.Verifier), and writes the verdict to $ROTOR_VERDICT, which it requires. The
// changes were graded already, so it checks no touches.
func verifyLanding(cmd *cobra.Command, a *app, commands []string, dir, id string) error {
	path := os.Getenv(grade.EnvVerdict)
	if path == "" {
		return fmt.Errorf("--landing needs $%s, the verdict's path (rotor sets it)", grade.EnvVerdict)
	}
	v := grade.RunVerify(cmd.Context(), grade.VerifyCheck{Dir: dir, Commands: commands, Out: a.stdout})
	if err := writeVerdict(path, v); err != nil {
		return err
	}
	fmt.Fprintf(a.stdout, "%s landing: %s (%d/%d criteria met)\n", id, v.Verdict, v.Met(), len(v.Criteria))
	return nil
}

// writeVerdict writes v to path whole, so rotor never reads half a verdict.
func writeVerdict(path string, v grade.Verdict) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
