package main

import (
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/herdr/herdrtest"
)

func TestDebugHerdr(t *testing.T) {
	srv := herdrtest.NewServer(t)
	srv.Result("workspace.list", map[string]any{"type": "workspace_list", "workspaces": []any{}})
	srv.Fail("agent.get", "agent_not_found", "agent target x not found")

	tests := []struct {
		name    string
		args    []string
		wantOut string
		wantErr string
	}{
		{name: "result", args: []string{"workspace.list"}, wantOut: "\"type\": \"workspace_list\""},
		{name: "params", args: []string{"agent.get", `{"target":"x"}`}, wantErr: "herdr agent.get: agent_not_found"},
		{name: "bad json", args: []string{"agent.get", `{`}, wantErr: "not valid JSON"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, _, err := run(t, append([]string{"debug", "herdr", "--socket", srv.Path}, tt.args...)...)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("got %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out, tt.wantOut) {
				t.Errorf("output %q lacks %q", out, tt.wantOut)
			}
		})
	}
	if got := srv.Requests()[1].Params; string(got) != `{"target":"x"}` {
		t.Errorf("params sent %s", got)
	}
}
