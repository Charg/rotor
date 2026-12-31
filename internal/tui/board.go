package tui

import (
	"context"
	"os"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/director"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/doctor"
	"github.com/Charg/rotor/internal/escalate"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/lock"
	"github.com/Charg/rotor/internal/merge"
	"github.com/Charg/rotor/internal/reconcile"
	"github.com/Charg/rotor/internal/review"
	"github.com/Charg/rotor/internal/ship"
	"github.com/Charg/rotor/internal/ticket"
)

// Board runs the board for the project in cfg until the user quits. It takes the board lock; if
// another board or a rotor dispatch, grade or reap holds it, this one opens read-only. A core that
// can't be reached is shown as a banner, and the board keeps working from files while the subscription retries. The board that
// holds the lock also hosts the reconciler; quitting stops it, and workers keep running.
//
// version is rotor's, shown in the status bar, and latest the cached latest release beside it
// when newer (Options.Latest). It refuses to start, naming them, while any ticket is still in the per-ticket lifecycle
// (ticket.CheckLegacy), which rotor no longer runs, and with an unknown theme (ChooseTheme).
func Board(ctx context.Context, cfg config.Config, version, latest string) error {
	theme, err := ChooseTheme()
	if err != nil {
		return err
	}
	if err := ticket.CheckLegacyAt(cfg.Data); err != nil {
		return err
	}
	release, held, err := lock.Try(cfg.Data)
	if err != nil {
		return err
	}
	defer release()
	opts := Options{Project: cfg.Project, Version: version, Latest: latest, Data: cfg.Data, MaxAttempts: cfg.MaxAttempts, ReadOnly: !held, App: &app.CLI{}, Config: cfg,
		Opener: action.BrowserOpener{}, Theme: theme, Clipboard: SystemClipboard()}
	loops := []Loop{WatchFiles(cfg.Data)}
	if path, err := hc.SocketPath(); err != nil {
		opts.CoreErr = err
	} else {
		c := hc.New(path)
		opts.API = c
		loops = append(loops, WatchCore(c, cfg.Project))
		if held {
			d := NewDispatcher(cfg, c, &app.CLI{})
			opts.Reconciling, opts.Dispatcher = true, d
			loops = append(loops, Reconcile(NewReconciler(d)))
		}
	}
	return Run(ctx, New(opts), loops...)
}

// ThemeEnv names the board's theme, over the user config file's.
const ThemeEnv = "ROTOR_THEME"

// ChooseTheme is the board's theme: $ROTOR_THEME, else the user config file's theme, else the
// default. An unknown name, or a user config file that doesn't load, is an error.
func ChooseTheme() (Theme, error) {
	name := os.Getenv(ThemeEnv)
	if name == "" {
		u, err := config.LoadUser()
		if err != nil {
			return Theme{}, err
		}
		name = u.Theme
	}
	if name == "" {
		name = DefaultTheme
	}
	return ThemeNamed(name)
}

// NewDispatcher returns the dispatcher a board that holds the lock uses, for its reconciler and
// its reap key.
func NewDispatcher(cfg config.Config, core hc.API, a app.App) *dispatch.Dispatcher {
	return &dispatch.Dispatcher{Config: cfg, Core: core, App: a, Git: gitx.Git{}, GH: doctor.GHCLI{}}
}

// NewReconciler returns the reconciler a board hosts, carrying out its actions with d: real
// dispatch, reap and grading through the core and app, merging by merge_policy through git and gh,
// delivery of waiting answers, escalations to mgmt, goal directors' ticks and measures, and
// shipping each repo with [ship] on.
func NewReconciler(d *dispatch.Dispatcher) *reconcile.Reconciler {
	cfg, core := d.Config, d.Core
	return &reconcile.Reconciler{Config: cfg, Core: core, Git: gitx.Git{}, Effects: reconcile.Live{D: d},
		Grader:      &grade.Grader{D: d},
		Reviewer:    &review.Stage{D: d},
		Merger:      &merge.Watcher{Config: cfg, Git: gitx.Git{}, GH: doctor.GHCLI{}, Core: core, Verifier: merge.TerminalVerifier{D: d}},
		Answers:     answerRelay{data: cfg.Data, core: core},
		Escalations: escalationRelay{&escalate.Relay{Data: cfg.Data, Project: cfg.Project, Core: core}},
		Director:    director.Hook{Ticker: director.Ticker{D: d}, Measurer: director.Measurer{D: d}},
		Ship:        &ship.Hook{D: d}}
}

// answerRelay is the reconciler's answer hook: action.DeliverAnswers.
type answerRelay struct {
	data string
	core hc.API
}

func (r answerRelay) DeliverAnswers(ctx context.Context) []reconcile.Outcome {
	var out []reconcile.Outcome
	for _, d := range action.DeliverAnswers(ctx, r.data, r.core) {
		out = append(out, reconcile.Outcome{Kind: reconcile.DeliverAnswer, ID: d.ID, Reason: d.Detail, Err: d.Err})
	}
	return out
}

// escalationRelay is the reconciler's escalation hook: escalate.Relay.
type escalationRelay struct{ r *escalate.Relay }

func (e escalationRelay) Escalate(ctx context.Context) []reconcile.Outcome {
	var out []reconcile.Outcome
	for _, res := range e.r.Run(ctx) {
		o := reconcile.Outcome{Kind: reconcile.Escalate, Reason: res.String(), Err: res.Err}
		if res.State != "" {
			o.Reason += " " + string(res.State)
		}
		if serial, err := job.ParseSerial(res.Subject); err == nil && res.Event == escalate.Failed {
			o.ID = ticket.JobID(serial)
		}
		out = append(out, o)
	}
	return out
}
