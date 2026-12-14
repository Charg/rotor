package cost

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/home"
)

// Roles of the sessions a digest lists.
const (
	RoleWorker = "worker"
	RoleGrader = "grader"
	// RoleReviewer is a code reviewer (review.Stage); its Ref's Subject is the reviewer's name.
	RoleReviewer = "reviewer"
	// RoleJudge is code review's judge.
	RoleJudge = "judge"
)

// SubjectUnit is the subject of a whole-unit grader: it judged the job, not one ticket.
const SubjectUnit = "unit"

// Dir is where the digests live, relative to the project's data directory.
const Dir = home.State + "/costs"

// DigestPath is job serial's digest, <data>/state/costs/<NNNNN>.json.
func DigestPath(data string, serial int) string {
	return filepath.Join(data, Dir, fmt.Sprintf("%05d.json", serial))
}

// Ref is an agent session the event log records for a job.
type Ref struct {
	Session string
	Role    string // RoleWorker, RoleGrader, RoleReviewer or RoleJudge
	// Subject is what a grader judged: a ticket ("00034/01") or SubjectUnit; a reviewer's name for
	// a reviewer; "" for a worker or the judge.
	Subject string
	// Round is the job's grading round the session belongs to: a worker's work is graded in the
	// round after the gradings before it, a grader judges the round its job is in, and a reviewer
	// or the judge reviews the work that round graded.
	Round int
}

var (
	workerRe = regexp.MustCompile(`\bworker [^\s,;]+, session ([\w-]+)`)
	graderRe = regexp.MustCompile(`\bgrader [^\s,;]+ for (\d{5}(?:/\d{2})?), session ([\w-]+)`)
	// A retried grader's note names its subject first: "<id>: <problem>; retrying with grader
	// <addr>, session <id>".
	retryRe   = regexp.MustCompile(`\bretrying with grader [^\s,;]+, session ([\w-]+)`)
	subjectRe = regexp.MustCompile(`(?:^|: |; )(\d{5}(?:/\d{2})?): `)
	// Review's start notes (review.Stage), a retry's included: "reviewer <name> <addr>, session
	// <id>" and "judge <addr>, session <id>".
	reviewerRe = regexp.MustCompile(`\breviewer ([a-z][a-z0-9_-]*) [^\s,;]+, session ([\w-]+)`)
	judgeRe    = regexp.MustCompile(`\bjudge [^\s,;:]+, session ([\w-]+)`)
)

// Refs lists, in order and each once, the worker, grader, reviewer and judge sessions evs record
// for job serial:
// the ", session <id>" its start events carry (dispatch.SessionDetail).
func Refs(evs []events.Event, serial int) []Ref {
	id := fmt.Sprintf("%05d", serial)
	var out []Ref
	seen := map[string]bool{}
	add := func(r Ref) {
		if !seen[r.Session] {
			seen[r.Session] = true
			out = append(out, r)
		}
	}
	gradings := 0
	for _, e := range evs {
		if e.Ticket != id && !strings.HasPrefix(e.Ticket, id+"/") {
			continue
		}
		if e.Ticket == id && e.From == "in-progress" && e.To == "grading" {
			gradings++
		}
		for _, m := range workerRe.FindAllStringSubmatch(e.Detail, -1) {
			add(Ref{Session: m[1], Role: RoleWorker, Round: gradings + 1})
		}
		grader := func(subject, session string) {
			if subject == id {
				subject = SubjectUnit
			}
			add(Ref{Session: session, Role: RoleGrader, Subject: subject, Round: gradings})
		}
		for _, m := range graderRe.FindAllStringSubmatch(e.Detail, -1) {
			grader(m[1], m[2])
		}
		for _, m := range retryRe.FindAllStringSubmatchIndex(e.Detail, -1) {
			grader(lastSubject(e.Detail[:m[0]]), e.Detail[m[2]:m[3]])
		}
		for _, m := range reviewerRe.FindAllStringSubmatch(e.Detail, -1) {
			add(Ref{Session: m[2], Role: RoleReviewer, Subject: m[1], Round: gradings})
		}
		for _, m := range judgeRe.FindAllStringSubmatch(e.Detail, -1) {
			add(Ref{Session: m[1], Role: RoleJudge, Round: gradings})
		}
	}
	return out
}

// lastSubject is the subject of the last grade note that starts in s, or "" when none does.
func lastSubject(s string) string {
	ms := subjectRe.FindAllStringSubmatch(s, -1)
	if len(ms) == 0 {
		return ""
	}
	return ms[len(ms)-1][1]
}

// Entry is one session of a digest. A session whose transcript can't be found is Missing and has
// no Session; one that can't be read has an Error. Neither counts in the totals.
type Entry struct {
	ID       string `json:"session"`
	Role     string `json:"role"`
	Subject  string `json:"subject,omitempty"`
	Round    int    `json:"round"`
	Missing  bool   `json:"missing,omitempty"`
	Error    string `json:"error,omitempty"`
	*Session `json:",omitempty"`
}

// Amount sums sessions.
type Amount struct {
	Sessions int     `json:"sessions"`
	Requests int     `json:"requests"`
	Tokens   Tokens  `json:"tokens"`
	Dollars  Dollars `json:"dollars"`
	Unpriced int     `json:"unpriced,omitempty"`
}

// Add returns a + b.
func (a Amount) Add(b Amount) Amount {
	return Amount{
		Sessions: a.Sessions + b.Sessions, Requests: a.Requests + b.Requests,
		Tokens: a.Tokens.Add(b.Tokens), Dollars: a.Dollars.Add(b.Dollars), Unpriced: a.Unpriced + b.Unpriced,
	}
}

func amountOf(s *Session) Amount {
	return Amount{Sessions: 1, Requests: s.Requests, Tokens: s.Tokens, Dollars: s.Dollars, Unpriced: s.Unpriced}
}

// Totals are a digest's sums by role and over every session.
type Totals struct {
	Roles map[string]Amount `json:"roles"`
	All   Amount            `json:"all"`
}

// Digest is a job's cost, written at reap to DigestPath.
type Digest struct {
	Serial   int     `json:"serial"`
	Slug     string  `json:"slug"`
	Kind     string  `json:"kind"`
	Tickets  int     `json:"tickets"`
	Sessions []Entry `json:"sessions"`
	Missing  int     `json:"missing,omitempty"`
	Totals   Totals  `json:"totals"`
}

// Job is what a digest says about its job.
type Job struct {
	Serial  int
	Slug    string
	Kind    string
	Tickets int
}

// Build summarises each of refs with the transcript find returns for it into j's digest. find
// wrapping ErrNoTranscript marks the session missing.
func Build(j Job, refs []Ref, find func(id string) (string, error)) Digest {
	d := Digest{
		Serial: j.Serial, Slug: j.Slug, Kind: j.Kind, Tickets: j.Tickets,
		Sessions: []Entry{}, Totals: Totals{Roles: map[string]Amount{}},
	}
	for _, r := range refs {
		e := Entry{ID: r.Session, Role: r.Role, Subject: r.Subject, Round: r.Round}
		path, err := find(r.Session)
		if err == nil {
			var s Session
			if s, err = Summarize(path); err == nil {
				e.Session = &s
			}
		}
		switch {
		case errors.Is(err, ErrNoTranscript):
			e.Missing = true
			d.Missing++
		case err != nil:
			e.Error = err.Error()
			d.Missing++
		default:
			a := amountOf(e.Session)
			d.Totals.Roles[r.Role] = d.Totals.Roles[r.Role].Add(a)
			d.Totals.All = d.Totals.All.Add(a)
		}
		d.Sessions = append(d.Sessions, e)
	}
	return d
}

// Write writes d to DigestPath under root unless the file already holds the same content, and
// reports whether it wrote.
func Write(data string, d Digest) (bool, error) {
	b, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return false, err
	}
	b = append(b, '\n')
	path := DigestPath(data, d.Serial)
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, b) {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return false, err
	}
	return true, os.Rename(tmp, path)
}
