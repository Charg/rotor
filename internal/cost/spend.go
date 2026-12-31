package cost

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Charg/rotor/internal/events"
)

// RoleDirector is a goal director's tick, or a fork of one a person questions from the board;
// its Ref's Subject is SubjectTick or SubjectFork and its Round the tick's number.
const RoleDirector = "director"

// Subjects of a RoleDirector Ref.
const (
	SubjectTick = "tick"
	SubjectFork = "fork"
)

// A tick's start note, logged on its goal's event key: "director tick <n> <addr>, session <id>";
// a fork of one: "director fork of tick <n> <addr>, session <id>".
var directorRe = regexp.MustCompile(`\bdirector (fork of )?tick (\d+) [^\s,;]+, session ([\w-]+)`)

// GoalRefs lists, in order and each once, the director tick and fork sessions evs record for goal
// slug: the start notes on events keyed "goal:<slug>" (goal.EventKey), which Refs never reads.
func GoalRefs(evs []events.Event, slug string) []Ref {
	key := "goal:" + slug
	var out []Ref
	seen := map[string]bool{}
	for _, e := range evs {
		if e.Ticket != key {
			continue
		}
		for _, m := range directorRe.FindAllStringSubmatch(e.Detail, -1) {
			if seen[m[3]] {
				continue
			}
			seen[m[3]] = true
			n, _ := strconv.Atoi(m[2])
			subject := SubjectTick
			if m[1] != "" {
				subject = SubjectFork
			}
			out = append(out, Ref{Session: m[3], Role: RoleDirector, Subject: subject, Round: n})
		}
	}
	return out
}

// SpendCache keeps what live spend has read, so a pass reads only what changed: session → its
// transcript's path (found once, and again only once that path is gone), path → (size, mtime,
// Session) (summarised again only when the file's size or mtime changed), and each digest by
// (size, mtime). A session with no transcript is looked for again only after MissRetry, and with
// Fresh set a changed transcript is summarised again at most once per Fresh. It is safe for
// concurrent use.
type SpendCache struct {
	// Fresh is how long a transcript's summary stands although the transcript grew: 0 summarises
	// it again on every change; the reconciler, which asks every pass, sets it (SpendFresh).
	Fresh time.Duration
	// Now is the clock (nil: time.Now).
	Now func() time.Time

	dir, data string

	mu      sync.Mutex
	paths   map[string]string    // session → transcript
	misses  map[string]time.Time // session → when no transcript was found
	files   map[string]cachedSession
	digests map[string]cachedDigest
	// summaries and finds count Summarize and Find calls, for tests.
	summaries, finds int
}

type stamp struct {
	size  int64
	mtime time.Time
}

type cachedSession struct {
	stamp
	at time.Time // when it was summarised
	s  Session
}

// MissRetry is how long a SpendCache trusts that a session has no transcript before it looks again
// (a glob over every project directory).
const MissRetry = time.Minute

// SpendFresh is the Fresh the reconciler gives its SpendCache: a running agent's spend is at most
// this old, and its transcript is read at most this often.
const SpendFresh = 30 * time.Second

type cachedDigest struct {
	stamp
	d Digest
}

// NewSpendCache is a SpendCache of the transcripts under Claude Code config directory dir
// (ConfigDir() for Claude Code's own) and the digests under the project's data directory data.
func NewSpendCache(dir, data string) *SpendCache {
	return &SpendCache{
		dir: dir, data: data,
		paths: map[string]string{}, misses: map[string]time.Time{}, files: map[string]cachedSession{}, digests: map[string]cachedDigest{},
	}
}

// Session is session id's transcript totals, summarised again only when its transcript's size or
// mtime changed since the last call (and Fresh has passed). The error wraps ErrNoTranscript when
// there is none.
func (c *SpendCache) Session(id string) (Session, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	if c.Now != nil {
		now = c.Now()
	}
	if t, ok := c.misses[id]; ok && now.Sub(t) < MissRetry {
		return Session{}, fmt.Errorf("session %s: %w", id, ErrNoTranscript)
	}
	path, known := c.paths[id]
	var st fs.FileInfo
	var err error
	if known {
		if st, err = os.Stat(path); err != nil {
			delete(c.paths, id)
			delete(c.files, path)
			known = false
		}
	}
	if !known {
		c.finds++
		if path, err = FindIn(c.dir, id); err != nil {
			if errors.Is(err, ErrNoTranscript) {
				c.misses[id] = now
			}
			return Session{}, err
		}
		delete(c.misses, id)
		if st, err = os.Stat(path); err != nil {
			return Session{}, err
		}
		c.paths[id] = path
	}
	k := stamp{st.Size(), st.ModTime()}
	if e, ok := c.files[path]; ok && (e.stamp == k || now.Sub(e.at) < c.Fresh) {
		return e.s, nil
	}
	c.summaries++
	s, err := Summarize(path)
	if err != nil {
		return Session{}, err
	}
	c.files[path] = cachedSession{k, now, s}
	return s, nil
}

// Digest is job serial's digest (Load), read again only when the file changed; ok is false when
// the job has none.
func (c *SpendCache) Digest(serial int) (d Digest, ok bool, err error) {
	path := DigestPath(c.data, serial)
	c.mu.Lock()
	defer c.mu.Unlock()
	st, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		delete(c.digests, path)
		return Digest{}, false, nil
	}
	if err != nil {
		return Digest{}, false, err
	}
	k := stamp{st.Size(), st.ModTime()}
	if e, ok := c.digests[path]; ok && e.stamp == k {
		return e.d, true, nil
	}
	if d, err = Load(c.data, serial); err != nil {
		return Digest{}, false, err
	}
	c.digests[path] = cachedDigest{k, d}
	return d, true, nil
}

// Goal is what GoalSpend sums for a goal: its slug (its ticks' event key) and the serials of the
// jobs whose goal field names it.
type Goal struct {
	Slug string
	Jobs []int
}

// Spend is a goal's live spend: its jobs' sessions and its ticks' (forks included), running ones
// included. Missing counts sessions neither a transcript nor a digest gives, which count in no
// total.
type Spend struct {
	All     Amount `json:"all"`
	Jobs    Amount `json:"jobs"`
	Ticks   Amount `json:"ticks"`
	Missing int    `json:"missing,omitempty"`
}

// Dollars is the goal's spend in dollars.
func (s Spend) Dollars() float64 { return s.All.Dollars.Total }

// GoalSpend sums goal g's spend from the sessions evs record: each job's (Refs) and the goal's
// ticks and forks (GoalRefs), through cache. A session a job's digest summarised (a reaped job's,
// whose transcript may be gone) comes from the digest; any other is its transcript's current
// totals, so a running session counts what it has spent so far.
func GoalSpend(evs []events.Event, g Goal, cache *SpendCache) (Spend, error) {
	var sp Spend
	add := func(to *Amount, ref Ref, digested map[string]*Session) {
		if s := digested[ref.Session]; s != nil {
			*to = to.Add(amountOf(s))
			return
		}
		s, err := cache.Session(ref.Session)
		if err != nil {
			sp.Missing++
			return
		}
		*to = to.Add(amountOf(&s))
	}
	byJob := map[string][]events.Event{} // the log read once, not once per job
	if len(g.Jobs) > 0 {
		for _, e := range evs {
			id, _, _ := strings.Cut(e.Ticket, "/")
			byJob[id] = append(byJob[id], e)
		}
	}
	for _, n := range g.Jobs {
		d, ok, err := cache.Digest(n)
		if err != nil {
			return Spend{}, fmt.Errorf("goal %s: %w", g.Slug, err)
		}
		digested := map[string]*Session{}
		if ok {
			for _, e := range d.Sessions {
				if e.Session != nil {
					digested[e.ID] = e.Session
				}
			}
		}
		for _, ref := range Refs(byJob[fmt.Sprintf("%05d", n)], n) {
			add(&sp.Jobs, ref, digested)
		}
	}
	for _, ref := range GoalRefs(evs, g.Slug) {
		add(&sp.Ticks, ref, nil)
	}
	sp.All = sp.Jobs.Add(sp.Ticks)
	return sp, nil
}
