package dispatch_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

const (
	rulesCall = "api --hostname github.com repos/{owner}/{repo}/rules/branches/main"
	viewCall  = "repo view --json url"
)

const (
	noChecks   = `[{"type":"pull_request"}]`
	withChecks = `[{"type":"required_status_checks","parameters":{"required_status_checks":[{"context":"lint"}]}}]`
)

// fakeGH answers gh calls from a map keyed by the joined arguments and records them.
type fakeGH struct {
	mu      sync.Mutex
	replies map[string]ghReply
	calls   []string
}

type ghReply struct {
	out string
	err error
}

func (g *fakeGH) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	joined := strings.Join(args, " ")
	g.calls = append(g.calls, joined)
	r, ok := g.replies[joined]
	if !ok {
		return nil, errors.New("unexpected gh " + joined)
	}
	return []byte(r.out), r.err
}

func (g *fakeGH) set(call string, r ghReply) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.replies[call] = r
}

// policyEnv is newEnv with merge_policy set, an origin remote unless remote is false, and a fake gh
// answering the rules call with rules.
func policyEnv(t *testing.T, policy string, remote bool, rules ghReply) (*env, *fakeGH) {
	t.Helper()
	e := newEnv(t)
	e.d.Config.MergePolicy = policy
	if remote {
		testutil.Git(t, e.root, "remote", "add", "origin", "https://example.invalid/proj.git")
	}
	gh := &fakeGH{replies: map[string]ghReply{viewCall: {out: `{"url":"https://github.com/o/proj"}`}, rulesCall: rules}}
	e.d.GH = gh
	return e, gh
}

func TestDispatchRefusesUnsafeAuto(t *testing.T) {
	tests := []struct {
		name    string
		rules   ghReply
		wantErr []string
	}{
		{"no required checks", ghReply{out: noChecks}, []string{
			"main has no required status checks",
			`add a ruleset requiring status checks on main, or set merge_policy = "pr"`,
		}},
		{"rules unreadable", ghReply{err: errors.New("HTTP 404: Not Found")}, []string{
			"can't read main's rules",
			`add a ruleset requiring status checks on main, or set merge_policy = "pr"`,
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, _ := policyEnv(t, config.MergeAuto, true, tt.rules)
			_, err := e.d.DispatchJob(t.Context(), 1)
			if err == nil {
				t.Fatal("want error")
			}
			for _, want := range tt.wantErr {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("err = %v, want %q", err, want)
				}
			}
			if s := e.job(t).Status; s != ticket.Ready {
				t.Errorf("feature is %s, want ready", s)
			}
			e.assertClean(t)
			if len(e.core.CallsTo("terminal.run")) != 0 {
				t.Error("worker started")
			}
		})
	}
}

func TestDispatchAllowsSafePolicy(t *testing.T) {
	tests := []struct {
		name   string
		policy string
		remote bool
		rules  ghReply
		wantGH bool
	}{
		{"auto with required checks", config.MergeAuto, true, ghReply{out: withChecks}, true},
		{"auto without a remote falls back to local", config.MergeAuto, false, ghReply{out: noChecks}, false},
		{"pr", config.MergePR, true, ghReply{out: noChecks}, false},
		{"local", config.MergeLocal, true, ghReply{out: noChecks}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, gh := policyEnv(t, tt.policy, tt.remote, tt.rules)
			if _, err := e.d.DispatchJob(t.Context(), 1); err != nil {
				t.Fatal(err)
			}
			if s := e.job(t).Status; s != ticket.InProgress {
				t.Errorf("feature is %s, want in-progress", s)
			}
			if got := len(gh.calls) > 0; got != tt.wantGH {
				t.Errorf("gh calls = %q, want any: %v", gh.calls, tt.wantGH)
			}
		})
	}
}

func TestDispatchAutoNeedsGH(t *testing.T) {
	e, _ := policyEnv(t, config.MergeAuto, true, ghReply{out: withChecks})
	e.d.GH = nil
	if _, err := e.d.DispatchJob(t.Context(), 1); err == nil {
		t.Fatal("want error")
	}
	e.assertClean(t)
}

func TestRedispatchNotGatedByAuto(t *testing.T) {
	e, gh := policyEnv(t, config.MergeAuto, true, ghReply{out: withChecks})
	first, err := e.d.DispatchJob(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	e.must(e.core.Finish(first.Terminal, 1))
	// The checks went away after the job started: carrying it on is still allowed.
	gh.set(rulesCall, ghReply{out: noChecks})
	calls := len(gh.calls)
	if _, err := e.d.RedispatchJob(t.Context(), 1, "worker exited 1"); err != nil {
		t.Fatal(err)
	}
	if len(gh.calls) != calls {
		t.Errorf("redispatch called gh: %q", gh.calls[calls:])
	}
}
