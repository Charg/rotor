package dispatch

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"text/template"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/ticket"
)

// EnvFeature names the one feature a feature's worker may act on. Its presence marks the caller as
// that feature's worker.
const EnvFeature = "ROTOR_FEATURE"

// prompts are the built-in worker prompt templates: frame.md, the part every kind shares, and
// <kind>.md, each kind's section, which defines the templates "work" (steps 1-3), "finished" (when
// to verify) and "result" (what the result holds), and may override the frame's blocks
// "conventions" (step 4), "verify" (step 5) and "after". A kind with no section of its own uses
// feature.md.
//
//go:embed prompts/*.md
var prompts embed.FS

// FeaturePlanFor returns where feature f's worker lives under cfg. Its ID is the feature's
// ticket.FeatureID.
func FeaturePlanFor(cfg config.Config, f *feature.Feature) Plan {
	key := f.ID()
	return Plan{
		ID:       ticket.FeatureID(f.Serial),
		Name:     cfg.Project + "-" + key,
		Branch:   "rotor/" + key + "-" + f.Slug,
		Worktree: filepath.Join(cfg.WorktreeDir(), key),
		Tab:      "f-" + key,
	}
}

// PromptTicket is one ticket in a feature worker's prompt.
type PromptTicket struct {
	ID    string // 00003/02
	Title string
	Path  string
}

// FeaturePromptData is what the feature worker prompt uses.
type FeaturePromptData struct {
	// Kind is the feature's playbook kind ("feature", "bug", "chore", "spike"); it chooses the prompt's kind section.
	Kind       string
	ID         string // 00003
	Title      string
	SpecPath   string
	Branch     string
	Worktree   string
	Root       string
	Result     string // $ROTOR_RESULT
	Verify     []string
	Project    string
	Redispatch bool
	// Tickets are the tickets still to do, in blocked_by order; Done are the done ones.
	Tickets, Done []PromptTicket
}

// RenderFeaturePrompt renders the feature worker prompt: the template file at override (relative to
// root) when set and the kind's playbook takes overrides (feature.Playbook.PromptOverride), else
// the built-in frame with the kind's section (prompts). An empty Kind is a feature.
func RenderFeaturePrompt(root, override string, data FeaturePromptData) (string, error) {
	const what = "worker prompt"
	p, _ := feature.PlaybookFor(data.Kind)
	if override != "" && p.PromptOverride {
		return RenderTemplate(what, "", "", root, override, data)
	}
	section := "prompts/" + p.Kind + ".md"
	if _, err := fs.Stat(prompts, section); err != nil {
		section = "prompts/" + feature.KindFeature + ".md"
	}
	tmpl, err := template.New("frame.md").Option("missingkey=error").ParseFS(prompts, "prompts/frame.md", section)
	if err != nil {
		return "", fmt.Errorf("%s: %w", what, err)
	}
	return execute(what, tmpl, data)
}

// RenderTemplate renders a prompt template with data: the file at override (relative to root) when
// set, else text, the built-in template called name. what names the prompt in errors.
func RenderTemplate(what, name, text, root, override string, data any) (string, error) {
	if override != "" {
		path := override
		if !filepath.IsAbs(path) {
			path = filepath.Join(root, path)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("%s: %w", what, err)
		}
		text, name = string(b), path
	}
	tmpl, err := template.New(name).Option("missingkey=error").Parse(text)
	if err != nil {
		return "", fmt.Errorf("%s: %w", what, err)
	}
	return execute(what, tmpl, data)
}

func execute(what string, tmpl *template.Template, data any) (string, error) {
	var b strings.Builder
	if err := tmpl.Execute(&b, data); err != nil {
		return "", fmt.Errorf("%s: %w", what, err)
	}
	return strings.TrimSpace(b.String()), nil
}

// FeatureWorkerSettings returns the settings for feature serial's worker on branch in worktree
// (workerSettings): it may check off the feature's tickets and ask about or submit the feature.
func FeatureWorkerSettings(serial int, branch, worktree string, verify []string) Settings {
	id := feature.FormatSerial(serial)
	return workerSettings(branch, worktree, verify, fmt.Sprintf(
		"rotor ticket done for the tickets of feature %s, and rotor feature submit and rotor feature ask for feature %s.", id, id))
}

// DispatchFeature starts a worker on a ready feature whose blocking features are all done: one
// worktree, one branch and one terminal for the whole feature. It moves the feature to in-progress.
// Any failure undoes the steps before it and leaves the feature ready.
func (d *Dispatcher) DispatchFeature(ctx context.Context, serial int) (Result, error) {
	return d.startFeature(ctx, serial, "")
}

// RedispatchFeature starts a new worker on an in-progress feature whose worker died, on the same
// branch and worktree, with the tickets already done listed in its prompt. It removes the dead
// worker's terminals and tabs, keeps the worktree (re-adding it on the branch if it was removed),
// logs an event whose detail starts with RedispatchDetail and leaves the feature in progress; a
// failure undoes the new worker and leaves the feature as it was.
func (d *Dispatcher) RedispatchFeature(ctx context.Context, serial int, reason string) (Result, error) {
	return d.startFeature(ctx, serial, or(reason, "worker died"))
}

func (d *Dispatcher) startFeature(ctx context.Context, serial int, redispatch string) (res Result, err error) {
	root := d.root()
	f, err := feature.Find(root, serial)
	if err != nil {
		return Result{}, err
	}
	if !f.Playbook().Dispatched {
		return Result{}, fmt.Errorf("feature %s is the concern inbox: it is never dispatched", f.ID())
	}
	want := ticket.Ready
	if redispatch != "" {
		want = ticket.InProgress
	}
	if f.Status != want {
		return Result{}, fmt.Errorf("feature %s is %s, not %s", f.ID(), f.Status, want)
	}
	plan := FeaturePlanFor(d.Config, f)
	if redispatch == "" {
		if err := featureBlockersDone(root, f); err != nil {
			return Result{}, err
		}
		if err := d.autoMergeSafe(ctx); err != nil {
			return Result{}, err
		}
	} else {
		plan.Branch, plan.Worktree = or(f.Branch, plan.Branch), or(f.Worktree, plan.Worktree)
		// Before clearWorkers removes the terminals that tell whether an earlier start got the
		// waiting answer out.
		if err := d.settleCarryover(ctx, plan.ID, f.Worker); err != nil {
			return Result{}, fmt.Errorf("settle carried-over texts: %w", err)
		}
		if err := d.clearWorkers(ctx, plan.ID, f.Worker); err != nil {
			return Result{}, fmt.Errorf("remove the dead worker: %w", err)
		}
	}
	res.Plan = plan

	var u undo
	step := "prompt"
	defer func() {
		if err == nil {
			return
		}
		// Undo on a context of its own: a dispatch cancelled because rotor is quitting must still
		// remove the worktree, branch and terminal it made.
		cleanup, cancel := app.Rollback(ctx)
		defer cancel()
		err = &StepError{Step: step, Err: err, Undo: u.run(cleanup)}
	}()

	prompt, err := RenderFeaturePrompt(root, d.Config.Worker.Prompt, d.featurePromptData(f, plan, redispatch != ""))
	if err != nil {
		return res, err
	}
	// Revision feedback and an answer the dead worker never got go to the new one.
	var feedback, waiting string
	if redispatch != "" {
		if feedback, err = ticket.PendingFeedback(root, plan.ID); err != nil {
			return res, err
		}
		if feedback != "" {
			prompt += "\n\n" + LostFeedbackNote + "\n\n" + feedback
		}
		if waiting, err = ticket.PendingAnswer(root, plan.ID); err != nil {
			return res, err
		}
		if waiting != "" {
			prompt += "\n\n" + WaitingFeatureAnswerNote + "\n\n" + waiting
		}
	}
	err = d.launch(ctx, launch{
		reuse:    redispatch != "",
		settings: FeatureWorkerSettings(serial, plan.Branch, plan.Worktree, d.Config.Verify),
		prompt:   prompt,
		env: AgentEnv(map[string]string{
			EnvFeature: f.ID(),
			EnvRoot:    root,
			EnvResult:  feature.ResultPath(root, serial),
		}),
		// Record where the texts are going before they go, so a restart after the send doesn't
		// send them twice (settleCarryover). A failed start closes the worker, so they wait again.
		beforeSend: func(addr string) error {
			for _, carried := range []struct{ path, text string }{
				{ticket.FeedbackPath(root, plan.ID), feedback}, {ticket.AnswerPath(root, plan.ID), waiting},
			} {
				if carried.text == "" {
					continue
				}
				if err := ticket.MarkSending(carried.path, addr); err != nil {
					return err
				}
				u.push(func(context.Context) error { return ticket.UnmarkSending(carried.path) })
			}
			return nil
		},
	}, &res, &u, &step)
	if err != nil {
		return res, err
	}

	step = "transition"
	edit := func(f *feature.Feature) error {
		f.SetWorker(res.Terminal)
		f.SetBranch(plan.Branch)
		f.SetWorktree(plan.Worktree)
		return nil
	}
	if redispatch != "" {
		_, _, err = feature.Update(root, serial, ticket.InProgress, ticket.Rotor,
			RedispatchDetail+": "+redispatch+"; worker "+res.Terminal, edit)
		if err == nil && feedback != "" {
			err = ticket.ClearFeedback(root, plan.ID)
		}
		if err == nil && waiting != "" {
			err = ticket.ClearAnswer(root, plan.ID)
		}
		return res, err
	}
	_, _, err = feature.Transition(root, feature.Request{
		Serial: serial, From: ticket.Ready, To: ticket.InProgress, Actor: ticket.Rotor,
		Detail: "worker " + res.Terminal, Edit: edit,
	})
	if err == nil {
		// Feedback left from an earlier run of a feature reset to ready is stale: this worker starts
		// over, and a later redispatch mustn't hand it on.
		err = ticket.ClearFeedback(root, plan.ID)
	}
	return res, err
}

// featureBlockersDone fails unless every feature blocking f is done.
func featureBlockersDone(root string, f *feature.Feature) error {
	var open []string
	for _, b := range f.BlockedBy {
		bf, err := feature.Find(root, b)
		if err != nil {
			return fmt.Errorf("blocker %s: %w", feature.FormatSerial(b), err)
		}
		if bf.Status != ticket.Done {
			open = append(open, fmt.Sprintf("%s is %s", bf.ID(), bf.Status))
		}
	}
	if len(open) > 0 {
		return fmt.Errorf("feature %s is blocked: %v", f.ID(), open)
	}
	return nil
}

func (d *Dispatcher) featurePromptData(f *feature.Feature, plan Plan, redispatch bool) FeaturePromptData {
	data := FeaturePromptData{
		Kind: f.Playbook().Kind, ID: f.ID(), Title: f.Title(), SpecPath: f.Path, Branch: plan.Branch, Worktree: plan.Worktree,
		Root: d.root(), Result: feature.ResultPath(d.root(), f.Serial), Verify: d.Config.Verify,
		Project: d.Config.Project, Redispatch: redispatch,
	}
	for _, t := range f.Ordered() {
		data.Tickets = append(data.Tickets, PromptTicket{ID: t.ID.String(), Title: t.Title, Path: t.Path})
	}
	for _, t := range f.Tickets {
		if t.Status == ticket.Done {
			data.Done = append(data.Done, PromptTicket{ID: t.ID.String(), Title: t.Title, Path: t.Path})
		}
	}
	return data
}
