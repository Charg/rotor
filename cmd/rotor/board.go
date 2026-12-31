package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Charg/rotor/internal/board"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/home"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/ticket"
	"github.com/Charg/rotor/internal/tui"
)

// boardSchema is boardJSON's version. It goes up only when a field is removed or changes meaning,
// never when one is added: another front end reads the document (internal/board's package doc).
const boardSchema = 1

// coreTimeout bounds how long rotor board --json waits for the core before calling it down.
const coreTimeout = 5 * time.Second

// boardJSON is the document rotor board --json prints: internal/board's decisions, described in the
// command's help. Every key is always there but those jobJSON omits: a list with nothing in it is
// [], an object that doesn't apply is null.
type boardJSON struct {
	Schema       int             `json:"schema"`
	Version      string          `json:"version"`
	Project      string          `json:"project"`
	Data         string          `json:"data"`
	At           time.Time       `json:"at"`
	Core         string          `json:"core"`
	Reconciler   *reconcilerJSON `json:"reconciler"`
	Paused       *pausedJSON     `json:"paused"`
	Limited      *limitedJSON    `json:"limited"`
	OpenConcerns int             `json:"open_concerns"`
	Problems     []string        `json:"problems"`
	Sections     []sectionJSON   `json:"sections"`
}

type reconcilerJSON struct {
	CheckedAt time.Time `json:"checked_at"`
	Stale     bool      `json:"stale"`
}

type pausedJSON struct {
	By string    `json:"by"`
	At time.Time `json:"at"`
}

type limitedJSON struct {
	Text string `json:"text"`
	// Lifts is null for a hold only rotor resume clears.
	Lifts *time.Time `json:"lifts"`
}

type sectionJSON struct {
	ID    board.Section  `json:"id"`
	Title string         `json:"title"`
	Count int            `json:"count"`
	Jobs  []boardJobJSON `json:"jobs"`
}

type boardJobJSON struct {
	jobJSON
	// Since is when the job entered its status, null when nothing says.
	Since          *time.Time     `json:"since"`
	Callout        *calloutJSON   `json:"callout"`
	State          *stateJSON     `json:"state"`
	Held           *heldJSON      `json:"held"`
	PRStatus       *prStatusJSON  `json:"pr_status"`
	WorkerTerminal *terminalJSON  `json:"worker_terminal"`
	Actions        []board.Action `json:"actions"`
}

type calloutJSON struct {
	Text string `json:"text"`
	// On is the ticket a question was asked on, null for one on the job itself.
	On      *ticket.ID     `json:"on"`
	Actions []board.Action `json:"actions"`
}

type stateJSON struct {
	Kind  board.LineKind `json:"kind"`
	Text  string         `json:"text"`
	Tone  board.Tone     `json:"tone"`
	Stale bool           `json:"stale"`
}

type heldJSON struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
	// On are the jobs whose touches overlap its own.
	On    []ticket.ID `json:"on"`
	Since time.Time   `json:"since"`
	Stale bool        `json:"stale"`
}

type prStatusJSON struct {
	Name      string     `json:"name"`
	URL       string     `json:"url"`
	Text      string     `json:"text"`
	Tone      board.Tone `json:"tone"`
	AutoMerge bool       `json:"auto_merge"`
	Stale     bool       `json:"stale"`
}

type terminalJSON struct {
	Address string   `json:"address"`
	Phase   hc.Phase `json:"phase"`
}

// openBoard opens the board: bare rotor, and rotor board.
func (a *app) openBoard(ctx context.Context) error {
	cfg, err := a.open(ctx)
	if err != nil {
		return err
	}
	return tui.Board(ctx, cfg, Version(), cachedLatest())
}

func newBoardCmd(a *app) *cobra.Command {
	var asJSON, all bool
	cmd := &cobra.Command{
		Use:   "board",
		Short: "Open the board, or print what it shows as JSON (--json)",
		Long: `Open the board, as rotor alone does.

--json prints what the board shows as one JSON document instead, for another front end. It is a
snapshot: run it again when the project's files change. It takes no lock and writes nothing, so it
works beside a running board.

  schema         1; goes up only when a field is removed or changes meaning, so ignore unknown fields
  version        rotor's version
  project, data  the project's name and its data directory
  at             when the document was made
  core           "up", or "down" when herdr-core doesn't answer: the rest is then from files alone
  reconciler     checked_at, its last check, and stale: nothing is reconciling; null before the first
  paused         by and at, while rotor is paused, else null
  limited        text and lifts, while the account hold is up, else null
  open_concerns  how many concerns are open
  problems       files that didn't load, as text
  sections       needs-you, running, queued, drafts, done, in that order: id, title, count and jobs;
                 done has no jobs without --all

A job has every field of rotor job ls --json, and:

  since            when it entered its status
  callout          what it waits on a person for: text, on (the ticket a question is on) and actions;
                   set exactly on the jobs under needs-you
  state            the state its card shows: kind, text, tone, stale
  held             why the reconciler holds it back: kind, text, on (overlapping jobs), since, stale
  pr_status        its PR: name, url, text ("" until rotor has read it), tone, auto_merge, stale
  worker_terminal  its worker's address and phase
  actions          what a person can do with it now, by name, in the board's order

An object that doesn't apply is null, a list with nothing in it []. stale means nothing has checked
it lately. tone is good, working, waiting, warn, bad or muted.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if asJSON {
				return a.printBoard(cmd.Context(), all)
			}
			if all {
				return errors.New("--all needs --json")
			}
			return a.openBoard(cmd.Context())
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print what the board shows as JSON")
	cmd.Flags().BoolVar(&all, "all", false, "with --json, list the done jobs too")
	return cmd
}

// printBoard prints the board as JSON. It only reads: a front end that runs it on every change under
// the data directory would otherwise loop. So it takes no lock (lock.Try creates its file) and
// checks the data directory's owner without claiming it.
func (a *app) printBoard(ctx context.Context, all bool) error {
	cfg, err := a.load(ctx)
	if err != nil {
		return err
	}
	if err := checkHomeWith(cfg, home.Check); err != nil {
		return err
	}
	files, err := board.Load(cfg.Data)
	if err != nil {
		return err
	}
	s := &board.State{Files: files, Config: cfg}
	if s.Mirror, err = coreTerminals(ctx, cfg.Project); err != nil {
		fmt.Fprintln(a.stderr, "core down:", err)
	}
	s.CoreUp, s.Now = err == nil, time.Now()
	return a.printJSON(boardToJSON(s, all))
}

// coreTerminals lists the project's terminals.
func coreTerminals(ctx context.Context, project string) (hc.Mirror, error) {
	ctx, cancel := context.WithTimeout(ctx, coreTimeout)
	defer cancel()
	core, err := newCore(ctx)
	if err != nil {
		return hc.Mirror{}, err
	}
	terms, err := core.List(ctx, hc.ListParams{All: true, Labels: map[string]string{hc.LabelProject: project}})
	if err != nil {
		return hc.Mirror{}, err
	}
	m := hc.Mirror{Terminals: make(map[string]hc.Terminal, len(terms))}
	for _, t := range terms {
		m.Terminals[t.Address] = t
	}
	return m, nil
}

func boardToJSON(s *board.State, all bool) boardJSON {
	out := boardJSON{
		Schema: boardSchema, Version: Version(), Project: s.Config.Project, Data: s.Config.Data, At: s.Now,
		Core: "down", OpenConcerns: len(s.OpenConcerns()), Problems: problems(s.Files),
	}
	if s.CoreUp {
		out.Core = "up"
	}
	if d := s.Decision(); d != nil {
		out.Reconciler = &reconcilerJSON{CheckedAt: d.Checked, Stale: s.DecisionStale()}
	}
	if p := s.Files.Paused; p != nil {
		out.Paused = &pausedJSON{By: p.By, At: p.At}
	}
	if l := s.Files.Limit; l != nil {
		out.Limited = &limitedJSON{Text: l.String()}
		if !l.Lifts.IsZero() {
			out.Limited.Lifts = &l.Lifts
		}
	}
	by := map[board.Section][]*job.Job{}
	for _, f := range s.Jobs() {
		sec := s.Section(f)
		by[sec] = append(by[sec], f)
	}
	p := s.Config.ProjectOf()
	for _, id := range board.Sections {
		sec := sectionJSON{ID: id, Title: id.Title(), Count: len(by[id]), Jobs: []boardJobJSON{}}
		if id != board.Done || all {
			for _, f := range by[id] {
				sec.Jobs = append(sec.Jobs, boardJobToJSON(p, s, f))
			}
		}
		out.Sections = append(out.Sections, sec)
	}
	return out
}

func boardJobToJSON(p *config.Project, s *board.State, f *job.Job) boardJobJSON {
	out := boardJobJSON{jobJSON: jobToJSON(p, f), Actions: nonNil(s.Actions(f))}
	if since, ok := s.Files.Since[ticket.JobID(f.Serial)]; ok {
		out.Since = &since
	}
	if c, ok := s.Callout(f); ok {
		out.Callout = &calloutJSON{Text: c.Text, Actions: nonNil(c.Actions)}
		if c.On != (ticket.ID{}) {
			out.Callout.On = &c.On
		}
	}
	if l := s.Line(f); l.Kind != "" {
		out.State = &stateJSON{Kind: l.Kind, Tone: l.Tone, Stale: l.Stale}
		// Staleness has its own field.
		l.Stale = false
		out.State.Text = l.String()
	}
	if h, ok := s.Held(f); ok {
		out.Held = &heldJSON{Kind: string(h.Kind), Text: h.Text, On: nonNil(h.On), Since: h.Since, Stale: h.Stale}
	}
	if pr, ok := s.PR(f); ok {
		out.PRStatus = &prStatusJSON{Name: pr.Name, URL: pr.URL, Text: pr.Text, Tone: pr.Tone, AutoMerge: pr.AutoMerge, Stale: pr.Stale}
	}
	if t, ok := s.Worker(f); ok {
		out.WorkerTerminal = &terminalJSON{Address: t.Address, Phase: t.LiveState().Phase}
	}
	return out
}

// problems are the files of f that didn't load, one line of text each.
func problems(f board.Files) []string {
	out := []string{}
	for _, p := range f.Store.Problems {
		out = append(out, p.Error())
	}
	if f.Err != nil {
		for line := range strings.Lines(f.Err.Error()) {
			out = append(out, strings.TrimSpace(line))
		}
	}
	return out
}
