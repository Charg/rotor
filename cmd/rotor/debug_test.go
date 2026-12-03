package main

import (
	"bufio"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
)

func TestDebugHc(t *testing.T) {
	srv := hctest.NewServer(t)
	srv.Result("server.status", map[string]any{"version": "0.1.19", "live": 2})
	srv.Fail("terminal.get", hc.KindNotFound, "no terminal t9")

	tests := []struct {
		name    string
		args    []string
		wantOut string
		wantErr string
	}{
		{name: "result", args: []string{"server.status"}, wantOut: `"version": "0.1.19"`},
		{name: "error kind", args: []string{"terminal.get", `{"terminal":"t9"}`}, wantErr: "hc terminal.get: not_found: no terminal t9"},
		{name: "bad json", args: []string{"terminal.get", `{`}, wantErr: "not valid JSON"},
		{name: "bad subscribe params", args: []string{"events.subscribe", `{"lables":{}}`}, wantErr: "unknown field"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, _, err := run(t, append([]string{"debug", "hc", "--socket", srv.Path}, tt.args...)...)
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
	if got := srv.RequestsTo("terminal.get"); len(got) != 1 || string(got[0]) != `{"terminal":"t9"}` {
		t.Errorf("params sent %s", got)
	}

	_, _, err := run(t, "debug", "hc", "--socket", filepath.Join(t.TempDir(), "none.sock"), "server.status")
	if err == nil || !strings.Contains(err.Error(), "hc server start") {
		t.Fatalf("missing socket err = %v", err)
	}
}

// lineWriter hands each written line to the test as the command writes it.
type lineWriter struct{ lines chan string }

func (w lineWriter) Write(p []byte) (int, error) {
	sc := bufio.NewScanner(strings.NewReader(string(p)))
	for sc.Scan() {
		w.lines <- sc.Text()
	}
	return len(p), nil
}

func TestDebugHcSubscribe(t *testing.T) {
	srv := hctest.NewServer(t)
	srv.Result("events.subscribe", map[string]any{"channel": nil, "seq": 3, "terminals": []any{
		map[string]any{"address": "t1", "state": "live", "reported": false},
	}})
	w := lineWriter{lines: make(chan string, 16)}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		cmd := newRootCmd(w, w)
		cmd.SetArgs([]string{"debug", "hc", "--socket", srv.Path, "events.subscribe", `{"labels":{"rotor.project":"home"}}`})
		done <- cmd.ExecuteContext(ctx)
	}()
	line := func() map[string]any {
		t.Helper()
		select {
		case l := <-w.lines:
			var m map[string]any
			if err := json.Unmarshal([]byte(l), &m); err != nil {
				t.Fatalf("line %q: %v", l, err)
			}
			return m
		case <-time.After(5 * time.Second):
			t.Fatal("no output")
		}
		panic("unreachable")
	}

	sub := <-srv.Subscriptions()
	if got := string(sub.Params); got != `{"labels":{"rotor.project":"home"}}` {
		t.Errorf("subscribe params = %s", got)
	}
	if m := line(); m["kind"] != "snapshot" || m["seq"] != 3.0 {
		t.Fatalf("snapshot line = %v", m)
	}
	_ = sub.Event(4, "t1", "status", map[string]any{"reported": true, "status": map[string]any{"state": "done"}})
	if m := line(); m["kind"] != "status" || m["terminal"] != "t1" || m["state"] != "idle" {
		t.Fatalf("status line = %v", m)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
