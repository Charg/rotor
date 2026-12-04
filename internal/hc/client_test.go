package hc_test

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
)

func ctx(t *testing.T) context.Context {
	t.Helper()
	c, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	return c
}

func TestResolveSocket(t *testing.T) {
	for name, tc := range map[string]struct {
		env     map[string]string
		want    string
		wantErr bool
	}{
		"inside a terminal": {
			env:  map[string]string{"HC_TERMINAL_SOCKET": "/x/core.sock", "XDG_RUNTIME_DIR": "/run/u", "HC_SESSION": "s"},
			want: "/x/core.sock",
		},
		"default session": {env: map[string]string{"XDG_RUNTIME_DIR": "/run/u"}, want: "/run/u/herdr-core/default.sock"},
		"named session": {
			env:  map[string]string{"XDG_RUNTIME_DIR": "/run/u", "HC_SESSION": "test"},
			want: "/run/u/herdr-core/test.sock",
		},
		"HC_SOCKET": {
			env:  map[string]string{"HC_SOCKET": "/y/core.sock", "XDG_RUNTIME_DIR": "/run/u", "HOME": "/home/u"},
			want: "/y/core.sock",
		},
		"terminal socket beats HC_SOCKET": {
			env:  map[string]string{"HC_TERMINAL_SOCKET": "/x/core.sock", "HC_SOCKET": "/y/core.sock"},
			want: "/x/core.sock",
		},
		"macOS: state dir under HOME": {
			env:  map[string]string{"HOME": "/Users/u"},
			want: "/Users/u/.local/state/herdr-core/default/default.sock",
		},
		"macOS: named session": {
			env:  map[string]string{"HOME": "/Users/u", "HC_SESSION": "test"},
			want: "/Users/u/.local/state/herdr-core/test/test.sock",
		},
		"XDG_STATE_HOME": {
			env:  map[string]string{"HOME": "/Users/u", "XDG_STATE_HOME": "/s"},
			want: "/s/herdr-core/default/default.sock",
		},
		"nothing set": {env: map[string]string{}, wantErr: true},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := hc.ResolveSocket(func(k string) string { return tc.env[k] })
			if (err != nil) != tc.wantErr || got != tc.want {
				t.Fatalf("got %q, %v", got, err)
			}
		})
	}
}

func TestMissingSocketIsErrNoCore(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "herdr-core", "default.sock")
	_, err := hc.New(missing).ServerStatus(ctx(t))
	if !errors.Is(err, hc.ErrNoCore) || !strings.Contains(err.Error(), missing) {
		t.Fatalf("err = %v, want ErrNoCore naming the path", err)
	}
	// rotor must not have created anything there (a core would).
	if _, err := os.Stat(filepath.Dir(missing)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("socket dir appeared: %v", err)
	}

	regular := filepath.Join(dir, "file.sock")
	if err := os.WriteFile(regular, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := hc.New(regular).ServerStatus(ctx(t)); !errors.Is(err, hc.ErrNoCore) {
		t.Fatalf("regular file: err = %v, want ErrNoCore", err)
	}

	stream := hc.New(missing).Subscribe(ctx(t), hc.SubscribeParams{})
	ev := <-stream.Events()
	if ev.Kind != hc.EventDisconnected || !errors.Is(ev.Err, hc.ErrNoCore) {
		t.Fatalf("first event = %+v, want disconnected with ErrNoCore", ev)
	}
}

func TestCallWireFormat(t *testing.T) {
	srv := hctest.NewServer(t)
	srv.Result("terminal.run", map[string]any{
		"address": "t1", "name": "home-00001-04", "state": "live", "labels": map[string]string{"rotor.project": "home"},
		"argv": []string{"claude"}, "cwd": "/w", "created_ms": 1, "screen": "exact", "cols": 200, "rows": 120,
		"status": nil, "reported": false,
	})
	c := hc.New(srv.Path)
	got, err := c.Run(ctx(t), hc.RunParams{
		Argv: []string{"claude"}, Cwd: "/w", Env: map[string]string{"ROTOR_TICKET": "00001/04"},
		Labels: map[string]string{"rotor.project": "home"}, Name: "home-00001-04", Keep: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Address != "t1" || !got.Live() || got.Label("rotor.project") != "home" || got.LiveState().Phase != hc.PhaseBooting {
		t.Fatalf("terminal = %+v", got)
	}

	reqs := srv.Requests()
	if reqs[0].Method != "terminal.run" {
		t.Fatalf("method = %s", reqs[0].Method)
	}
	var params map[string]any
	if err := json.Unmarshal(reqs[0].Params, &params); err != nil {
		t.Fatal(err)
	}
	if params["no_parent"] != true {
		t.Errorf("no_parent = %v, want true always", params["no_parent"])
	}
	for _, k := range []string{"argv", "cwd", "env", "labels", "name", "keep"} {
		if _, ok := params[k]; !ok {
			t.Errorf("params lack %s: %s", k, reqs[0].Params)
		}
	}
	if _, ok := params["line"]; ok {
		t.Errorf("empty line was sent: %s", reqs[0].Params)
	}
}

func TestCallsSendExpectedParams(t *testing.T) {
	srv := hctest.NewServer(t)
	term := map[string]any{"address": "t2", "state": "live"}
	for _, m := range []string{"terminal.get", "terminal.label", "terminal.kill"} {
		srv.Result(m, term)
	}
	srv.Result("terminal.list", map[string]any{"terminals": []any{term}, "hidden_finished": 0, "machines": []any{}})
	srv.Result("terminal.send", map[string]any{"started": true, "status": "idle", "turn": 3})
	srv.Result("terminal.keys", map[string]any{"status": "blocked", "turn": 0})
	srv.Result("terminal.interrupt", map[string]any{"key": "esc", "outcome": "stopped"})
	srv.Result("terminal.read", map[string]any{"text": "hi\n", "complete": true, "how": "history"})
	srv.Result("terminal.wait", map[string]any{"terminal": "t2", "ended": true, "reason": "status", "status": "done", "turn": 4, "children": []any{}})
	srv.Result("terminal.rm", map[string]any{"removed": "t2"})
	srv.Result("server.status", map[string]any{"core": map[string]any{"id": "c", "name": "n"}, "version": "0.1.22", "live": 1})

	c := hc.New(srv.Path)
	x := ctx(t)
	labels := map[string]string{"rotor.project": "home"}
	steps := []struct {
		method string
		call   func() error
		want   string
	}{
		{"server.status", func() error { _, err := c.ServerStatus(x); return err }, `{}`},
		{"terminal.get", func() error { _, err := c.Get(x, "t2"); return err }, `{"terminal":"t2"}`},
		{"terminal.list", func() error {
			ts, err := hc.ListByLabels(x, c, labels, true)
			if err == nil && (len(ts) != 1 || ts[0].Address != "t2") {
				err = errors.New("bad list")
			}
			return err
		}, `{"all":true,"labels":{"rotor.project":"home"}}`},
		{"terminal.label", func() error { _, err := c.Label(x, "t2", map[string]string{"a": ""}); return err }, `{"terminal":"t2","labels":{"a":""}}`},
		{"terminal.send", func() error {
			r, err := c.Send(x, hc.SendParams{Terminal: "t2", Text: "go", If: hc.StatusIdle})
			if err == nil && (r.Started == nil || !*r.Started || r.Turn != 3) {
				err = errors.New("bad send result")
			}
			return err
		}, `{"terminal":"t2","text":"go","if":"idle"}`},
		{"terminal.keys", func() error { _, err := c.Keys(x, "t2", "down", "enter"); return err }, `{"terminal":"t2","keys":["down","enter"]}`},
		{"terminal.interrupt", func() error { _, err := c.Interrupt(x, "t2"); return err }, `{"terminal":"t2"}`},
		{"terminal.read", func() error { _, err := c.Read(x, "t2", 40); return err }, `{"terminal":"t2","lines":40}`},
		{"terminal.wait", func() error {
			r, err := c.Wait(x, hc.WaitParams{Terminal: "t2", Timeout: 5})
			if err == nil && (!r.Ended || r.Reason != hc.WaitStatus || r.Turn != 4) {
				err = errors.New("bad wait result")
			}
			return err
		}, `{"terminal":"t2","timeout":5}`},
		{"terminal.kill", func() error { _, err := c.Kill(x, "t2"); return err }, `{"terminal":"t2"}`},
		{"terminal.rm", func() error { return c.Remove(x, "t2") }, `{"terminal":"t2"}`},
	}
	for _, s := range steps {
		if err := s.call(); err != nil {
			t.Fatalf("%s: %v", s.method, err)
		}
		got := srv.RequestsTo(s.method)
		if len(got) != 1 || string(got[0]) != s.want {
			t.Errorf("%s params = %s, want %s", s.method, got, s.want)
		}
	}
}

func TestErrorKinds(t *testing.T) {
	srv := hctest.NewServer(t)
	srv.Fail("terminal.send", hc.KindBlocked, "t3 is blocked (permission)")
	srv.Fail("terminal.get", hc.KindNotFound, `no terminal "t99"`)
	c := hc.New(srv.Path)

	_, err := c.Send(ctx(t), hc.SendParams{Terminal: "t3", Text: "x"})
	if !hc.IsKind(err, hc.KindBlocked) || hc.IsKind(err, hc.KindNotFound) {
		t.Fatalf("send err = %v", err)
	}
	var he *hc.Error
	if !errors.As(err, &he) || he.Method != "terminal.send" || he.Code != -32000 {
		t.Fatalf("error = %#v", err)
	}
	if _, err := c.Get(ctx(t), "t99"); !hc.IsKind(err, hc.KindNotFound) {
		t.Fatalf("get err = %v", err)
	}
	_, err = c.Call(ctx(t), "nope.method", nil)
	if !hc.IsKind(err, hc.KindUnknownMethod) || !strings.Contains(err.Error(), "hc schema") {
		t.Fatalf("unknown method err = %v", err)
	}
	if hc.IsKind(errors.New("plain"), hc.KindBlocked) {
		t.Fatal("IsKind matched a plain error")
	}
}

func TestCheckCompat(t *testing.T) {
	srv := hctest.NewServer(t)
	c := hc.New(srv.Path)
	h, err := c.CheckCompat(ctx(t))
	if err != nil || h.Generation != hc.Generation {
		t.Fatalf("compatible core: %+v, %v", h, err)
	}
	if got := string(srv.RequestsTo("hello")[0]); got != `{"generation":1}` {
		t.Errorf("hello params = %s", got)
	}

	srv.Result("hello", hc.Hello{Generation: 1, Version: "0.0.1", Methods: []string{"server.status"}})
	var ce *hc.CompatError
	if _, err := c.CheckCompat(ctx(t)); !errors.As(err, &ce) || len(ce.Missing) == 0 || ce.Generation {
		t.Fatalf("missing methods: %v", err)
	}

	srv.Fail("hello", hc.KindUnsupportedGeneration, "protocol generation 1 not supported")
	srv.Result("server.status", map[string]any{"version": "9.0.0"})
	if _, err := c.CheckCompat(ctx(t)); !errors.As(err, &ce) || !ce.Generation || ce.Version != "9.0.0" {
		t.Fatalf("generation: %v", err)
	}
}

func TestCallHonoursContext(t *testing.T) {
	// A core that accepts but never answers.
	dir, err := os.MkdirTemp("", "hcctx")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "s.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	conns := make(chan net.Conn, 8)
	t.Cleanup(func() {
		_ = ln.Close()
		for {
			select {
			case c := <-conns:
				_ = c.Close()
			default:
				return
			}
		}
	})
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			conns <- conn
		}
	}()
	c, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := hc.New(path).Wait(c, hc.WaitParams{Terminal: "t1"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want deadline exceeded", err)
	}
}
