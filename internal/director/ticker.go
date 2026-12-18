package director

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/home"
	"github.com/Charg/rotor/internal/role"
	"github.com/Charg/rotor/internal/ticket"
)

// ErrTicking is Start's error while goal's tick is still running or starting, or hasn't been
// collected.
var ErrTicking = errors.New("a tick is running")

// TickTab is the app tab a goal's ticks run in: d-<slug>.
func TickTab(slug string) string { return "d-" + slug }

// ResultPath is tick n's $ROTOR_RESULT: state/director/<slug>/results/<NNNN>.json.
func ResultPath(data, slug string, n int) string {
	return filepath.Join(data, goal.StateDir, slug, "results", fmt.Sprintf("%04d.json", n))
}

// Note is one of a goal's steering notes (steering.md, "## n<k> <time>" and its text).
type Note struct {
	ID   string
	N    int
	At   time.Time
	Text string
}

var noteHeadRe = regexp.MustCompile(`(?m)^## n(\d+) (\S+)[ \t]*$`)

// SteeringNotes are goal g's steering notes, in file order.
func SteeringNotes(g *goal.Goal) ([]Note, error) {
	b, err := os.ReadFile(filepath.Join(g.Dir, goal.SteeringFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	s := string(b)
	heads := noteHeadRe.FindAllStringSubmatchIndex(s, -1)
	var notes []Note
	for i, h := range heads {
		end := len(s)
		if i+1 < len(heads) {
			end = heads[i+1][0]
		}
		n, _ := strconv.Atoi(s[h[2]:h[3]])
		at, _ := time.Parse(time.RFC3339, s[h[4]:h[5]])
		notes = append(notes, Note{ID: "n" + strconv.Itoa(n), N: n, At: at, Text: strings.TrimSpace(s[h[1]:end])})
	}
	return notes, nil
}

// Ticker starts goal directors' ticks.
type Ticker struct {
	// D is the project's dispatcher: its Config is the project's (Data, the repos), Core and App.
	D *dispatch.Dispatcher
	// Now is the clock (default time.Now).
	Now func() time.Time
	// Cost is a session's dollars (default: its transcript, internal/cost).
	Cost func(session string) (float64, error)
}

func (t Ticker) now() time.Time {
	if t.Now != nil {
		return t.Now()
	}
	return time.Now()
}

func (t Ticker) data() string { return t.D.Config.Data }

// Start starts the tick a planned. Under the ticket lock it refuses (ErrTicking) while a director
// terminal of the goal is live, a started record names no terminal yet (StartingFor), or the last
// tick's record isn't collected; otherwise it closes the goal's finished director terminals and
// writes the tick record (TickPath: n one more than the log's start notes and the last record,
// the triggers, the steering notes after the last acknowledged one) before anything starts. Then
// it starts DirectorCommand (goal.md's model) in the primary repo's main checkout, in tab
// TickTab, labelled hc.RoleDirector, hc.LabelGoal and hc.LabelTick, with ROTOR_ROLE=director,
// ROTOR_GOAL, ROTOR_TICK, ROTOR_RESULT, ROTOR_PROJECT and ROTOR_JOBS, boots it, types the prompt
// and records the terminal, tab, session and turn. A failed start puts the old record back and
// closes what it opened. It returns the tick's start note (StartNote), which the caller logs on
// the goal's event key.
func (t Ticker) Start(ctx context.Context, a Action) (string, error) {
	slug := a.Goal
	g, rec, old, hadOld, err := t.claim(ctx, slug, a)
	if err != nil {
		return "", err
	}
	restore := func(err error) (string, error) {
		if hadOld {
			return "", errors.Join(err, writeJSON(TickPath(t.data(), slug), old))
		}
		return "", errors.Join(err, os.Remove(TickPath(t.data(), slug)))
	}
	term, tab, session, err := t.launch(ctx, g, &rec)
	if err != nil {
		return restore(err)
	}
	if err := writeJSON(TickPath(t.data(), slug), rec); err != nil {
		cleanup, cancel := app.Rollback(ctx)
		defer cancel()
		return restore(errors.Join(err, app.CloseTerminalTab(cleanup, t.D.App, t.D.Core, term, tab)))
	}
	return StartNote(rec.N, term, session), nil
}

// claim writes the tick record for a under the ticket lock, returning the goal, the record, and
// the record it replaced (hadOld) for a failed start to put back.
func (t Ticker) claim(ctx context.Context, slug string, a Action) (g *goal.Goal, rec, old TickRecord, hadOld bool, err error) {
	unlock, err := ticket.Lock(t.data())
	if err != nil {
		return nil, rec, old, false, err
	}
	defer unlock()
	if g, err = goal.Load(t.data(), slug); err != nil {
		return nil, rec, old, false, err
	}
	if g.Status != goal.Active {
		return nil, rec, old, false, fmt.Errorf("goal %s is %s: only an active goal ticks", slug, g.Status)
	}
	if old, hadOld, err = ReadTick(t.data(), slug); err != nil {
		return nil, rec, old, false, err
	}
	now := t.now().UTC()
	if hadOld && old.State == "" && (old.Terminal != "" || now.Sub(old.Started) < StartingFor) {
		return nil, rec, old, false, fmt.Errorf("goal %s: %w: tick %d isn't collected", slug, ErrTicking, old.N)
	}
	terms, err := t.D.Core.List(ctx, hc.ListParams{All: true, Labels: map[string]string{
		hc.LabelProject: t.D.Config.Project, hc.LabelRole: hc.RoleDirector, hc.LabelGoal: slug,
	}})
	if err != nil {
		return nil, rec, old, false, err
	}
	var errs []error
	for _, term := range terms {
		// A collected tick's terminal whose close failed is closed below; any other live one runs.
		collected := hadOld && old.State != "" && term.Address == old.Terminal
		if term.Live() && !collected {
			return nil, rec, old, false, fmt.Errorf("goal %s: %w in terminal %s", slug, ErrTicking, term.Address)
		}
	}
	for _, term := range terms {
		errs = append(errs, app.CloseTerminalTab(ctx, t.D.App, t.D.Core, term.Address, term.Label(app.LabelTab)))
	}
	if err := errors.Join(errs...); err != nil {
		return nil, rec, old, false, err
	}
	evs, err := events.Read(t.data())
	if err != nil {
		return nil, rec, old, false, err
	}
	notes, err := SteeringNotes(g)
	if err != nil {
		return nil, rec, old, false, err
	}
	rec = TickRecord{N: max(TickStarts(evs, slug), old.N) + 1, Triggers: a.Triggers, Retry: a.Retry, Since: now, Started: now,
		NotesSeen: old.NotesSeen}
	if hadOld && (a.Retry || old.State == TickRefused) {
		// The same triggers again: new ones since the failed tick started stay pending for later.
		rec.Since, rec.Problem = old.Since, old.Problem
		if old.State == TickRefused {
			rec.Retry = old.Retry
		}
	}
	for _, n := range notes {
		if n.N > rec.NotesSeen {
			rec.Notes = append(rec.Notes, n.ID)
		}
	}
	return g, rec, old, hadOld, writeJSON(TickPath(t.data(), slug), rec)
}

// launch starts rec's tick of goal g and types its prompt, filling rec's terminal, tab, session and
// turn. It closes what it opened on failure.
func (t Ticker) launch(ctx context.Context, g *goal.Goal, rec *TickRecord) (term, tabID, session string, err error) {
	cfg := t.D.Config
	prim, err := cfg.ForRepo("")
	if err != nil {
		return "", "", "", err
	}
	prompt, err := t.prompt(g, *rec)
	if err != nil {
		return "", "", "", err
	}
	argv, session := dispatch.ExpandSession(cfg.DirectorCommand(g.Model))
	if len(argv) == 0 {
		return "", "", "", errors.New("no director command: set [director] command")
	}
	space, _, err := t.D.Space(ctx)
	if err != nil {
		return "", "", "", err
	}
	n := strconv.Itoa(rec.N)
	result := ResultPath(t.data(), g.Slug, rec.N)
	if err := os.MkdirAll(filepath.Dir(result), 0o755); err != nil {
		return "", "", "", err
	}
	env := dispatch.AgentEnv(map[string]string{
		role.Env: role.Director, role.GoalEnv: g.Slug, role.TickEnv: n, dispatch.EnvResult: result,
		home.ProjectEnv: cfg.Project, home.JobsEnv: filepath.Join(t.data(), home.Jobs),
	})
	tm, tab, err := app.OpenTerminalTab(ctx, t.D.App, t.D.Core, space, TickTab(g.Slug), hc.RunParams{
		Argv: argv, Cwd: prim.Root, Env: env, Name: cfg.Project + "-" + TickTab(g.Slug),
		Labels: map[string]string{hc.LabelProject: cfg.Project, hc.LabelRole: hc.RoleDirector, hc.LabelGoal: g.Slug, hc.LabelTick: n},
	}, app.ShowTimeout(t.D.ShowTimeout), app.ShowPoll(t.D.Poll))
	if err != nil {
		return "", "", "", fmt.Errorf("start director tick: %w", err)
	}
	undo := func(err error) (string, string, string, error) {
		cleanup, cancel := app.Rollback(ctx)
		defer cancel()
		return "", "", "", errors.Join(err, app.CloseTerminalTab(cleanup, t.D.App, t.D.Core, tm.Address, tab.ID))
	}
	if err := t.D.Boot(ctx, tm.Address); err != nil {
		return undo(fmt.Errorf("director %s: %w", tm.Address, err))
	}
	sent, err := hc.SendWhenReady(ctx, t.D.Core, hc.SendParams{Terminal: tm.Address, Text: prompt})
	if err == nil && sent.Outcome != hc.SendDelivered {
		err = fmt.Errorf("it is %s", sent)
	}
	if err != nil {
		return undo(fmt.Errorf("director %s: send prompt: %w", tm.Address, err))
	}
	rec.Terminal, rec.Tab, rec.Session, rec.Turn = tm.Address, tab.ID, session, sent.Result.Turn
	return tm.Address, tab.ID, session, nil
}

// prompt renders rec's first prompt.
func (t Ticker) prompt(g *goal.Goal, rec TickRecord) (string, error) {
	notes, err := SteeringNotes(g)
	if err != nil {
		return "", err
	}
	d := TickPromptData{Goal: g.Slug, Tick: rec.N, Retry: rec.Retry, Problem: rec.Problem, GoalPath: g.Path,
		NotesPath: filepath.Join(g.Dir, goal.NotesFile), ResultPath: ResultPath(t.data(), g.Slug, rec.N), Triggers: rec.Triggers}
	for _, n := range notes {
		if n.N > rec.NotesSeen {
			d.Steering = append(d.Steering, n)
		}
	}
	return RenderTickPrompt(d)
}
