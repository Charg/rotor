package cost

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ErrNoTranscript is returned by Find when no transcript has the session id.
var ErrNoTranscript = errors.New("no transcript")

// ConfigDir is Claude Code's config directory: $CLAUDE_CONFIG_DIR, else ~/.claude.
func ConfigDir() string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return d
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ".claude"
	}
	return filepath.Join(home, ".claude")
}

// Find returns the path of session id's transcript, projects/*/<id>.jsonl under ConfigDir. It
// wraps ErrNoTranscript when there is none.
func Find(id string) (string, error) {
	return FindIn(ConfigDir(), id)
}

// FindIn is Find under config directory dir.
func FindIn(dir, id string) (string, error) {
	return FindHintedIn(dir, "", id)
}

// ProjectDir is the name of the directory under projects/ where Claude Code keeps the transcripts
// of an agent started in cwd: cwd with every character but an ASCII letter or digit replaced by
// "-" (so "/home/x/wt.1" is "-home-x-wt-1").
func ProjectDir(cwd string) string {
	b := []byte(cwd)
	for i, c := range b {
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') {
			b[i] = '-'
		}
	}
	return string(b)
}

// FindHinted is Find for a session whose agent was started in cwd: it tries cwd's project
// directory (ProjectDir) first and globs every project directory only when the transcript isn't
// there. cwd "" skips the hint.
func FindHinted(cwd, id string) (string, error) {
	return FindHintedIn(ConfigDir(), cwd, id)
}

// FindHintedIn is FindHinted under config directory dir.
func FindHintedIn(dir, cwd, id string) (string, error) {
	if !validID(id) {
		return "", fmt.Errorf("session %q: %w", id, ErrNoTranscript)
	}
	if cwd != "" {
		p := filepath.Join(dir, "projects", ProjectDir(cwd), id+".jsonl")
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
			return p, nil
		}
	}
	matches, err := filepath.Glob(filepath.Join(dir, "projects", "*", id+".jsonl"))
	if err != nil {
		return "", err
	}
	if len(matches) == 0 {
		return "", fmt.Errorf("session %s: %w under %s", id, ErrNoTranscript, filepath.Join(dir, "projects"))
	}
	return matches[0], nil
}

// validID reports whether id can name a transcript file: not empty, no path separator or glob
// metacharacter.
func validID(id string) bool {
	return id != "" && !strings.ContainsAny(id, `/\*?[`)
}

// Index finds the transcripts of many sessions with one listing of projects/: the first Find lists
// every project directory and indexes their transcripts by file name, and later Finds look the
// session up there. It finds what FindIn would (the first project directory in name order that
// holds the session), except a transcript created after the listing, which it reports missing:
// use it for a batch (a job's digest), not to wait for a transcript to appear. Not safe for
// concurrent use.
type Index struct {
	dir      string
	paths    map[string]string // file name → path
	err      error
	listings int
}

// NewIndex is an Index of config directory dir's transcripts (ConfigDir() for Claude Code's own).
func NewIndex(dir string) *Index { return &Index{dir: dir} }

// Find is FindIn through the index: the path of session id's transcript, wrapping ErrNoTranscript
// when there is none.
func (x *Index) Find(id string) (string, error) {
	if !validID(id) {
		return "", fmt.Errorf("session %q: %w", id, ErrNoTranscript)
	}
	if x.paths == nil && x.err == nil {
		x.list()
	}
	if x.err != nil {
		return "", x.err
	}
	if p, ok := x.paths[id+".jsonl"]; ok {
		return p, nil
	}
	return "", fmt.Errorf("session %s: %w under %s", id, ErrNoTranscript, filepath.Join(x.dir, "projects"))
}

// list reads projects/ and each project directory once. A missing projects/ is an empty index.
func (x *Index) list() {
	x.listings++
	x.paths = map[string]string{}
	root := filepath.Join(x.dir, "projects")
	projects, err := os.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err != nil {
		x.paths, x.err = nil, err
		return
	}
	for _, p := range projects { // name order, as Glob's matches
		files, err := os.ReadDir(filepath.Join(root, p.Name()))
		if err != nil {
			continue // a file, or a directory Glob couldn't read either
		}
		for _, f := range files {
			name := f.Name()
			if _, seen := x.paths[name]; !seen && strings.HasSuffix(name, ".jsonl") {
				x.paths[name] = filepath.Join(root, p.Name(), name)
			}
		}
	}
}

// Tokens counts a session's tokens by type.
type Tokens struct {
	Input        int64 `json:"input"`
	CacheRead    int64 `json:"cache_read"`
	CacheWrite5m int64 `json:"cache_write_5m"`
	CacheWrite1h int64 `json:"cache_write_1h"`
	Output       int64 `json:"output"`
}

// Add returns t + o.
func (t Tokens) Add(o Tokens) Tokens {
	return Tokens{
		Input: t.Input + o.Input, CacheRead: t.CacheRead + o.CacheRead,
		CacheWrite5m: t.CacheWrite5m + o.CacheWrite5m, CacheWrite1h: t.CacheWrite1h + o.CacheWrite1h,
		Output: t.Output + o.Output,
	}
}

// Total is every token of t.
func (t Tokens) Total() int64 {
	return t.Input + t.CacheRead + t.CacheWrite5m + t.CacheWrite1h + t.Output
}

// prefix is a request's context: its input, cache read and cache write tokens.
func (t Tokens) prefix() int64 { return t.Input + t.CacheRead + t.CacheWrite5m + t.CacheWrite1h }

// Dollars is a cost by token type, and its total.
type Dollars struct {
	Input        float64 `json:"input"`
	CacheRead    float64 `json:"cache_read"`
	CacheWrite5m float64 `json:"cache_write_5m"`
	CacheWrite1h float64 `json:"cache_write_1h"`
	Output       float64 `json:"output"`
	Total        float64 `json:"total"`
}

// Add returns d + o.
func (d Dollars) Add(o Dollars) Dollars {
	return Dollars{
		Input: d.Input + o.Input, CacheRead: d.CacheRead + o.CacheRead,
		CacheWrite5m: d.CacheWrite5m + o.CacheWrite5m, CacheWrite1h: d.CacheWrite1h + o.CacheWrite1h,
		Output: d.Output + o.Output, Total: d.Total + o.Total,
	}
}

// Price is a model's list price in dollars per million tokens.
type Price struct {
	Input, Output float64
}

// Prices are the list prices by model. Cache reads cost 0.05×, 5-minute cache writes 1.25× and
// 1-hour cache writes 2× the input price.
var Prices = map[string]Price{
	"claude-opus-5-5":   {Input: 4, Output: 20},
	"claude-sonnet-5-5": {Input: 2, Output: 10},
	"claude-haiku-5-5":  {Input: 0.10, Output: 0.50},
}

// PriceOf returns model's price: an exact match in Prices, else the entry model starts with (a
// dated or suffixed id). ok is false for a model not in the table.
func PriceOf(model string) (Price, bool) {
	if p, ok := Prices[model]; ok {
		return p, true
	}
	best := ""
	for m := range Prices {
		if strings.HasPrefix(model, m) && len(m) > len(best) {
			best = m
		}
	}
	if best == "" {
		return Price{}, false
	}
	return Prices[best], true
}

// Cost prices tokens t at p.
func (p Price) Cost(t Tokens) Dollars {
	const m = 1e6
	d := Dollars{
		Input:        float64(t.Input) * p.Input / m,
		CacheRead:    float64(t.CacheRead) * p.Input * 0.05 / m,
		CacheWrite5m: float64(t.CacheWrite5m) * p.Input * 1.25 / m,
		CacheWrite1h: float64(t.CacheWrite1h) * p.Input * 2 / m,
		Output:       float64(t.Output) * p.Output / m,
	}
	d.Total = d.Input + d.CacheRead + d.CacheWrite5m + d.CacheWrite1h + d.Output
	return d
}

// Session is one transcript's totals.
type Session struct {
	// Model is the model of the session's first request.
	Model string    `json:"model"`
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
	// Requests counts API requests: assistant messages, each message.id once.
	Requests int    `json:"requests"`
	Tokens   Tokens `json:"tokens"`
	// Dollars prices each request by its own model; a model not in Prices adds no dollars.
	Dollars Dollars `json:"dollars"`
	// Unpriced counts the requests whose model isn't in Prices.
	Unpriced int `json:"unpriced,omitempty"`
	// FirstPrefix is the first request's context (input + cache read + cache write).
	FirstPrefix int64 `json:"first_prefix"`
	// MaxContext is the largest context of any request.
	MaxContext  int64 `json:"max_context"`
	Compactions int   `json:"compactions"`
}

// line is the part of a transcript line Summarize reads.
type line struct {
	Type      string    `json:"type"`
	Subtype   string    `json:"subtype"`
	Timestamp time.Time `json:"timestamp"`
	Message   struct {
		ID    string `json:"id"`
		Model string `json:"model"`
		Usage *usage `json:"usage"`
	} `json:"message"`
}

type usage struct {
	Input         int64 `json:"input_tokens"`
	CacheRead     int64 `json:"cache_read_input_tokens"`
	CacheCreation int64 `json:"cache_creation_input_tokens"`
	Output        int64 `json:"output_tokens"`
	Breakdown     *struct {
		FiveMin int64 `json:"ephemeral_5m_input_tokens"`
		OneHour int64 `json:"ephemeral_1h_input_tokens"`
	} `json:"cache_creation"`
}

// tokens splits u's cache write by TTL. Without a breakdown it is all 5-minute, the API default.
func (u usage) tokens() Tokens {
	t := Tokens{Input: u.Input, CacheRead: u.CacheRead, Output: u.Output, CacheWrite5m: u.CacheCreation}
	if b := u.Breakdown; b != nil && b.FiveMin+b.OneHour > 0 {
		t.CacheWrite5m, t.CacheWrite1h = b.FiveMin, b.OneHour
	}
	return t
}

type request struct {
	model  string
	tokens Tokens
}

// Summarize reads the transcript at path into its Session. Lines that aren't JSON are skipped.
// Claude Code splits an assistant message over several lines that repeat its usage, so each
// message.id counts once (with the largest output count seen); "<synthetic>" messages aren't
// requests.
func Summarize(path string) (Session, error) {
	f, err := os.Open(path)
	if err != nil {
		return Session{}, err
	}
	defer func() { _ = f.Close() }()

	var s Session
	var order []string
	reqs := map[string]*request{}
	r := bufio.NewReader(f)
	for {
		raw, err := r.ReadBytes('\n')
		if len(bytes.TrimSpace(raw)) > 0 {
			var l line
			if json.Unmarshal(raw, &l) == nil {
				s.add(l, reqs, &order)
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return Session{}, err
		}
	}

	for i, id := range order {
		q := reqs[id]
		if i == 0 {
			s.Model = q.model
			s.FirstPrefix = q.tokens.prefix()
		}
		s.Requests++
		s.Tokens = s.Tokens.Add(q.tokens)
		s.MaxContext = max(s.MaxContext, q.tokens.prefix())
		if p, ok := PriceOf(q.model); ok {
			s.Dollars = s.Dollars.Add(p.Cost(q.tokens))
		} else {
			s.Unpriced++
		}
	}
	return s, nil
}

func (s *Session) add(l line, reqs map[string]*request, order *[]string) {
	if !l.Timestamp.IsZero() {
		if s.Start.IsZero() {
			s.Start = l.Timestamp
		}
		s.End = l.Timestamp
	}
	switch {
	case l.Type == "system" && l.Subtype == "compact_boundary":
		s.Compactions++
	case l.Type == "assistant":
		m := l.Message
		if m.Usage == nil || m.Model == "<synthetic>" {
			return
		}
		t := m.Usage.tokens()
		id := m.ID
		if id == "" {
			id = fmt.Sprintf("#%d", len(*order))
		}
		if q, ok := reqs[id]; ok {
			if t.Output > q.tokens.Output {
				q.tokens = t
			}
			return
		}
		reqs[id] = &request{model: m.Model, tokens: t}
		*order = append(*order, id)
	}
}
