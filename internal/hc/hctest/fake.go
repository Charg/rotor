// Package hctest provides test doubles for herdr-core: Fake, an in-memory hc.API, and Server, an
// in-process socket speaking the real wire format.
package hctest

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/Charg/rotor/internal/hc"
)

// Call records one API call: the core method name and the params it was given.
type Call struct {
	Method string
	Params any
}

// KeysCall is the params recorded for terminal.keys.
type KeysCall struct {
	Terminal string
	Keys     []string
}

// Fake is an in-memory core. It assigns addresses the way the core does (t1, t2, ... in base 36),
// keeps terminals, labels and statuses consistent across calls, and delivers a snapshot and then
// events to Subscribe streams whose label filter matches. Programs never do anything on their own:
// tests drive them with SetStatus, Finish and SetScreen, or react to calls with After. Waits never
// block: Wait answers from the current state, with a timeout result while working.
// Like the real client, a call on a done context fails with the context's error and does nothing.
// All methods are safe for concurrent use.
type Fake struct {
	mu       sync.Mutex
	terms    []*hc.Terminal
	next     int64
	seq      uint64
	screens  map[string]string
	sent     map[string][]string
	failures map[string]error
	after    map[string]func(Call)
	calls    []Call
	streams  map[*stream]struct{}
}

var _ hc.API = (*Fake)(nil)

// New returns an empty fake core.
func New() *Fake {
	return &Fake{
		screens: map[string]string{}, sent: map[string][]string{}, failures: map[string]error{},
		after: map[string]func(Call){}, streams: map[*stream]struct{}{},
	}
}

// ErrorKind returns the error the core sends for kind, as *hc.Error.
func ErrorKind(method, kind, message string) error {
	return &hc.Error{Method: method, Code: -32000, Kind: kind, Message: message}
}

// Fail makes every call to method (e.g. "terminal.run") return err, before any effect, until
// Fail(method, nil). Use ErrorKind for a core error.
func (f *Fake) Fail(method string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err == nil {
		delete(f.failures, method)
		return
	}
	f.failures[method] = err
}

// After runs fn after every successful call to method, outside the fake's lock, so fn may drive
// the fake (e.g. put a freshly run terminal on the trust prompt). nil removes it.
func (f *Fake) After(method string, fn func(Call)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if fn == nil {
		delete(f.after, method)
		return
	}
	f.after[method] = fn
}

// Calls returns every call made so far, in order.
func (f *Fake) Calls() []Call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// CallsTo returns the params of every call to method, in order.
func (f *Fake) CallsTo(method string) []any {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []any
	for _, c := range f.calls {
		if c.Method == method {
			out = append(out, c.Params)
		}
	}
	return out
}

// Sent returns the texts sent to the terminal at addr, in order.
func (f *Fake) Sent(addr string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.sent[addr])
}

// begin records a call and returns the scripted failure for it. Caller holds f.mu.
func (f *Fake) begin(method string, params any) error {
	f.calls = append(f.calls, Call{Method: method, Params: params})
	return f.failures[method]
}

// done runs the After hook for method. Caller must not hold f.mu.
func (f *Fake) done(method string, params any) {
	f.mu.Lock()
	fn := f.after[method]
	f.mu.Unlock()
	if fn != nil {
		fn(Call{Method: method, Params: params})
	}
}

// find resolves an address or name, preferring a live terminal for a name. Caller holds f.mu.
func (f *Fake) find(method, target string) (*hc.Terminal, error) {
	var byName *hc.Terminal
	for _, t := range f.terms {
		if t.Address == target {
			return t, nil
		}
		if t.Name == target && (byName == nil || t.Live()) {
			byName = t
		}
	}
	if byName != nil {
		return byName, nil
	}
	return nil, ErrorKind(method, hc.KindNotFound, "no terminal \""+target+"\"")
}

func (f *Fake) live(method, target string) (*hc.Terminal, error) {
	t, err := f.find(method, target)
	if err != nil {
		return nil, err
	}
	if !t.Live() {
		return nil, ErrorKind(method, hc.KindFinished, t.Address+" has finished")
	}
	return t, nil
}

func clone(t *hc.Terminal) hc.Terminal {
	c := *t
	c.Labels = maps.Clone(t.Labels)
	c.Argv = slices.Clone(t.Argv)
	if t.Status != nil {
		s := *t.Status
		c.Status = &s
	}
	return c
}

func statusWord(t *hc.Terminal) string {
	if t.Status == nil {
		return ""
	}
	return t.Status.State
}

// ServerStatus reports terminal counts.
func (f *Fake) ServerStatus(ctx context.Context) (hc.ServerStatus, error) {
	if err := ctx.Err(); err != nil {
		return hc.ServerStatus{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("server.status", nil); err != nil {
		return hc.ServerStatus{}, err
	}
	st := hc.ServerStatus{Core: hc.CoreInfo{ID: "fake", Name: "fake"}, Version: "0.0.0-fake", PID: 1}
	for _, t := range f.terms {
		if t.Live() {
			st.Live++
		} else {
			st.Finished++
		}
	}
	return st, nil
}

// Run creates a live terminal that hasn't reported a status yet, and emits created.
func (f *Fake) Run(ctx context.Context, p hc.RunParams) (hc.Terminal, error) {
	if err := ctx.Err(); err != nil {
		return hc.Terminal{}, err
	}
	out, err := f.run(p)
	if err == nil {
		f.done("terminal.run", p)
	}
	return out, err
}

func (f *Fake) run(p hc.RunParams) (hc.Terminal, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("terminal.run", p); err != nil {
		return hc.Terminal{}, err
	}
	if p.Name != "" {
		for _, t := range f.terms {
			if t.Name == p.Name && t.Live() {
				return hc.Terminal{}, ErrorKind("terminal.run", hc.KindNameTaken, "name "+p.Name+" is taken by "+t.Address)
			}
		}
	}
	f.next++
	t := &hc.Terminal{
		Address: "t" + strconv.FormatInt(f.next, 36), Name: p.Name, Labels: maps.Clone(p.Labels),
		Argv: slices.Clone(p.Argv), Cwd: p.Cwd, State: hc.StateLive, Keep: p.Keep, PID: 1000 + int(f.next),
	}
	if t.Labels == nil {
		t.Labels = map[string]string{}
	}
	f.terms = append(f.terms, t)
	c := clone(t)
	f.emit(t, nil, hc.Event{Kind: hc.EventCreated, Terminal: t.Address, Created: &c})
	return clone(t), nil
}

// Get returns one terminal by address or name.
func (f *Fake) Get(ctx context.Context, target string) (hc.Terminal, error) {
	if err := ctx.Err(); err != nil {
		return hc.Terminal{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("terminal.get", target); err != nil {
		return hc.Terminal{}, err
	}
	t, err := f.find("terminal.get", target)
	if err != nil {
		return hc.Terminal{}, err
	}
	return clone(t), nil
}

// List returns matching terminals in creation order.
func (f *Fake) List(ctx context.Context, p hc.ListParams) ([]hc.Terminal, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("terminal.list", p); err != nil {
		return nil, err
	}
	out := []hc.Terminal{}
	for _, t := range f.terms {
		if (p.All || t.Live()) && t.HasLabels(p.Labels) {
			out = append(out, clone(t))
		}
	}
	return out, nil
}

// LabelCall is the params recorded for terminal.label.
type LabelCall struct {
	Terminal string
	Labels   map[string]string
}

// Label sets labels (an empty value removes one) and emits labels.
func (f *Fake) Label(ctx context.Context, target string, labels map[string]string) (hc.Terminal, error) {
	if err := ctx.Err(); err != nil {
		return hc.Terminal{}, err
	}
	out, err := f.label(target, labels)
	if err == nil {
		f.done("terminal.label", LabelCall{target, maps.Clone(labels)})
	}
	return out, err
}

func (f *Fake) label(target string, labels map[string]string) (hc.Terminal, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("terminal.label", LabelCall{target, maps.Clone(labels)}); err != nil {
		return hc.Terminal{}, err
	}
	t, err := f.find("terminal.label", target)
	if err != nil {
		return hc.Terminal{}, err
	}
	before := maps.Clone(t.Labels)
	for k, v := range labels {
		if v == "" {
			delete(t.Labels, k)
		} else {
			t.Labels[k] = v
		}
	}
	f.emit(t, before, hc.Event{Kind: hc.EventLabels, Terminal: t.Address, Labels: maps.Clone(t.Labels)})
	return clone(t), nil
}

// Send records text like the core: refused when finished, blocked, or not in status p.If (which,
// as in the core, may only be idle or working). It
// doesn't change the status; drive that with SetStatus.
func (f *Fake) Send(ctx context.Context, p hc.SendParams) (hc.SendResult, error) {
	if err := ctx.Err(); err != nil {
		return hc.SendResult{}, err
	}
	r, err := f.send(p)
	if err == nil {
		f.done("terminal.send", p)
	}
	return r, err
}

func (f *Fake) send(p hc.SendParams) (hc.SendResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("terminal.send", p); err != nil {
		return hc.SendResult{}, err
	}
	if p.If != "" && p.If != hc.StatusIdle && p.If != hc.StatusWorking {
		return hc.SendResult{}, &hc.Error{Method: "terminal.send", Code: -32602, Kind: hc.KindInvalidParams,
			Message: "if must be idle or working, not " + p.If}
	}
	t, err := f.live("terminal.send", p.Terminal)
	if err != nil {
		return hc.SendResult{}, err
	}
	word := statusWord(t)
	if word == hc.StatusBlocked {
		return hc.SendResult{}, ErrorKind("terminal.send", hc.KindBlocked, t.Address+" is blocked ("+t.Status.Kind+")")
	}
	if p.If != "" && word != p.If {
		return hc.SendResult{}, ErrorKind("terminal.send", hc.KindStatusMismatch, t.Address+" is "+word+", not "+p.If)
	}
	f.sent[t.Address] = append(f.sent[t.Address], p.Text)
	return hc.SendResult{Status: word, Turn: t.Turn}, nil
}

// Keys records the keys pressed.
func (f *Fake) Keys(ctx context.Context, target string, keys ...string) (hc.KeysResult, error) {
	if err := ctx.Err(); err != nil {
		return hc.KeysResult{}, err
	}
	r, err := f.keys(target, keys)
	if err == nil {
		f.done("terminal.keys", KeysCall{target, keys})
	}
	return r, err
}

func (f *Fake) keys(target string, keys []string) (hc.KeysResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("terminal.keys", KeysCall{target, slices.Clone(keys)}); err != nil {
		return hc.KeysResult{}, err
	}
	t, err := f.live("terminal.keys", target)
	if err != nil {
		return hc.KeysResult{}, err
	}
	return hc.KeysResult{Status: statusWord(t), Turn: t.Turn}, nil
}

// Interrupt stops a working agent (it goes idle); other states are left alone.
func (f *Fake) Interrupt(ctx context.Context, target string) (hc.InterruptResult, error) {
	if err := ctx.Err(); err != nil {
		return hc.InterruptResult{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("terminal.interrupt", target); err != nil {
		return hc.InterruptResult{}, err
	}
	t, err := f.live("terminal.interrupt", target)
	if err != nil {
		return hc.InterruptResult{}, err
	}
	if !t.Reported {
		return hc.InterruptResult{Key: "ctrl+c", Outcome: "unknown"}, nil
	}
	if statusWord(t) == hc.StatusWorking {
		f.setStatus(t, &hc.Status{State: hc.StatusIdle, App: t.Status.App})
	}
	return hc.InterruptResult{Key: "esc", Outcome: "stopped"}, nil
}

// Read returns the text set with SetScreen.
func (f *Fake) Read(ctx context.Context, target string, lines int) (hc.ReadResult, error) {
	if err := ctx.Err(); err != nil {
		return hc.ReadResult{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("terminal.read", target); err != nil {
		return hc.ReadResult{}, err
	}
	t, err := f.find("terminal.read", target)
	if err != nil {
		return hc.ReadResult{}, err
	}
	how := "history"
	if lines == 0 {
		how = "screen"
	}
	return hc.ReadResult{Text: f.screens[t.Address], Complete: true, How: how}, nil
}

// Wait answers at once: exit if finished, output if the screen contains p.Output, status if not
// working, else a timeout check-in.
func (f *Fake) Wait(ctx context.Context, p hc.WaitParams) (hc.WaitResult, error) {
	if err := ctx.Err(); err != nil {
		return hc.WaitResult{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("terminal.wait", p); err != nil {
		return hc.WaitResult{}, err
	}
	t, err := f.find("terminal.wait", p.Terminal)
	if err != nil {
		return hc.WaitResult{}, err
	}
	r := hc.WaitResult{Terminal: t.Address, Turn: t.Turn, Status: statusWord(t), Ended: true}
	switch {
	case !t.Live():
		r.Reason, r.ExitCode, r.Signal = hc.WaitExit, t.ExitCode, t.Signal
	case p.Output != "" && strings.Contains(f.screens[t.Address], p.Output):
		r.Reason = hc.WaitOutput
	case p.Output == "" && t.Status != nil && t.Status.State != hc.StatusWorking:
		r.Reason = hc.WaitStatus
	default:
		r.Reason, r.Ended = hc.WaitTimeout, false
	}
	return r, nil
}

// Kill finishes a live terminal with reason killed and signal 1.
func (f *Fake) Kill(ctx context.Context, target string) (hc.Terminal, error) {
	if err := ctx.Err(); err != nil {
		return hc.Terminal{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("terminal.kill", target); err != nil {
		return hc.Terminal{}, err
	}
	t, err := f.find("terminal.kill", target)
	if err != nil {
		return hc.Terminal{}, err
	}
	if t.Live() {
		sig := 1
		f.finish(t, nil, &sig, "killed")
	}
	return clone(t), nil
}

// Remove forgets a finished terminal and emits removed.
func (f *Fake) Remove(ctx context.Context, target string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("terminal.rm", target); err != nil {
		return err
	}
	t, err := f.find("terminal.rm", target)
	if err != nil {
		return err
	}
	if t.Live() {
		return ErrorKind("terminal.rm", hc.KindLive, t.Address+" is live")
	}
	f.emit(t, nil, hc.Event{Kind: hc.EventRemoved, Terminal: t.Address})
	f.terms = slices.DeleteFunc(f.terms, func(x *hc.Terminal) bool { return x == t })
	delete(f.screens, t.Address)
	return nil
}

// SetStatus sets the program's reported status (nil clears it) and emits status, plus turn when it
// leaves working, as the core does.
func (f *Fake) SetStatus(target string, s *hc.Status) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, err := f.live("terminal.get", target)
	if err != nil {
		return err
	}
	f.setStatus(t, s)
	return nil
}

func (f *Fake) setStatus(t *hc.Terminal, s *hc.Status) {
	wasWorking := statusWord(t) == hc.StatusWorking
	if s != nil {
		c := *s
		t.Status, t.Reported = &c, true
	} else {
		t.Status = nil
	}
	t.StatusMS++
	var ev hc.Event
	ev.Kind, ev.Terminal, ev.Reported = hc.EventStatus, t.Address, t.Reported
	if t.Status != nil {
		c := *t.Status
		ev.Status = &c
	}
	f.emit(t, nil, ev)
	if wasWorking && statusWord(t) != hc.StatusWorking {
		t.Turn++
		f.emit(t, nil, hc.Event{Kind: hc.EventTurn, Terminal: t.Address, Turn: t.Turn, TurnState: statusWord(t)})
	}
}

// Finish ends the terminal's program with an exit code and emits finished.
func (f *Fake) Finish(target string, code int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, err := f.live("terminal.get", target)
	if err != nil {
		return err
	}
	f.finish(t, &code, nil, "exited")
	return nil
}

func (f *Fake) finish(t *hc.Terminal, code, sig *int, reason string) {
	t.State, t.Status, t.ExitCode, t.Signal, t.Reason = hc.StateFinished, nil, code, sig, reason
	t.FinishedMS = 1
	t.PID = 0
	f.emit(t, nil, hc.Event{Kind: hc.EventFinished, Terminal: t.Address, ExitCode: code, Signal: sig, Reason: reason, FinishedMS: 1})
}

// SetScreen sets what Read returns for the terminal.
func (f *Fake) SetScreen(target, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, err := f.find("terminal.read", target)
	if err != nil {
		return err
	}
	f.screens[t.Address] = text
	return nil
}

// Restart simulates a core restart: every stream gets EventDisconnected, then a fresh snapshot
// (Reconnect set) at seq 0. Terminals survive, as they do in the core.
func (f *Fake) Restart() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seq = 0
	for s := range f.streams {
		s.send(hc.Event{Kind: hc.EventDisconnected, Err: errors.New("hctest: core restarted")})
		s.send(f.snapshot(s, true, false))
	}
}

// Missed simulates every stream falling behind: each gets a fresh snapshot with Missed set.
func (f *Fake) Missed() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for s := range f.streams {
		s.send(f.snapshot(s, true, true))
	}
}

// Heartbeat sends every stream a heartbeat.
func (f *Fake) Heartbeat() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for s := range f.streams {
		s.send(hc.Event{Kind: hc.EventHeartbeat, Seq: f.seq})
	}
}

// Subscribe opens a stream: a snapshot of matching terminals (finished too, as the core sends),
// then events for them, until ctx is done.
func (f *Fake) Subscribe(ctx context.Context, p hc.SubscribeParams) hc.Stream {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, Call{Method: "events.subscribe", Params: p})
	s := &stream{params: p, ch: make(chan hc.Event, 256)}
	f.streams[s] = struct{}{}
	s.send(f.snapshot(s, false, false))
	context.AfterFunc(ctx, func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		delete(f.streams, s)
		close(s.ch)
	})
	return s
}

func (f *Fake) snapshot(s *stream, reconnect, missed bool) hc.Event {
	ev := hc.Event{Kind: hc.EventSnapshot, Seq: f.seq, Reconnect: reconnect, Missed: missed, Terminals: []hc.Terminal{}}
	for _, t := range f.terms {
		if s.matches(t.Address, t.Labels) {
			ev.Terminals = append(ev.Terminals, clone(t))
		}
	}
	return ev
}

// emit assigns the next seq and delivers ev to every stream matching t now, or matching its labels
// before (for a label change). Caller holds f.mu.
func (f *Fake) emit(t *hc.Terminal, before map[string]string, ev hc.Event) {
	f.seq++
	ev.Seq = f.seq
	for s := range f.streams {
		if s.matches(t.Address, t.Labels) || before != nil && s.matches(t.Address, before) {
			s.send(ev)
		}
	}
}

type stream struct {
	params hc.SubscribeParams
	ch     chan hc.Event
}

func (s *stream) Events() <-chan hc.Event { return s.ch }

func (s *stream) matches(addr string, labels map[string]string) bool {
	if s.params.Terminal != "" && s.params.Terminal != addr {
		return false
	}
	return hc.Terminal{Labels: labels}.HasLabels(s.params.Labels)
}

// send delivers without blocking; the buffer is large enough for any sane test. Caller holds f.mu.
func (s *stream) send(ev hc.Event) {
	select {
	case s.ch <- ev:
	default:
		panic("hctest: event buffer full; drain Stream.Events in the test")
	}
}
