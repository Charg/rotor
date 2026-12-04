package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/reconcile"
)

// newGradeVerifyCmd is `rotor grade verify`, the plain command rotor runs instead of a grader agent
// for a kind graded by verify alone (feature.GradeVerify).
func newGradeVerifyCmd(a *app) *cobra.Command {
	var base string
	cmd := &cobra.Command{
		Use:   "verify <NNNNN>",
		Short: "Grade a feature by running verify in its worktree (run by rotor, not by hand)",
		Long: "Run each verify command from rotor.toml, in order, in the worktree this runs in, check the files the\n" +
			"branch changes since --base against the feature's touches, and write the verdict to $" + grade.EnvVerdict + "\n" +
			"(else " + grade.VerdictDir + "/<NNNNN>.json): satisfied when every command passes, else needs_revision.\n" +
			"Files outside touches are a warning, not a failure.",
		Hidden: true,
		Args:   cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			id, err := featureArg(args)
			if err != nil {
				return err
			}
			root, err := a.root(ctx)
			if err != nil {
				return err
			}
			cfg, err := config.Load(root)
			if err != nil {
				return err
			}
			f, err := feature.Find(root, id.Feature)
			if err != nil {
				return err
			}
			dir, err := a.git.Run(ctx, a.dir, "rev-parse", "--show-toplevel")
			if err != nil {
				return err
			}
			if base == "" {
				if base, err = a.git.Run(ctx, root, "rev-parse", "--abbrev-ref", "HEAD"); err != nil {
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
			touches := f.Touches()
			check := grade.VerifyCheck{Dir: dir, Commands: cfg.Verify, Touches: len(touches) > 0, Out: a.stdout}
			if check.Touches {
				check.Outside = reconcile.Outside(touches, changed)
			}
			v := grade.RunVerify(ctx, check)
			path := os.Getenv(grade.EnvVerdict)
			if path == "" {
				path = grade.VerdictPath(root, id)
			}
			if err := writeVerdict(path, v); err != nil {
				return err
			}
			fmt.Fprintf(a.stdout, "%s: %s (%d/%d criteria met)\n", id, v.Verdict, v.Met(), len(v.Criteria))
			return nil
		},
	}
	cmd.Flags().StringVar(&base, "base", "", "the branch the feature's changes are diffed against (default: the main checkout's branch)")
	return cmd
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
