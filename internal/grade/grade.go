// Package grade runs a grader on a submitted ticket and acts on its verdict.
//
// Grading takes several reconciler passes, so Grade is one idempotent step. The first step of a
// round (one submission) starts a grader in a temporary g-<NN> tab of the ticket's worktree and
// records it in .rotor/graders/<NNNNN>-<NN>.json. A later step, once the grader has finished its
// turn, exited or gone, reads .rotor/verdicts/<NNNNN>-<NN>.json, removes the grader's terminal and
// tab, and moves the ticket: satisfied → review, needs_revision → in-progress with the feedback sent
// to the worker (bounded by max_attempts), failed → failed. A missing or invalid verdict gets one
// more grader, then fails the ticket.
//
// The round is the number of in-progress → grading moves in the event log, so a record left by an
// earlier round (or a board killed mid-step) is recognised as stale and never acted on twice.
package grade

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/template"
	"time"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/ticket"
)

// Grader environment, besides dispatch.SessionEnv blanked out.
const (
	EnvRoot    = dispatch.EnvRoot
	EnvVerdict = "ROTOR_VERDICT"
)

// DefaultPrompt is the built-in grader prompt template. [grader].prompt in rotor.toml names a file,
// relative to the main checkout, that replaces it.
//
//go:embed grader-prompt.md
var DefaultPrompt string

// PromptData is what a grader prompt template can use.
type PromptData struct {
	ID         string // 00001/04
	Title      string
	TicketPath string // absolute, in the main checkout
	SpecPath   string // the feature's spec.md, or ""
	Branch     string
	Worktree   string
	Base       string // what the branch is diffed against
	Result     string // the worker's result notes
	Verdict    string // where the grader writes its verdict
	Verify     []string
	// Problem is why the previous grader's verdict was unusable, on a retry; else "".
	Problem string
}

// RenderPrompt renders the grader prompt: the template file at override (relative to root) when
// set, else DefaultPrompt.
func RenderPrompt(root, override string, data PromptData) (string, error) {
	text, name := DefaultPrompt, "grader-prompt.md"
	if override != "" {
		path := override
		if !filepath.IsAbs(path) {
			path = filepath.Join(root, path)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("grader prompt: %w", err)
		}
		text, name = string(b), path
	}
	tmpl, err := template.New(name).Option("missingkey=error").Parse(text)
	if err != nil {
		return "", fmt.Errorf("grader prompt: %w", err)
	}
	var b strings.Builder
	if err := tmpl.Execute(&b, data); err != nil {
		return "", fmt.Errorf("grader prompt: %w", err)
	}
	return strings.TrimSpace(b.String()), nil
}

// cleanupTimeout bounds undoing a grader that failed to start.
const cleanupTimeout = time.Minute

// Busy reports whether a grader terminal is still at it: booting, working, or blocked on a person.
// An idle, errored or exited grader is done with its turn (or will never finish it).
func Busy(term hc.Terminal) bool {
	if !term.Live() {
		return false
	}
	switch term.LiveState().Phase {
	case hc.PhaseBooting, hc.PhaseWorking, hc.PhaseBlocked:
		return true
	}
	return false
}

// Grader grades tickets. It starts graders the way the Dispatcher starts workers: same core, app,
// space, timings and environment scrubbing.
type Grader struct {
	D *dispatch.Dispatcher
}

func (g *Grader) root() string { return g.D.Config.Root }

// Grade takes the next grading step for a grading ticket and describes it for the event log ("" when
// there was nothing to do yet, or the step was a transition, which logs itself).
func (g *Grader) Grade(ctx context.Context, id ticket.ID) (string, error) {
	root := g.root()
	t, err := ticket.Find(root, id)
	if err != nil {
		return "", err
	}
	if t.Status != ticket.Grading {
		return "", fmt.Errorf("ticket %s is %s, not %s", id, t.Status, ticket.Grading)
	}
	round, err := Round(root, id)
	if err != nil {
		return "", err
	}
	rec, err := LoadRecord(root, id)
	if err != nil {
		return "", err
	}
	if rec.Terminal == "" || rec.Round != round {
		addr, err := g.start(ctx, t, Record{Round: round})
		if err != nil {
			return "", err
		}
		return "grader " + addr, nil
	}

	// A grader was started this round. Wait for it to finish its turn.
	term, err := g.D.Core.Get(ctx, rec.Terminal)
	switch {
	case hc.IsKind(err, hc.KindNotFound):
	case err != nil:
		return "", err
	case Busy(term):
		return "", nil
	case term.Live() && term.LiveState().Phase == hc.PhaseIdle && term.Turn <= rec.Turn && !rec.Done:
		// Idle, but not since the prompt went in: a stale idle.
		return "", nil
	}

	v, verr := ReadVerdict(root, id)
	if verr != nil && rec.Done {
		return "", fmt.Errorf("verdict changed after it was accepted: %w", verr)
	}
	if verr != nil {
		problem := describe(verr)
		if err := g.clear(ctx, t, rec); err != nil {
			return "", err
		}
		if rec.Retries == 0 {
			addr, err := g.start(ctx, t, Record{Round: round, Retries: 1, Problem: problem})
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("%s; retrying with grader %s", problem, addr), nil
		}
		return "", g.finish(t, ticket.Failed, "grader gave no usable verdict twice: "+problem, nil)
	}
	return g.apply(ctx, t, rec, v)
}

// describe turns a verdict read error into a reason.
func describe(err error) string {
	if errors.Is(err, fs.ErrNotExist) {
		return "no verdict written"
	}
	return "invalid verdict: " + err.Error()
}

// apply acts on a valid verdict: removes the grader and moves the ticket.
func (g *Grader) apply(ctx context.Context, t *ticket.Ticket, rec Record, v Verdict) (string, error) {
	root := g.root()
	if !rec.Done {
		if err := g.clear(ctx, t, rec); err != nil {
			return "", err
		}
		rec.Done = true
		if err := saveRecord(root, t.ID, rec); err != nil {
			return "", err
		}
	}
	met := fmt.Sprintf("%d/%d criteria met", v.Met(), len(v.Criteria))
	switch v.Verdict {
	case Satisfied:
		return "", g.finish(t, ticket.Review, "satisfied ("+met+")", nil)
	case Failed:
		return "", g.finish(t, ticket.Failed, "grader: failed ("+met+"): "+firstLine(v.Feedback), nil)
	}
	limit := g.D.Config.MaxAttempts
	if t.Attempts >= limit {
		return "", g.finish(t, ticket.Failed,
			fmt.Sprintf("needs revision after %d attempts (max_attempts %d): %s", t.Attempts, limit, firstLine(v.Feedback)), nil)
	}
	n := t.Attempts + 1
	detail := fmt.Sprintf("needs revision (%s), attempt %d/%d", met, n, limit)
	if !rec.Sent {
		sent, err := g.sendFeedback(ctx, t, n, v.Feedback)
		if err != nil {
			return "", err
		}
		if !sent {
			detail += "; worker " + t.Worker + " is gone, feedback not sent"
		}
		rec.Sent = true
		if err := saveRecord(root, t.ID, rec); err != nil {
			return "", err
		}
	}
	return "", g.finish(t, ticket.InProgress, detail, func(tk *ticket.Ticket) error {
		tk.SetAttempts(n)
		return nil
	})
}

// Feedback is the message a worker gets with a needs_revision verdict: a line naming the attempt,
// then the grader's feedback verbatim.
func Feedback(attempt, limit int, feedback string) string {
	return fmt.Sprintf("rotor: revision attempt %d/%d. The grader's feedback follows; address it, commit, "+
		"update $ROTOR_RESULT and run `rotor ticket submit` again.\n\n%s", attempt, limit, feedback)
}

// sendFeedback sends the worker its feedback. It reports false when the worker is gone (finished
// or removed): the ticket then goes back to in-progress anyway and the reconciler replaces it.
func (g *Grader) sendFeedback(ctx context.Context, t *ticket.Ticket, attempt int, feedback string) (bool, error) {
	if t.Worker == "" {
		return false, nil
	}
	w, err := g.D.Core.Get(ctx, t.Worker)
	switch {
	case hc.IsKind(err, hc.KindNotFound):
		return false, nil
	case err != nil:
		return false, err
	case !w.Live():
		return false, nil
	}
	// Type only into an idle worker; "done" is idle too (it finished its turn while unseen).
	word := hc.StatusIdle
	if w.Status != nil && w.Status.State == hc.StatusDone {
		word = hc.StatusDone
	}
	_, err = g.D.Core.Send(ctx, hc.SendParams{
		Terminal: t.Worker, Text: Feedback(attempt, g.D.Config.MaxAttempts, feedback), If: word,
	})
	switch {
	case err == nil:
		return true, nil
	case hc.IsKind(err, hc.KindNotFound), hc.IsKind(err, hc.KindFinished):
		return false, nil
	default:
		return false, fmt.Errorf("send feedback to worker %s: %w", t.Worker, err)
	}
}

// finish moves the ticket out of grading and forgets the round's record.
func (g *Grader) finish(t *ticket.Ticket, to ticket.Status, detail string, edit func(*ticket.Ticket) error) error {
	root := g.root()
	if _, _, err := ticket.Transition(root, ticket.Request{
		ID: t.ID, From: ticket.Grading, To: to, Actor: ticket.Rotor, Detail: detail, Edit: edit,
	}); err != nil {
		return err
	}
	return removeRecord(root, t.ID)
}

// start clears any grader left over, removes a stale verdict, starts a grader in a g-<NN> tab of
// the ticket's worktree, waits for it to boot, sends its prompt and records it.
func (g *Grader) start(ctx context.Context, t *ticket.Ticket, rec Record) (string, error) {
	root := g.root()
	old, err := LoadRecord(root, t.ID)
	if err != nil {
		return "", err
	}
	if err := g.clear(ctx, t, old); err != nil {
		return "", err
	}
	if err := os.Remove(VerdictPath(root, t.ID)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if err := os.MkdirAll(filepath.Join(root, VerdictDir), 0o755); err != nil {
		return "", err
	}
	plan := dispatch.PlanFor(g.D.Config, t)
	worktree, branch := or(t.Worktree, plan.Worktree), or(t.Branch, plan.Branch)
	base, err := g.base(ctx)
	if err != nil {
		return "", err
	}
	data := PromptData{
		ID: t.ID.String(), Title: t.Title, TicketPath: t.Path, Branch: branch, Worktree: worktree, Base: base,
		Result: ticket.ResultPath(root, t.ID), Verdict: VerdictPath(root, t.ID), Verify: g.D.Config.Verify,
		Problem: rec.Problem,
	}
	if spec := filepath.Join(filepath.Dir(filepath.Dir(t.Path)), "spec.md"); fileExists(spec) {
		data.SpecPath = spec
	}
	prompt, err := RenderPrompt(root, g.D.Config.Grader.Prompt, data)
	if err != nil {
		return "", err
	}
	space, _, err := g.D.Space(ctx)
	if err != nil {
		return "", err
	}
	term, tab, err := app.OpenTerminalTab(ctx, g.D.App, g.D.Core, space, fmt.Sprintf("g-%02d", t.ID.Number), hc.RunParams{
		Argv: slices.Clone(g.D.Config.Grader.Command),
		Cwd:  worktree,
		Env:  dispatch.AgentEnv(map[string]string{EnvRoot: root, EnvVerdict: VerdictPath(root, t.ID)}),
		Labels: map[string]string{
			hc.LabelProject: g.D.Config.Project, hc.LabelRole: hc.RoleGrader, hc.LabelTicket: t.ID.String(),
		},
	}, app.ShowTimeout(g.D.ShowTimeout), app.ShowPoll(g.D.Poll))
	if err != nil {
		return "", fmt.Errorf("start grader: %w", err)
	}
	undo := func(err error) (string, error) {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
		defer cancel()
		return "", errors.Join(err, app.CloseTerminalTab(cleanup, g.D.App, g.D.Core, term.Address, tab.ID))
	}
	if err := g.D.Boot(ctx, term.Address); err != nil {
		return undo(fmt.Errorf("grader %s: %w", term.Address, err))
	}
	sent, err := g.D.Core.Send(ctx, hc.SendParams{Terminal: term.Address, Text: prompt, If: hc.StatusIdle})
	if err != nil {
		return undo(fmt.Errorf("grader %s: send prompt: %w", term.Address, err))
	}
	rec.Terminal, rec.Space, rec.Tab, rec.Turn = term.Address, space, tab.ID, sent.Turn
	if tab.ID == "" {
		rec.Space = ""
	}
	if err := saveRecord(root, t.ID, rec); err != nil {
		return undo(err)
	}
	return term.Address, nil
}

// clear removes the grader in rec and any other grader terminal labelled with the ticket, with
// their tabs.
func (g *Grader) clear(ctx context.Context, t *ticket.Ticket, rec Record) error {
	terms, err := g.D.Core.List(ctx, hc.ListParams{All: true, Labels: map[string]string{
		hc.LabelProject: g.D.Config.Project, hc.LabelRole: hc.RoleGrader, hc.LabelTicket: t.ID.String(),
	}})
	if err != nil {
		return err
	}
	tabOf := map[string]string{}
	var addrs []string
	add := func(addr, tab string) {
		if addr == "" {
			return
		}
		if _, ok := tabOf[addr]; !ok {
			addrs = append(addrs, addr)
		}
		if tab != "" {
			tabOf[addr] = tab
		}
	}
	add(rec.Terminal, rec.Tab)
	for _, term := range terms {
		add(term.Address, term.Label(app.LabelTab))
	}
	var errs []error
	for _, addr := range addrs {
		errs = append(errs, app.CloseTerminalTab(ctx, g.D.App, g.D.Core, addr, tabOf[addr]))
	}
	return errors.Join(errs...)
}

// base is what the ticket's branch is diffed against: the Dispatcher's Base, else the branch the
// main checkout has out.
func (g *Grader) base(ctx context.Context) (string, error) {
	if g.D.Base != "" {
		return g.D.Base, nil
	}
	out, err := g.D.Git.Run(ctx, g.root(), "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return "", fmt.Errorf("find the base branch: %w", err)
	}
	return strings.TrimSpace(out), nil
}

// Round is the number of times id has gone in-progress → grading: which submission a grader judges.
func Round(root string, id ticket.ID) (int, error) {
	evs, err := events.Read(root)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, e := range evs {
		if e.Ticket == id.String() && e.From == string(ticket.InProgress) && e.To == string(ticket.Grading) {
			n++
		}
	}
	return n, nil
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func or(v, def string) string {
	if v == "" {
		return def
	}
	return v
}
