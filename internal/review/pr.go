package review

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/doctor"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/ticket"
)

// PR states as gh reports them.
const (
	StateOpen   = "OPEN"
	StateClosed = "CLOSED"
	StateMerged = "MERGED"
)

// AwaitingLocal starts the event-log notice that a review feature waits for a person to accept it.
const AwaitingLocal = "awaiting local merge"

// Watcher is the reconciler's review hook (reconcile.ReviewWatcher).
type Watcher struct {
	Config config.Config
	Git    gitx.Git
	GH     GH
	// Core reaches the worker when the PR's checks fail. Nil means no core: the message waits for
	// the next worker.
	Core hc.API
	// Now is the clock for stall timing (default time.Now).
	Now func() time.Time
}

// WatchReview takes the next review step for a review feature and describes it for the event log
// ("" when nothing changed, or the step was a transition or feature update, which log themselves).
//
//   - local (configured, or pr/auto with no remote): once per stay in review, a notice that the
//     feature waits for a person to accept it (board key m, `rotor feature merge`).
//   - pr/auto, no PR recorded yet: push the branch, adopt the PR open for it or open one, enable
//     auto-merge for auto when the default branch passes doctor's safety check, and record the PR.
//   - pr/auto with a PR: merged → done, closed without merging → failed, open → watchOpen: a
//     conflict with the base sends the feature back to its worker (a PR round, capped by
//     max_pr_rounds), a branch behind its base is updated once per head, and failing required checks
//     are rerun once per head commit, a second failure sending the feature back to in-progress with
//     the failing checks and their log tail for the worker (see checkPR).
func (w *Watcher) WatchReview(ctx context.Context, id ticket.ID) (string, error) {
	t, err := find(w.Config, id)
	if err != nil {
		return "", err
	}
	target, err := Resolve(ctx, w.Git, w.Config)
	if err != nil {
		return "", err
	}
	switch {
	case target.Policy == config.MergeLocal:
		return w.notifyLocal(t, target)
	case t.PR == "":
		return "", w.open(ctx, t, target)
	}
	return w.poll(ctx, t, target)
}

// notifyLocal returns the awaiting-local-merge notice unless it was logged since t went to review.
func (w *Watcher) notifyLocal(t subject, target Target) (string, error) {
	evs, err := events.Read(w.Config.Root)
	if err != nil {
		return "", err
	}
	id := t.ID.String()
	for _, e := range slices.Backward(evs) {
		if e.Ticket != id {
			continue
		}
		if strings.Contains(e.Detail, AwaitingLocal) {
			return "", nil
		}
		if e.To == string(ticket.Review) && e.From != string(ticket.Review) {
			break
		}
	}
	msg := fmt.Sprintf("%s of %s into %s: press m on the board or run `%s`", AwaitingLocal, t.Branch, target.Base, t.mergeCmd())
	if warn := target.FallbackWarning(); warn != "" {
		msg += " (" + warn + ")"
	}
	return msg, nil
}

// pr is one entry of `gh pr list --json url,state,headRefOid`, or what poll reads with
// `gh pr view`, which adds its mergeability and review decision.
type pr struct {
	URL              string `json:"url"`
	State            string `json:"state"`
	HeadRefOid       string `json:"headRefOid"`
	Mergeable        string `json:"mergeable"`
	MergeStateStatus string `json:"mergeStateStatus"`
	ReviewDecision   string `json:"reviewDecision"`
}

// open pushes t's branch, finds or opens its PR, enables auto-merge for auto and records the PR in
// the feature. Every step is safe to repeat: until the PR is recorded, the next pass does
// it again and adopts the PR it opened.
func (w *Watcher) open(ctx context.Context, t subject, target Target) error {
	root := w.Config.Root
	b := t.Branch
	if _, err := w.Git.Run(ctx, root, "push", "--quiet", target.Remote, "refs/heads/"+b+":refs/heads/"+b); err != nil {
		return fmt.Errorf("push %s: %w", b, err)
	}
	tip, err := w.Git.Run(ctx, root, "rev-parse", "refs/heads/"+b)
	if err != nil {
		return err
	}
	url, state, err := w.find(ctx, b, tip)
	if err != nil {
		return err
	}
	detail := "PR " + url + " adopted"
	if url == "" {
		body, err := w.body(ctx, t)
		if err != nil {
			return err
		}
		out, err := w.GH.Run(ctx, root, "pr", "create", "--head", b, "--base", target.Base, "--title", t.Title, "--body", body)
		if err != nil {
			return fmt.Errorf("open a PR for %s: %w", b, err)
		}
		if url = lastURL(out); url == "" {
			return fmt.Errorf("gh pr create printed no PR URL: %q", strings.TrimSpace(string(out)))
		}
		state, detail = StateOpen, "PR "+url+" opened"
	}
	if target.Policy == config.MergeAuto && state == StateOpen {
		detail += "; " + w.enableAuto(ctx, url, target.Base)
	}
	_, err = t.move(root, ticket.Review, "review: "+detail, change{PR: &url})
	return err
}

// find returns the PR to adopt for head branch b: the open one, else one merged at tip (opened and
// merged before rotor recorded it). Closed PRs, and PRs merged from an earlier attempt, are left
// alone. url is "" when there is none.
func (w *Watcher) find(ctx context.Context, b, tip string) (url, state string, err error) {
	out, err := w.GH.Run(ctx, w.Config.Root, "pr", "list", "--head", b, "--state", "all", "--json", "url,state,headRefOid")
	if err != nil {
		return "", "", fmt.Errorf("look for a PR from %s: %w", b, err)
	}
	var prs []pr
	if err := json.Unmarshal(out, &prs); err != nil {
		return "", "", fmt.Errorf("gh pr list: %w", err)
	}
	for _, p := range prs {
		if p.State == StateOpen {
			return p.URL, p.State, nil
		}
	}
	for _, p := range prs {
		if p.State == StateMerged && p.HeadRefOid == tip {
			return p.URL, p.State, nil
		}
	}
	return "", "", nil
}

// enableAuto turns on squash auto-merge for the PR at url if base passes doctor's safety check, and
// says what it did. A refusal or failure leaves the PR for a person to merge; it is not an error.
func (w *Watcher) enableAuto(ctx context.Context, url, base string) string {
	if _, err := doctor.AutoMergeSafe(ctx, w.GH, w.Config.Root, base); err != nil {
		return "auto-merge not enabled (" + err.Error() + "): merge it by hand"
	}
	if _, err := w.GH.Run(ctx, w.Config.Root, "pr", "merge", url, "--auto", "--squash"); err != nil {
		return "auto-merge not enabled (" + firstLine(err.Error()) + "): merge it by hand"
	}
	return "auto-merge enabled"
}

// poll moves t on when its PR is merged or closed, and watches it while it is open (watchOpen).
func (w *Watcher) poll(ctx context.Context, t subject, target Target) (string, error) {
	out, err := w.GH.Run(ctx, w.Config.Root, "pr", "view", t.PR, "--json", "state,headRefOid,mergeable,mergeStateStatus,reviewDecision")
	if err != nil {
		return "", fmt.Errorf("check PR %s: %w", t.PR, err)
	}
	var p pr
	if err := json.Unmarshal(out, &p); err != nil {
		return "", fmt.Errorf("gh pr view: %w", err)
	}
	switch p.State {
	case StateMerged:
		_, err := t.move(w.Config.Root, ticket.Done, "PR merged: "+t.PR, change{})
		return "", err
	case StateClosed:
		_, err := t.move(w.Config.Root, ticket.Failed, "PR closed without merging: "+t.PR, change{})
		return "", err
	case StateOpen:
		return w.watchOpen(ctx, t, target, p)
	}
	return "", fmt.Errorf("PR %s: unknown state %q", t.PR, p.State)
}

// body is t's PR body (FeatureBody).
func (w *Watcher) body(ctx context.Context, t subject) (string, error) {
	root := w.Config.Root
	result, err := os.ReadFile(feature.ResultPath(root, t.ID.Feature))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	commits := map[int][]string{}
	for _, tk := range t.Feature.Tickets {
		shas, err := feature.TicketCommits(ctx, w.Git, root, t.Branch, tk.ID)
		if err != nil {
			return "", fmt.Errorf("find %s's commits: %w", tk.ID, err)
		}
		commits[tk.ID.Number] = shas
	}
	return FeatureBody(string(result), t.Feature, commits), nil
}

// FeatureBody is a feature's PR body: the worker's result notes, then a line naming the feature and
// a list of its tickets, each with its commits (newest first, as commits gives them by ticket
// number).
func FeatureBody(result string, f *feature.Feature, commits map[int][]string) string {
	result = strings.TrimSpace(result)
	if result == "" {
		result = "(the worker left no result notes)"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n\n---\nrotor feature %s: %s\n\nTickets:\n", result, f.ID(), f.Title())
	for _, t := range f.Tickets {
		fmt.Fprintf(&b, "- %s: %s", t.ID, t.Title)
		shas := commits[t.ID.Number]
		if len(shas) == 0 {
			b.WriteString(" (no commit)")
		}
		for i, sha := range shas {
			sep := ", "
			if i == 0 {
				sep = " - "
			}
			b.WriteString(sep + sha)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// lastURL returns the last line of out that is a URL: gh pr create prints the new PR's.
func lastURL(out []byte) string {
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	for _, l := range slices.Backward(lines) {
		if l = strings.TrimSpace(l); strings.HasPrefix(l, "https://") || strings.HasPrefix(l, "http://") {
			return l
		}
	}
	return ""
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}
