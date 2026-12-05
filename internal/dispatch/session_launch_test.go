package dispatch_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/events"
)

// runArgv is the argv the worker with address addr was run with.
func (e *env) runArgv(t *testing.T, addr string) []string {
	t.Helper()
	term, err := e.core.Get(t.Context(), addr)
	if err != nil {
		t.Fatal(err)
	}
	return term.Argv
}

// A worker command's {session} becomes a fresh UUID, kept in the worker record and the start event;
// a redispatched worker gets a new one.
func TestDispatchJobSession(t *testing.T) {
	e := newEnv(t)
	e.d.Config.Worker.Command = []string{"claude", "--session-id", "{session}"}
	res, err := e.d.DispatchJob(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if !uuidRe.MatchString(res.Session) {
		t.Fatalf("session = %q, want a UUID", res.Session)
	}
	argv := e.runArgv(t, res.Terminal)
	if len(argv) < 3 || !slices.Equal(argv[:3], []string{"claude", "--session-id", res.Session}) {
		t.Errorf("argv = %q, want the session %s in place of the placeholder", argv, res.Session)
	}
	if rec, err := dispatch.LoadRecord(e.root, feat1); err != nil || rec.Session != res.Session {
		t.Errorf("record = %+v, %v; want session %s", rec, err, res.Session)
	}
	evs, _ := events.Read(e.root)
	if last := evs[len(evs)-1]; last.Detail != "worker "+res.Terminal+", session "+res.Session {
		t.Errorf("start event = %+v", last)
	}

	e.must(e.core.Finish(res.Terminal, 1))
	again, err := e.d.RedispatchJob(t.Context(), 1, "worker exited 1")
	if err != nil {
		t.Fatal(err)
	}
	if !uuidRe.MatchString(again.Session) || again.Session == res.Session {
		t.Errorf("redispatch session = %q, first %q", again.Session, res.Session)
	}
	if rec, _ := dispatch.LoadRecord(e.root, feat1); rec.Session != again.Session {
		t.Errorf("record session = %q, want %q", rec.Session, again.Session)
	}
	evs, _ = events.Read(e.root)
	if last := evs[len(evs)-1]; !strings.HasSuffix(last.Detail, "; worker "+again.Terminal+", session "+again.Session) {
		t.Errorf("redispatch event = %+v", last)
	}
}

// A command without the placeholder runs as configured and records no session.
func TestDispatchJobNoSession(t *testing.T) {
	e := newEnv(t)
	res, err := e.d.DispatchJob(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if res.Session != "" {
		t.Errorf("session = %q", res.Session)
	}
	if rec, _ := dispatch.LoadRecord(e.root, feat1); rec.Session != "" {
		t.Errorf("record session = %q", rec.Session)
	}
	evs, _ := events.Read(e.root)
	if last := evs[len(evs)-1]; strings.Contains(last.Detail, "session") {
		t.Errorf("start event = %+v", last)
	}
}
