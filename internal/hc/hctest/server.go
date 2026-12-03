package hctest

import (
	"bufio"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Charg/rotor/internal/hc"
)

// Request is one request the Server received.
type Request struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

// Handler answers one request with a result, or an error: an *hc.Error is sent as the core's error
// body, anything else as an internal error.
type Handler func(params json.RawMessage) (any, error)

// Server is an in-process core socket speaking the real wire format: JSON-RPC 2.0, one request and
// response per connection, except events.subscribe, which stays open and is handed to the test
// through Subscriptions.
type Server struct {
	Path string

	t        testing.TB
	ln       net.Listener
	mu       sync.Mutex
	handlers map[string]Handler
	requests []Request
	subs     chan *SubConn
	conns    map[net.Conn]struct{}
}

// NewServer starts a server on a fresh socket and stops it when the test ends. hello answers for
// generation 1 with every method rotor needs; events.subscribe answers with an empty snapshot at
// seq 0. Unknown methods get an unknown_method error.
func NewServer(t testing.TB) *Server {
	t.Helper()
	// Unix socket paths are limited to ~108 bytes, which t.TempDir can exceed.
	dir, err := os.MkdirTemp("", "hctest")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "core.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{
		Path: path, t: t, ln: ln, handlers: map[string]Handler{},
		subs: make(chan *SubConn, 16), conns: map[net.Conn]struct{}{},
	}
	s.Result("hello", hc.Hello{
		Generation: hc.Generation, Version: "0.0.0-test",
		Core: hc.CoreInfo{ID: "test", Name: "test"}, Methods: append([]string{"hello"}, hc.RequiredMethods...),
	})
	s.Result("events.subscribe", map[string]any{"channel": nil, "seq": 0, "terminals": []any{}})
	t.Cleanup(s.Close)
	go s.serve()
	return s
}

// Handle sets the handler for method.
func (s *Server) Handle(method string, h Handler) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.handlers[method] = h
}

// Result makes method always answer with result.
func (s *Server) Result(method string, result any) {
	s.Handle(method, func(json.RawMessage) (any, error) { return result, nil })
}

// Fail makes method always answer with the core's error body for kind.
func (s *Server) Fail(method, kind, message string) {
	s.Handle(method, func(json.RawMessage) (any, error) {
		return nil, &hc.Error{Code: -32000, Kind: kind, Message: message}
	})
}

// Requests returns every request received so far, in order.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Request(nil), s.requests...)
}

// RequestsTo returns the params of every request to method, in order.
func (s *Server) RequestsTo(method string) []json.RawMessage {
	var out []json.RawMessage
	for _, r := range s.Requests() {
		if r.Method == method {
			out = append(out, r.Params)
		}
	}
	return out
}

// Subscriptions yields each events.subscribe connection once its reply has been sent.
func (s *Server) Subscriptions() <-chan *SubConn { return s.subs }

// Close stops listening and drops every open connection.
func (s *Server) Close() {
	_ = s.ln.Close()
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.conns {
		_ = c.Close()
	}
}

func (s *Server) serve() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		s.conns[conn] = struct{}{}
		s.mu.Unlock()
		go s.handle(conn)
	}
}

func (s *Server) handle(conn net.Conn) {
	keep := false
	defer func() {
		if !keep {
			s.drop(conn)
		}
	}()
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil {
		return
	}
	var req Request
	if err := json.Unmarshal(line, &req); err != nil {
		_ = writeError(conn, nil, &hc.Error{Code: -32700, Kind: "parse_error", Message: err.Error()})
		return
	}
	if p := strings.TrimSpace(string(req.Params)); !strings.HasPrefix(p, "{") {
		_ = writeError(conn, req.ID, &hc.Error{Code: -32602, Kind: hc.KindInvalidParams, Message: "params must be an object"})
		return
	}
	s.mu.Lock()
	s.requests = append(s.requests, req)
	h := s.handlers[req.Method]
	s.mu.Unlock()
	if h == nil {
		_ = writeError(conn, req.ID, &hc.Error{
			Code: -32601, Kind: hc.KindUnknownMethod, Message: "unknown method \"" + req.Method + "\"", Hint: "see `hc schema`",
		})
		return
	}
	result, err := h(req.Params)
	if err != nil {
		var he *hc.Error
		if !errors.As(err, &he) {
			he = &hc.Error{Code: -32603, Kind: "internal", Message: err.Error()}
		}
		_ = writeError(conn, req.ID, he)
		return
	}
	if writeLine(conn, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result}) != nil {
		return
	}
	if req.Method == "events.subscribe" {
		select {
		case s.subs <- &SubConn{Params: req.Params, conn: conn, s: s}:
			keep = true
		default:
			s.t.Errorf("hctest: more than %d unconsumed subscriptions", cap(s.subs))
		}
	}
}

func (s *Server) drop(conn net.Conn) {
	_ = conn.Close()
	s.mu.Lock()
	delete(s.conns, conn)
	s.mu.Unlock()
}

func writeError(conn net.Conn, id json.RawMessage, e *hc.Error) error {
	body := map[string]any{"code": e.Code, "message": e.Message, "data": map[string]any{"kind": e.Kind, "hint": e.Hint}}
	return writeLine(conn, map[string]any{"jsonrpc": "2.0", "id": id, "error": body})
}

func writeLine(conn net.Conn, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = conn.Write(append(b, '\n'))
	return err
}

// SubConn is an open events.subscribe connection.
type SubConn struct {
	// Params are the events.subscribe params the client sent.
	Params json.RawMessage
	conn   net.Conn
	s      *Server
}

// SubscribeParams decodes the params the client sent.
func (c *SubConn) SubscribeParams() hc.SubscribeParams {
	var p hc.SubscribeParams
	if err := json.Unmarshal(c.Params, &p); err != nil {
		c.s.t.Errorf("hctest: decode subscribe params: %v", err)
	}
	return p
}

// Notify writes one JSON-RPC notification.
func (c *SubConn) Notify(method string, params any) error {
	return writeLine(c.conn, map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

// Event writes one event notification.
func (c *SubConn) Event(seq uint64, terminal, typ string, data any) error {
	return c.Notify("event", map[string]any{"seq": seq, "terminal": terminal, "type": typ, "data": data})
}

// Heartbeat writes a heartbeat notification.
func (c *SubConn) Heartbeat(seq uint64) error {
	return c.Notify("heartbeat", map[string]any{"seq": seq})
}

// Close drops the connection, as a core restart would.
func (c *SubConn) Close() { c.s.drop(c.conn) }
