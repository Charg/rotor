package grade

import (
	"context"
	_ "embed"
	"fmt"
	"strings"
	"text/template"

	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/ticket"
)

// FeaturePrompt is the built-in prompt of a grader judging one ticket of a feature.
//
//go:embed feature-grader-prompt.md
var FeaturePrompt string

// FeaturePromptData is what the feature grader prompt uses.
type FeaturePromptData struct {
	ID         string // the ticket, 00003/02
	Title      string
	TicketPath string
	// Feature is the feature's serial (00003); SpecPath its spec.
	Feature      string
	FeatureTitle string
	SpecPath     string
	Branch       string
	Worktree     string
	Base         string
	Result       string // the feature worker's result notes
	Verdict      string
	// Commits are the ticket's commits (its Rotor-Ticket trailer), newest first.
	Commits []string
	Verify  []string
	Problem string
}

// RenderFeaturePrompt renders the feature grader prompt.
func RenderFeaturePrompt(data FeaturePromptData) (string, error) {
	tmpl, err := template.New("feature-grader-prompt.md").Option("missingkey=error").Parse(FeaturePrompt)
	if err != nil {
		return "", fmt.Errorf("feature grader prompt: %w", err)
	}
	var b strings.Builder
	if err := tmpl.Execute(&b, data); err != nil {
		return "", fmt.Errorf("feature grader prompt: %w", err)
	}
	return strings.TrimSpace(b.String()), nil
}

// FeatureTab is the name of the tab a feature ticket's grader runs in: g-<NNNNN>-<NN>.
func FeatureTab(id ticket.ID) string { return fmt.Sprintf("g-%05d-%02d", id.Feature, id.Number) }

// gradeFeature takes the next grading step for grading feature serial. Each of its tickets gets a
// grader of its own, all running at once in the feature's worktree, each in a short-lived tab and
// recorded under .rotor/graders/<NNNNN>-<NN>.json with the feature's round (Round of its
// ticket.FeatureID). A step starts the graders this round lacks, collects the verdicts of those
// that finished (closing their tabs; an unusable verdict gets one more grader, then counts as
// failed), and once every ticket has a verdict combines them (Combine):
//
//   - satisfied: the feature moves to review.
//   - failed: the feature fails.
//   - needs_revision: within max_attempts, the worker gets the feedback grouped by ticket (saved for
//     the next worker when it is gone), the tickets that need it go back from done to ready, and the
//     feature goes back to in-progress with one more attempt. Past max_attempts the feature fails.
//
// The feature's own record (.rotor/graders/<NNNNN>.json) remembers the feedback went out, so a
// restart never sends it twice.
func (g *Grader) gradeFeature(ctx context.Context, serial int) (string, error) {
	root := g.root()
	f, err := feature.Find(root, serial)
	if err != nil {
		return "", err
	}
	if f.Status != ticket.Grading {
		return "", fmt.Errorf("feature %s is %s, not %s", f.ID(), f.Status, ticket.Grading)
	}
	fid := ticket.FeatureID(serial)
	round, err := Round(root, fid)
	if err != nil {
		return "", err
	}
	var notes []string
	pending := false
	verdicts := make([]Verdict, len(f.Tickets))
	for i, t := range f.Tickets {
		v, note, err := g.stepFeatureTicket(ctx, f, t, round)
		if note != "" {
			notes = append(notes, note)
		}
		if err != nil {
			// The graders started so far are recorded: the next step starts only the rest.
			return strings.Join(notes, "; "), err
		}
		if v == nil {
			pending = true
			continue
		}
		verdicts[i] = *v
	}
	if pending {
		return strings.Join(notes, "; "), nil
	}
	return strings.Join(notes, "; "), g.applyFeature(ctx, f, round, verdicts)
}

// stepFeatureTicket takes ticket t's grading step in feature f's round: it returns t's verdict once
// there is one to act on, else nil and a note on what it did ("" if nothing).
func (g *Grader) stepFeatureTicket(ctx context.Context, f *feature.Feature, t *ticket.Ticket, round int) (*Verdict, string, error) {
	root := g.root()
	rec, err := LoadRecord(root, t.ID)
	if err != nil {
		return nil, "", err
	}
	if rec.Terminal == "" || rec.Round != round {
		addr, err := g.startFeatureGrader(ctx, f, t, Record{Round: round})
		if err != nil {
			return nil, "", fmt.Errorf("%s: %w", t.ID, err)
		}
		return nil, fmt.Sprintf("grader %s for %s", addr, t.ID), nil
	}
	if rec.Done {
		if rec.Unusable != "" {
			return unusable(rec.Unusable), "", nil
		}
		v, err := ReadVerdict(root, t.ID)
		if err != nil {
			return nil, "", fmt.Errorf("%s: verdict changed after it was accepted: %w", t.ID, err)
		}
		return &v, "", nil
	}

	// A grader was started this round. Wait for it to finish its turn.
	term, err := g.D.Core.Get(ctx, rec.Terminal)
	switch {
	case hc.IsKind(err, hc.KindNotFound):
	case err != nil:
		return nil, "", err
	case Busy(term):
		return nil, "", nil
	case term.Live() && term.LiveState().Phase == hc.PhaseIdle && term.Turn <= rec.Turn:
		// Idle, but not since the prompt went in: a stale idle.
		return nil, "", nil
	}

	v, verr := ReadVerdict(root, t.ID)
	if err := g.clear(ctx, t.ID, rec); err != nil {
		return nil, "", err
	}
	if verr != nil {
		problem := describe(verr)
		if rec.Retries == 0 {
			addr, err := g.startFeatureGrader(ctx, f, t, Record{Round: round, Retries: 1, Problem: problem})
			if err != nil {
				return nil, "", fmt.Errorf("%s: %w", t.ID, err)
			}
			return nil, fmt.Sprintf("%s: %s; retrying with grader %s", t.ID, problem, addr), nil
		}
		rec.Done, rec.Unusable = true, problem
		if err := saveRecord(root, t.ID, rec); err != nil {
			return nil, "", err
		}
		return unusable(problem), fmt.Sprintf("%s: grader gave no usable verdict twice: %s", t.ID, problem), nil
	}
	rec.Done = true
	if err := saveRecord(root, t.ID, rec); err != nil {
		return nil, "", err
	}
	return &v, "", nil
}

// unusable is the verdict of a ticket whose graders gave no usable verdict twice.
func unusable(problem string) *Verdict {
	return &Verdict{Verdict: Failed, Feedback: "grader gave no usable verdict twice: " + problem}
}

// startFeatureGrader starts a grader for ticket t of feature f.
func (g *Grader) startFeatureGrader(ctx context.Context, f *feature.Feature, t *ticket.Ticket, rec Record) (string, error) {
	root := g.root()
	plan := dispatch.FeaturePlanFor(g.D.Config, f)
	worktree, branch := or(f.Worktree, plan.Worktree), or(f.Branch, plan.Branch)
	base, err := g.base(ctx)
	if err != nil {
		return "", err
	}
	commits, err := feature.TicketCommits(ctx, g.D.Git, root, branch, t.ID)
	if err != nil {
		return "", fmt.Errorf("find the ticket's commits: %w", err)
	}
	prompt, err := RenderFeaturePrompt(FeaturePromptData{
		ID: t.ID.String(), Title: t.Title, TicketPath: t.Path,
		Feature: f.ID(), FeatureTitle: f.Title(), SpecPath: f.Path,
		Branch: branch, Worktree: worktree, Base: base,
		Result: feature.ResultPath(root, f.Serial), Verdict: VerdictPath(root, t.ID),
		Commits: commits, Verify: g.D.Config.Verify, Problem: rec.Problem,
	})
	if err != nil {
		return "", err
	}
	return g.launch(ctx, job{
		id: t.ID, tab: FeatureTab(t.ID), worktree: worktree, prompt: prompt,
		labels: map[string]string{hc.LabelFeature: f.ID()},
	}, rec)
}

// applyFeature acts on feature f's combined verdict, verdicts[i] being f.Tickets[i]'s.
func (g *Grader) applyFeature(ctx context.Context, f *feature.Feature, round int, verdicts []Verdict) error {
	root := g.root()
	kinds := make([]string, len(verdicts))
	met, total := 0, 0
	for i, v := range verdicts {
		kinds[i] = v.Verdict
		met, total = met+v.Met(), total+len(v.Criteria)
	}
	// which lists the tickets whose verdict is kind, with the first line of their feedback.
	which := func(kind string) (ids []string, items []TicketFeedback) {
		for i, v := range verdicts {
			if v.Verdict == kind {
				t := f.Tickets[i]
				ids = append(ids, t.ID.String()+": "+firstLine(v.Feedback))
				items = append(items, TicketFeedback{ID: t.ID, Title: t.Title, Feedback: v.Feedback})
			}
		}
		return ids, items
	}
	criteria := fmt.Sprintf("%d/%d criteria met", met, total)

	switch Combine(kinds) {
	case Satisfied:
		return g.finishFeature(f, ticket.Review,
			fmt.Sprintf("satisfied: %d ticket%s, %s", len(f.Tickets), plural(len(f.Tickets), "s"), criteria), nil)
	case Failed:
		ids, _ := which(Failed)
		return g.finishFeature(f, ticket.Failed, "grader: failed ("+criteria+"): "+strings.Join(ids, "; "), nil)
	}

	ids, items := which(NeedsRevision)
	limit := g.D.Config.MaxAttempts
	if f.Attempts >= limit {
		return g.finishFeature(f, ticket.Failed, fmt.Sprintf("needs revision after %d attempts (max_attempts %d): %s",
			f.Attempts, limit, strings.Join(ids, "; ")), nil)
	}
	n := f.Attempts + 1
	reopen := make([]string, len(items))
	for i, it := range items {
		reopen[i] = fmt.Sprintf("%02d", it.ID.Number)
	}
	detail := fmt.Sprintf("needs revision (%s), attempt %d/%d: tickets %s back to ready", criteria, n, limit, strings.Join(reopen, ", "))

	fid := ticket.FeatureID(f.Serial)
	rec, err := LoadRecord(root, fid)
	if err != nil {
		return err
	}
	if !rec.Sent || rec.Round != round {
		text := FeatureFeedback(n, limit, items)
		sent, err := g.sendFeedback(ctx, f.Worker, text)
		if err != nil {
			return err
		}
		if !sent {
			// The reconciler replaces the worker; its successor gets the feedback in its first prompt.
			if err := ticket.SaveFeedback(root, fid, text); err != nil {
				return err
			}
			detail += "; worker " + f.Worker + " is gone, feedback saved for the next worker"
		}
		if err := saveRecord(root, fid, Record{Round: round, Sent: true}); err != nil {
			return err
		}
	}
	for _, it := range items {
		t := f.Ticket(it.ID.Number)
		if t == nil || t.Status != ticket.Done {
			continue // reopened by an earlier step that stopped short
		}
		if _, _, err := ticket.Transition(root, ticket.Request{
			ID: t.ID, From: ticket.Done, To: ticket.Ready, Actor: ticket.Rotor,
			Detail: fmt.Sprintf("needs revision: feature %s attempt %d/%d", f.ID(), n, limit),
		}); err != nil {
			return err
		}
	}
	return g.finishFeature(f, ticket.InProgress, detail, func(f *feature.Feature) error {
		f.SetAttempts(n)
		return nil
	})
}

// finishFeature moves feature f out of grading and forgets the round's records.
func (g *Grader) finishFeature(f *feature.Feature, to ticket.Status, detail string, edit func(*feature.Feature) error) error {
	root := g.root()
	if _, _, err := feature.Transition(root, feature.Request{
		Serial: f.Serial, From: ticket.Grading, To: to, Actor: ticket.Rotor, Detail: detail, Edit: edit,
	}); err != nil {
		return err
	}
	for _, t := range f.Tickets {
		if err := removeRecord(root, t.ID); err != nil {
			return err
		}
	}
	return removeRecord(root, ticket.FeatureID(f.Serial))
}
