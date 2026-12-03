package herdrtest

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

	"github.com/Charg/rotor/internal/herdr"
)

// Request is one request the Server received.
type Request struct {
	ID     string          `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

// Handler answers one request. It returns the result object (which must carry herdr's "type"
// tag) or an error; a *herdr.Error is sent as herdr's error body, anything else as "internal".
type Handler func(params json.RawMessage) (any, error)

// Server is an in-process herdr socket server speaking the real wire format: one
// newline-delimited JSON request and reply per connection, except events.subscribe, which stays
// open and is handed to the test through Subscriptions.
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

// NewServer starts a server on a fresh socket and stops it when the test ends. It answers ping
// with herdr.Protocol until told otherwise; unknown methods get an invalid_request error.
func NewServer(t testing.TB) *Server {
	t.Helper()
	// Unix socket paths are limited to ~108 bytes, which t.TempDir can exceed.
	dir, err := os.MkdirTemp("", "herdrtest")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "herdr.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{
		Path: path, t: t, ln: ln, handlers: map[string]Handler{},
		subs: make(chan *SubConn, 16), conns: map[net.Conn]struct{}{},
	}
	s.Result("ping", map[string]any{"type": "pong", "version": "0.0.0-test", "protocol": herdr.Protocol})
	s.Result("events.subscribe", map[string]any{"type": "subscription_started"})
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

// Fail makes method always answer with herdr's error body {code, message}.
func (s *Server) Fail(method, code, message string) {
	s.Handle(method, func(json.RawMessage) (any, error) {
		return nil, &herdr.Error{Code: code, Message: message}
	})
}

// Requests returns every request received so far, in order.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Request(nil), s.requests...)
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
		_ = writeLine(conn, map[string]any{"id": "", "error": herdr.Error{Code: herdr.CodeInvalidRequest, Message: err.Error()}})
		return
	}
	if p := strings.TrimSpace(string(req.Params)); p == "" || p == "null" {
		_ = writeLine(conn, map[string]any{"id": req.ID, "error": herdr.Error{
			Code: herdr.CodeInvalidRequest, Message: "invalid request: params must be an object",
		}})
		return
	}
	s.mu.Lock()
	s.requests = append(s.requests, req)
	h := s.handlers[req.Method]
	s.mu.Unlock()
	if h == nil {
		_ = writeLine(conn, map[string]any{"id": req.ID, "error": herdr.Error{
			Code: herdr.CodeInvalidRequest, Message: "invalid request: unknown variant `" + req.Method + "`",
		}})
		return
	}
	result, err := h(req.Params)
	if err != nil {
		var he *herdr.Error
		if !errors.As(err, &he) {
			he = &herdr.Error{Code: "internal", Message: err.Error()}
		}
		_ = writeLine(conn, map[string]any{"id": req.ID, "error": he})
		return
	}
	if writeLine(conn, map[string]any{"id": req.ID, "result": result}) != nil {
		return
	}
	if req.Method == "events.subscribe" {
		select {
		case s.subs <- &SubConn{Params: req.Params, conn: conn, s: s}:
			keep = true
		default:
			s.t.Errorf("herdrtest: more than %d unconsumed subscriptions", cap(s.subs))
		}
	}
}

func (s *Server) drop(conn net.Conn) {
	_ = conn.Close()
	s.mu.Lock()
	delete(s.conns, conn)
	s.mu.Unlock()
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

// Subscriptions decodes the subscription list the client sent.
func (c *SubConn) Subscriptions() []herdr.Subscription {
	var p struct {
		Subscriptions []herdr.Subscription `json:"subscriptions"`
	}
	if err := json.Unmarshal(c.Params, &p); err != nil {
		c.s.t.Errorf("herdrtest: decode subscribe params: %v", err)
	}
	return p.Subscriptions
}

// Send writes one {"event","data"} line.
func (c *SubConn) Send(event string, data any) error {
	return writeLine(c.conn, map[string]any{"event": event, "data": data})
}

// Close drops the connection, as a server restart would.
func (c *SubConn) Close() { c.s.drop(c.conn) }
