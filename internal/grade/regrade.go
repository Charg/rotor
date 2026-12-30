package grade

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Charg/rotor/internal/home"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/ticket"
	"github.com/Charg/rotor/internal/touches"
)

// Kept is a ticket's last satisfied verdict and the branch HEAD it was graded at. Unlike a grading
// Record it survives the job leaving grading, so a resubmission can keep the verdict of a ticket
// it didn't touch (Regrade). It lives at KeptPath and is removed when the ticket gets a verdict
// other than satisfied.
type Kept struct {
	// Head is the commit of the job's branch the ticket's grader judged.
	Head string `json:"head"`
	// Round is the grading round that gave the verdict.
	Round   int     `json:"round"`
	Verdict Verdict `json:"verdict"`
	// Config is the fingerprint of what the ticket was graded under (Fingerprint): its grader's
	// command and prompt template, and its title and body. "" in a file from before fingerprints,
	// which counts as unchanged.
	Config string `json:"config,omitempty"`
}

// KeptPath is <data>/state/graded/<NNNNN>-<NN>.json, ticket id's Kept.
func KeptPath(data string, id ticket.ID) string {
	return filepath.Join(data, home.State, "graded", fmt.Sprintf("%05d-%02d.json", id.Job, id.Number))
}

// LoadKept reads ticket id's Kept; ok is false when it has none.
func LoadKept(data string, id ticket.ID) (k Kept, ok bool, err error) {
	path := KeptPath(data, id)
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Kept{}, false, nil
	}
	if err != nil {
		return Kept{}, false, err
	}
	if err := json.Unmarshal(b, &k); err != nil {
		return Kept{}, false, fmt.Errorf("%s: %w", path, err)
	}
	return k, true, nil
}

// saveKept writes ticket id's Kept, only when its content changes (a write under state/ wakes the
// reconciler).
func saveKept(data string, id ticket.ID, k Kept) error {
	return writeJSON(KeptPath(data, id), k)
}

// writeJSON writes v to path as indented JSON, creating its directory, only when the content
// changes (a write under state/ wakes the reconciler).
func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, b) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// recordVerdict keeps subject id's verdict v, given by the grader in rec: it is saved at its
// RoundVerdictPath for good and, for a ticket, remembered for the next round: a satisfied verdict
// is saved as its Kept, with the head and the config the grader was launched under, any other
// clears it.
func recordVerdict(data string, id ticket.ID, rec Record, v Verdict) error {
	if err := writeJSON(RoundVerdictPath(data, id, rec.Round), v); err != nil {
		return fmt.Errorf("save round %d's verdict: %w", rec.Round, err)
	}
	if id.IsJob() {
		return nil
	}
	if v.Verdict != Satisfied || rec.Head == "" {
		return removeAt(KeptPath(data, id))
	}
	return saveKept(data, id, Kept{Head: rec.Head, Round: rec.Round, Verdict: v, Config: rec.Config})
}

// Regrade splits a resubmitted job's tickets into those to grade again and those that keep their
// last satisfied verdict. dir is any checkout of the repository and branch the job's branch;
// graded maps a ticket to the HEAD its satisfied verdict was given at (Kept.Head).
//
// A ticket is kept only when it has a graded HEAD that is an ancestor of the branch, no commit
// since it carries the ticket's Rotor-Ticket trailer, and no file the worker changed since
// matches the ticket's files: its touches globs (touches.Match) plus the files its own commits
// changed. The files the worker changed are those of the branch's own non-merge commits since the
// graded HEAD and, of each merge commit, only the files resolved by hand (`git diff-tree --cc`), so a clean
// merge from the default branch keeps every ticket.
func Regrade(ctx context.Context, git job.Git, dir, branch string, tickets []*ticket.Ticket, graded map[ticket.ID]string) (regrade, keep []ticket.ID, err error) {
	changedSince := map[string][]string{} // by graded HEAD
	for _, t := range tickets {
		ok, err := keepTicket(ctx, git, dir, branch, t, graded[t.ID], changedSince)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", t.ID, err)
		}
		if ok {
			keep = append(keep, t.ID)
		} else {
			regrade = append(regrade, t.ID)
		}
	}
	return regrade, keep, nil
}

func keepTicket(ctx context.Context, git job.Git, dir, branch string, t *ticket.Ticket, head string, changedSince map[string][]string) (bool, error) {
	if head == "" {
		return false, nil
	}
	if _, err := git.Run(ctx, dir, "merge-base", "--is-ancestor", head, branch); err != nil {
		// Not an ancestor (a force-push), or gone: grade again.
		return false, nil
	}
	fresh, err := job.TicketCommits(ctx, git, dir, head+".."+branch, t.ID)
	if err != nil {
		return false, err
	}
	if len(fresh) > 0 {
		return false, nil
	}
	changed, ok := changedSince[head]
	if !ok {
		if changed, err = WorkerChanges(ctx, git, dir, head, branch); err != nil {
			return false, err
		}
		changedSince[head] = changed
	}
	if len(changed) == 0 {
		return true, nil
	}
	own, err := job.TicketCommits(ctx, git, dir, branch, t.ID)
	if err != nil {
		return false, err
	}
	var ownFiles []string
	if len(own) > 0 {
		out, err := git.Run(ctx, dir, append([]string{"log", "--no-walk", "--format=", "--name-only"}, append(own, "--")...)...)
		if err != nil {
			return false, fmt.Errorf("list its commits' files: %w", err)
		}
		ownFiles = lines(out)
	}
	for _, f := range changed {
		if slices.Contains(ownFiles, f) || slices.ContainsFunc(t.Touches, func(g string) bool { return touches.Match(g, f) }) {
			return false, nil
		}
	}
	return true, nil
}

// WorkerChanges lists the files the worker changed in from..to: those of the non-merge commits on
// to's first-parent line (a merged branch's own commits aren't the worker's), and of each merge on
// it only the ones whose conflicts were resolved by hand. Review keeps an approval with it too
// (review.Stage).
func WorkerChanges(ctx context.Context, git job.Git, dir, from, to string) ([]string, error) {
	rng := from + ".." + to
	out, err := git.Run(ctx, dir, "log", "--first-parent", "--no-merges", "--format=", "--name-only", rng, "--")
	if err != nil {
		return nil, fmt.Errorf("list the changed files: %w", err)
	}
	files := lines(out)
	out, err = git.Run(ctx, dir, "rev-list", "--first-parent", "--merges", rng, "--")
	if err != nil {
		return nil, fmt.Errorf("list the merges: %w", err)
	}
	for _, m := range lines(out) {
		out, err := git.Run(ctx, dir, "diff-tree", "--cc", "--no-commit-id", "--name-only", m)
		if err != nil {
			return nil, fmt.Errorf("list merge %s's resolved files: %w", m, err)
		}
		files = append(files, lines(out)...)
	}
	slices.Sort(files)
	return slices.Compact(files), nil
}

func lines(s string) []string {
	var out []string
	for l := range strings.SplitSeq(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}
