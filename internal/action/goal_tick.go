package action

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"strconv"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/director"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/ticket"
)

// GoalTick reads goal slug's collected tick n (`rotor goal tick`): its log under state/director/<slug>/ticks/.
func GoalTick(data, slug string, n int) (director.TickLog, error) {
	b, err := os.ReadFile(director.TickLogPath(data, slug, n))
	if errors.Is(err, fs.ErrNotExist) {
		return director.TickLog{}, fmt.Errorf("goal %s has no collected tick %d", slug, n)
	}
	if err != nil {
		return director.TickLog{}, err
	}
	var l director.TickLog
	if err := json.Unmarshal(b, &l); err != nil {
		return director.TickLog{}, fmt.Errorf("tick %d of goal %s: %w", n, slug, err)
	}
	return l, nil
}

// TickSession is the Claude Code session of goal slug's tick n: its log's, or while it isn't
// collected its record's.
func TickSession(data, slug string, n int) (string, error) {
	if l, err := GoalTick(data, slug, n); err == nil && l.Session != "" {
		return l.Session, nil
	}
	rec, ok, err := director.ReadTick(data, slug)
	if err != nil {
		return "", err
	}
	if ok && rec.N == n && rec.Session != "" {
		return rec.Session, nil
	}
	return "", fmt.Errorf("tick %d of goal %s has no session", n, slug)
}

// TickTranscript writes the transcript of goal slug's tick n to w for a person to read
// (cost.Transcript: turns, the agent's text, one line per tool call), the board's l and
// `rotor goal tick --transcript`. find finds a session's transcript (cost.Find when nil).
func TickTranscript(data, slug string, n int, find func(id string) (string, error), w io.Writer) error {
	session, err := TickSession(data, slug, n)
	if err != nil {
		return err
	}
	if find == nil {
		find = cost.Find
	}
	path, err := find(session)
	if err != nil {
		return fmt.Errorf("tick %d of goal %s, session %s: %w", n, slug, session, err)
	}
	return cost.Transcript(path, w)
}

// ForkTab is the name of the tab a fork of goal slug's tick n runs in.
func ForkTab(slug string, n int) string { return "f-" + slug + "-" + strconv.Itoa(n) }

// ForkNote is a fork's start note, logged on its goal's event key (goal.EventKey): "director fork
// of tick <n> <addr>, session <id>", which cost.GoalRefs counts to the goal's spend.
func ForkNote(n int, addr, session string) string {
	return fmt.Sprintf("director fork of tick %d %s, session %s", n, addr, session)
}

// ForkResult says what ForkTick did.
type ForkResult struct {
	Goal string
	Tick int
	// From is the tick's session; Session the fork's, a new one.
	From, Session string
	Terminal      string
	Tab           string // its tab in the app, "" headless
	Headless      bool
}

func (r ForkResult) String() string {
	s := fmt.Sprintf("forked tick %d of goal %s (session %s) as %s, session %s", r.Tick, r.Goal, r.From, r.Terminal, r.Session)
	if r.Tab != "" {
		s += " in tab " + r.Tab
	}
	if r.Headless {
		s += "; no app: attach with hc attach " + r.Terminal
	}
	return s
}

// ForkTick opens a fork of goal slug's tick n for a person to question (board key c, `rotor goal
// tick --fork`): `claude --resume <session> --fork-session --session-id <new>` in the primary
// repo's main checkout, in tab f-<slug>-<n> (ForkTab), labelled hc.RoleFork, hc.LabelGoal and
// hc.LabelTick, with no ROTOR_ROLE (it records nothing and acts for no one). The tick's own session
// is untouched. Its start note (ForkNote) goes on the goal's event key, so the fork's cost counts
// to the goal's spend. s.Config is the primary repo's config.
func ForkTick(ctx context.Context, s Shape, actor ticket.Actor, slug string, n int) (ForkResult, error) {
	res := ForkResult{Goal: slug, Tick: n}
	if _, err := goal.Load(s.Data, slug); err != nil {
		return res, err
	}
	from, err := TickSession(s.Data, slug, n)
	if err != nil {
		return res, err
	}
	res.From = from
	find := s.Transcript
	if find == nil {
		find = cost.Find
	}
	if _, err := find(from); err != nil {
		return res, fmt.Errorf("tick %d of goal %s, session %s: %w", n, slug, from, err)
	}
	cfg := s.Config
	cfg.Data = s.Data
	prim, err := cfg.ForRepo("")
	if err != nil {
		return res, err
	}
	space, _, err := (&dispatch.Dispatcher{Config: cfg, Core: s.Core, App: s.App}).Space(ctx)
	if err != nil {
		return res, err
	}
	res.Session = newSessionID()
	labels := map[string]string{hc.LabelProject: cfg.Project, hc.LabelRole: hc.RoleFork, hc.LabelGoal: slug, hc.LabelTick: strconv.Itoa(n)}
	p := hc.RunParams{
		Argv:   []string{"claude", "--resume", from, "--fork-session", "--session-id", res.Session},
		Cwd:    prim.Root,
		Labels: maps.Clone(labels),
		Name:   cfg.Project + "-" + ForkTab(slug, n),
		Env:    dispatch.AgentEnv(nil),
	}
	t, tab, err := app.OpenTerminalTab(ctx, s.App, s.Core, space, ForkTab(slug, n), p)
	if err != nil {
		return res, err
	}
	res.Terminal, res.Tab, res.Headless = t.Address, tab.ID, tab.ID == ""
	if err := events.Append(s.Data, events.Event{Ticket: goal.EventKey(slug), Actor: string(actor), Detail: ForkNote(n, t.Address, res.Session)}); err != nil {
		cleanup, cancel := app.Rollback(ctx)
		defer cancel()
		return res, errors.Join(err, app.CloseTerminalTab(cleanup, s.App, s.Core, t.Address, tab.ID))
	}
	if len(tab.Terminals) > 0 {
		res.Headless, err = Focus(ctx, s.App, t.Address)
	}
	return res, err
}

// newSessionID is a random RFC 4122 version 4 UUID, a fork's session id.
func newSessionID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read never fails
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}
