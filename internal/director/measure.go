package director

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hook"
	"github.com/Charg/rotor/internal/ticket"
)

// DefaultTimeout bounds a measure whose goal sets no measure.timeout.
const DefaultTimeout = 15 * time.Minute

// StartingFor is how long a record without a terminal counts as a start in progress: another
// start is refused meanwhile. Past it the start is taken to have died.
const StartingFor = 2 * time.Minute

// ErrNoMeasure is a goal without a measure command.
var ErrNoMeasure = errors.New("no measure")

// ErrMeasuring is a start refused because the goal's measure is already running.
var ErrMeasuring = errors.New("measure already running")

// ParseMeasure reads a measure command's stdout: its last non-empty line is either
// {"passing":N,"total":M} (total > 0, 0 <= passing <= total) or a bare number (total 0). Anything
// else is an error, recorded as a Point with Err. Earlier lines are the command's own chatter and
// ignored, so a test runner's output can precede the result.
func ParseMeasure(out []byte) (passing, total float64, err error) {
	lines := bytes.Split(bytes.TrimSpace(out), []byte("\n"))
	last := strings.TrimSpace(string(lines[len(lines)-1]))
	if last == "" {
		return 0, 0, errors.New("measure printed nothing")
	}
	if strings.HasPrefix(last, "{") {
		var v struct {
			Passing *float64 `json:"passing"`
			Total   *float64 `json:"total"`
		}
		if err := json.Unmarshal([]byte(last), &v); err != nil {
			return 0, 0, errors.New("measure's last line is not JSON: " + err.Error())
		}
		if v.Passing == nil || v.Total == nil || !finite(*v.Passing) || !finite(*v.Total) ||
			*v.Total <= 0 || *v.Passing < 0 || *v.Passing > *v.Total {
			return 0, 0, errors.New("measure's JSON needs 0 <= passing <= total and total > 0: " + clip(last))
		}
		return *v.Passing, *v.Total, nil
	}
	n, err := strconv.ParseFloat(last, 64)
	if err != nil || !finite(n) {
		return 0, 0, errors.New("measure's last line is neither JSON nor a finite number: " + clip(last))
	}
	return n, 0, nil
}

// finite reports whether v is neither NaN nor infinite: a point must marshal to JSON.
func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// MaxErr is the most characters of a run's output or error a Point's Err keeps, so measure.jsonl
// lines stay short.
const MaxErr = 200

// clip is s cut to MaxErr characters, marked when cut.
func clip(s string) string {
	if r := []rune(s); len(r) > MaxErr {
		return string(r[:MaxErr]) + "…"
	}
	return s
}

// MeasureTab is the app tab of goal slug's measure.
func MeasureTab(slug string) string { return "m-" + slug }

// RecordPath is goal slug's measure record, <data>/state/director/<slug>/measure.json.
func RecordPath(data, slug string) string {
	return filepath.Join(data, goal.StateDir, slug, "measure.json")
}

// Record is a goal's latest measure run (RecordPath).
type Record struct {
	// Head is the commit it measures: the measure repo's default branch's head at the start.
	Head    string    `json:"head"`
	Repo    string    `json:"repo,omitempty"`
	Started time.Time `json:"started"`
	// Terminal and Tab are the measurer's, once started; Tab is "" headless.
	Terminal string `json:"terminal,omitempty"`
	Tab      string `json:"tab,omitempty"`
	// Finished is set, with the run's Point, once --run appended it.
	Finished *time.Time  `json:"finished,omitempty"`
	Point    *goal.Point `json:"point,omitempty"`
}

// ReadRecord reads goal slug's measure record; ok is false when there is none.
func ReadRecord(data, slug string) (r Record, ok bool, err error) {
	b, err := os.ReadFile(RecordPath(data, slug))
	if errors.Is(err, fs.ErrNotExist) {
		return Record{}, false, nil
	}
	if err != nil {
		return Record{}, false, err
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return Record{}, false, fmt.Errorf("%s: %w", RecordPath(data, slug), err)
	}
	return r, true, nil
}

func writeRecord(data, slug string, r Record) error {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	path := RecordPath(data, slug)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return ticket.WriteAtomic(path, append(b, '\n'))
}

// Measurer starts and runs goals' measures.
type Measurer struct {
	// D is the project's dispatcher: its Config is the project's (Data, the repos), Core, App and Git.
	D *dispatch.Dispatcher
	// Rotor is the rotor binary the terminal runs (default: this one).
	Rotor string
	// Now is the clock (default time.Now).
	Now func() time.Time
}

func (m Measurer) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

func (m Measurer) data() string { return m.D.Config.Data }

// measure loads goal slug and its measure repo's config, refusing a goal without a measure.
func (m Measurer) measure(slug string) (*goal.Goal, config.Config, error) {
	g, err := goal.Load(m.data(), slug)
	if err != nil {
		return nil, config.Config{}, err
	}
	if g.Measure == nil || strings.TrimSpace(g.Measure.Command) == "" {
		return nil, config.Config{}, fmt.Errorf("goal %s: %w: set measure.command in %s", slug, ErrNoMeasure, g.Path)
	}
	rc, err := m.D.Config.ForRepo(g.Repo)
	if err != nil {
		return nil, config.Config{}, fmt.Errorf("goal %s: %w", slug, err)
	}
	return g, rc, nil
}

// terminals lists goal slug's measurer terminals, live and finished.
func (m Measurer) terminals(ctx context.Context, slug string) ([]hc.Terminal, error) {
	return m.D.Core.List(ctx, hc.ListParams{All: true, Labels: map[string]string{
		hc.LabelProject: m.D.Config.Project, hc.LabelRole: hc.RoleMeasurer, hc.LabelGoal: slug,
	}})
}

// Live returns goal slug's live measurer terminal, if any.
func (m Measurer) Live(ctx context.Context, slug string) (hc.Terminal, bool, error) {
	terms, err := m.terminals(ctx, slug)
	if err != nil {
		return hc.Terminal{}, false, err
	}
	for _, t := range terms {
		if t.Measures(slug) {
			return t, true, nil
		}
	}
	return hc.Terminal{}, false, nil
}

// Start starts goal slug's measure in a terminal of its own running --run (see the package doc)
// and returns its record. It fails with ErrMeasuring while one runs or is starting.
func (m Measurer) Start(ctx context.Context, slug string) (Record, error) {
	_, rc, err := m.measure(slug)
	if err != nil {
		return Record{}, err
	}
	bin := m.Rotor
	if bin == "" {
		if bin, err = os.Executable(); err != nil {
			return Record{}, fmt.Errorf("find the rotor binary: %w", err)
		}
	}
	head, err := m.D.DefaultHead(ctx, rc)
	if err != nil {
		return Record{}, fmt.Errorf("goal %s: the measure repo's head: %w", slug, err)
	}
	rec, err := m.claim(ctx, slug, Record{Head: head, Repo: rc.Repo, Started: m.now().UTC()})
	if err != nil {
		return Record{}, err
	}
	space, _, err := m.D.Space(ctx)
	if err == nil {
		var term hc.Terminal
		var tab app.Tab
		term, tab, err = app.OpenTerminalTab(ctx, m.D.App, m.D.Core, space, MeasureTab(slug), hc.RunParams{
			Argv:   []string{bin, "goal", "measure", "--run", slug},
			Cwd:    rc.Root,
			Env:    dispatch.AgentEnv(nil),
			Labels: map[string]string{hc.LabelProject: m.D.Config.Project, hc.LabelRole: hc.RoleMeasurer, hc.LabelGoal: slug},
		}, app.ShowTimeout(m.D.ShowTimeout), app.ShowPoll(m.D.Poll))
		rec.Terminal, rec.Tab = term.Address, tab.ID
	}
	if err != nil {
		rerr := os.Remove(RecordPath(m.data(), slug))
		return Record{}, errors.Join(fmt.Errorf("goal %s: start the measure: %w", slug, err), rerr)
	}
	return rec, m.update(slug, func(r *Record) {
		if r.Finished == nil && r.Started.Equal(rec.Started) {
			r.Terminal, r.Tab = rec.Terminal, rec.Tab
		}
	})
}

// claim writes rec as goal slug's record under the ticket lock, unless a measurer of the goal is
// live or another start is in progress (ErrMeasuring). It closes the goal's finished measurer
// terminals with their tabs first.
func (m Measurer) claim(ctx context.Context, slug string, rec Record) (Record, error) {
	unlock, err := ticket.Lock(m.data())
	if err != nil {
		return Record{}, err
	}
	defer unlock()
	terms, err := m.terminals(ctx, slug)
	if err != nil {
		return Record{}, err
	}
	var errs []error
	for _, t := range terms {
		if t.Measures(slug) {
			return Record{}, fmt.Errorf("goal %s: %w in terminal %s", slug, ErrMeasuring, t.Address)
		}
		errs = append(errs, app.CloseTerminalTab(ctx, m.D.App, m.D.Core, t.Address, ""))
	}
	if err := errors.Join(errs...); err != nil {
		return Record{}, err
	}
	old, ok, err := ReadRecord(m.data(), slug)
	if err != nil {
		return Record{}, err
	}
	if ok && old.Finished == nil && old.Terminal == "" && rec.Started.Sub(old.Started) < StartingFor {
		return Record{}, fmt.Errorf("goal %s: %w: started at %s", slug, ErrMeasuring, old.Started.Format(time.RFC3339))
	}
	return rec, writeRecord(m.data(), slug, rec)
}

// update edits goal slug's record under the ticket lock; no record is no error.
func (m Measurer) update(slug string, edit func(*Record)) error {
	unlock, err := ticket.Lock(m.data())
	if err != nil {
		return err
	}
	defer unlock()
	r, ok, err := ReadRecord(m.data(), slug)
	if err != nil || !ok {
		return err
	}
	edit(&r)
	return writeRecord(m.data(), slug, r)
}

// Run is --run: it measures goal slug at its record's head (the default head when the record has
// finished or there is none), copying the command's output to w, appends the Point to
// measure.jsonl and marks the record finished (see the package doc). A run that produced no
// number is still a Point, with Err; err is only a failure to read the goal or record the point.
func (m Measurer) Run(ctx context.Context, slug string, w io.Writer) (goal.Point, error) {
	g, rc, err := m.measure(slug)
	if err != nil {
		return goal.Point{}, err
	}
	if w == nil {
		w = io.Discard
	}
	rec, ok, err := ReadRecord(m.data(), slug)
	if err != nil {
		return goal.Point{}, err
	}
	head := rec.Head
	if !ok || rec.Finished != nil || head == "" {
		if head, err = m.D.DefaultHead(ctx, rc); err != nil {
			return goal.Point{}, fmt.Errorf("goal %s: the measure repo's head: %w", slug, err)
		}
		rec = Record{Head: head, Repo: rc.Repo, Started: m.now().UTC()}
	}
	p := m.run(ctx, g, rc, head, w)
	if err := goal.AppendMeasure(m.data(), slug, p); err != nil {
		return p, err
	}
	done := m.now().UTC()
	if !ok || rec.Finished != nil {
		rec.Finished, rec.Point = &done, &p
		return p, writeRecord(m.data(), slug, rec)
	}
	return p, m.update(slug, func(r *Record) { r.Finished, r.Point = &done, &p })
}

// run measures goal g at head in its measure worktree of repo rc, and returns the point.
func (m Measurer) run(ctx context.Context, g *goal.Goal, rc config.Config, head string, w io.Writer) goal.Point {
	p := goal.Point{TS: m.now().UTC(), Head: head}
	if g.Measure.Hooks != nil && !*g.Measure.Hooks {
		rc.Setup, rc.Teardown = nil, nil
	}
	path := dispatch.MeasureWorktree(rc, g.Slug)
	owner := dispatch.GoalOwner(g.Slug)
	fmt.Fprintf(w, "measuring goal %s at %s in %s\n", g.Slug, short(head), path)
	// A run killed before its cleanup leaves its worktree, with whatever the measure wrote: remove
	// it rather than let AddDetached reuse it at the same head, so every run starts clean, setup
	// included.
	note, err := m.D.RemoveDetached(ctx, rc, path, owner)
	if note != "" {
		fmt.Fprintln(w, note)
	}
	if err == nil {
		err = m.D.AddDetached(ctx, rc, path, head, owner)
	}
	if err != nil {
		p.Err = "worktree: " + oneLine(err)
		fmt.Fprintln(w, p.Err)
		return p
	}
	timeout := g.Measure.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	env := dispatch.SlotEnv(map[string]string{dispatch.EnvRoot: rc.Root, dispatch.EnvWorktree: path}, m.data(), path)
	out, err := hook.OutputTo(ctx, path, env, g.Measure.Command, timeout, w)
	cleanup, cancel := app.Rollback(ctx)
	note, rerr := m.D.RemoveDetached(cleanup, rc, path, owner)
	cancel()
	if note != "" {
		fmt.Fprintln(w, note)
	}
	if rerr != nil {
		fmt.Fprintln(w, "remove the measure worktree:", rerr)
	}
	switch he, isHook := errors.AsType[*hook.Error](err); {
	case isHook:
		p.Err = he.Err.Error()
	case err != nil:
		p.Err = oneLine(err)
	default:
		if p.Passing, p.Total, err = ParseMeasure(out); err != nil {
			p.Err = err.Error()
		}
	}
	p.Err = clip(p.Err)
	if p.Err != "" {
		fmt.Fprintln(w, "measure failed:", p.Err)
	} else {
		fmt.Fprintln(w, "measure:", p)
	}
	return p
}

// oneLine is err's first line.
func oneLine(err error) string {
	line, _, _ := strings.Cut(err.Error(), "\n")
	return line
}

// short is a commit's first 12 characters.
func short(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}
