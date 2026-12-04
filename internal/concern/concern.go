// Package concern files what agents find outside their scope into the project's concern inbox: a
// standing feature (slug "inbox", kind: inbox) whose tickets are the concerns. The inbox is created
// on first use with the next feature serial and is never readied or dispatched. A concern is a
// draft ticket until a person (or mgmt) resolves it, which marks it done with a note.
package concern

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/ticket"
)

// Slug is the inbox feature's slug: it lives in .scratch/inbox-<NNNNN>/.
const Slug = "inbox"

// Max is the most concerns the inbox holds: ticket numbers run 01-99.
const Max = 99

// ResolutionHeading is the section a resolve note goes under in the concern.
const ResolutionHeading = "Resolution"

// RaisedDetail starts the event-log detail of a concern being raised.
const RaisedDetail = "concern raised"

// ErrNoInbox is returned when the project has no inbox yet.
var ErrNoInbox = errors.New("no concern inbox yet: nothing has been raised")

// Request is one concern to raise.
type Request struct {
	Title   string
	Body    string
	Touches []string
	// RaisedBy is the feature (<NNNNN>) or ticket (<NNNNN>/<NN>) whose agent raised it, or "".
	RaisedBy string
	// Branch is the raising agent's branch, or "".
	Branch string
	Actor  ticket.Actor
}

// Raise writes req as a draft ticket in root's inbox, creating the inbox if there is none, and logs
// its creation. It runs under the ticket lock, so concurrent raises get distinct numbers. It fails
// when the inbox already holds Max concerns.
func Raise(root string, req Request) (*ticket.Ticket, error) {
	title := oneLine(req.Title)
	if title == "" {
		return nil, errors.New("empty concern title")
	}
	unlock, err := ticket.Lock(root)
	if err != nil {
		return nil, err
	}
	defer unlock()

	dir, serial, err := inboxDir(root)
	if errors.Is(err, ErrNoInbox) {
		dir, serial, err = createInbox(root)
	}
	if err != nil {
		return nil, err
	}
	issues := filepath.Join(dir, "issues")
	n, err := nextNumber(issues)
	if err != nil {
		return nil, err
	}
	if n > Max {
		return nil, fmt.Errorf("the concern inbox (feature %s) is full: it holds %d concerns, the most it can; "+
			"ask mgmt or a person to archive resolved ones", feature.FormatSerial(serial), Max)
	}
	id := ticket.ID{Feature: serial, Number: n}
	path := filepath.Join(issues, fmt.Sprintf("%02d-%s.md", n, slugify(title)))
	fm := ticket.NewFrontmatter()
	fm.SetString("title", title)
	fm.SetPlain("status", string(ticket.Draft))
	fm.SetStrings("touches", req.Touches)
	fm.SetString("raised_by", req.RaisedBy)
	fm.SetString("raised_branch", req.Branch)
	body := "\n# " + title + "\n"
	if b := strings.TrimSpace(req.Body); b != "" {
		body += "\n" + b + "\n"
	}
	data, err := fm.Render([]byte(body))
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(issues, 0o755); err != nil {
		return nil, err
	}
	if err := ticket.WriteAtomic(path, data); err != nil {
		return nil, err
	}
	t, err := ticket.Find(root, id)
	if err != nil {
		return nil, err
	}
	detail := RaisedDetail
	if req.RaisedBy != "" {
		detail += " by " + req.RaisedBy
	}
	if err := events.Append(root, events.Event{
		TS: time.Now().UTC(), Ticket: id.String(), To: string(ticket.Draft), Actor: string(req.Actor), Detail: detail,
	}); err != nil {
		return t, fmt.Errorf("concern %s written but event not logged: %w", id, err)
	}
	return t, nil
}

// Resolve marks concern n of root's inbox done, recording note under ## Resolution. Only a person
// (mgmt runs as one) resolves concerns.
func Resolve(root string, actor ticket.Actor, n int, note string) (events.Event, error) {
	note = strings.TrimSpace(note)
	if note == "" {
		return events.Event{}, errors.New("empty resolution note")
	}
	_, serial, err := inboxDir(root)
	if err != nil {
		return events.Event{}, err
	}
	_, ev, err := ticket.Transition(root, ticket.Request{
		ID: ticket.ID{Feature: serial, Number: n}, From: ticket.Draft, To: ticket.Done, Actor: actor,
		Detail: "concern resolved: " + oneLine(note),
		Check:  Check,
		Edit: func(t *ticket.Ticket) error {
			t.AppendSection(ResolutionHeading, note)
			return nil
		},
	})
	return ev, err
}

// Check is the inbox's state machine: a person resolves a draft concern (draft → done). Nothing
// else moves a concern.
func Check(from, to ticket.Status, actor ticket.Actor) error {
	if from == ticket.Draft && to == ticket.Done {
		if actor == ticket.Human {
			return nil
		}
		return &ticket.TransitionError{From: from, To: to, Actor: actor, Allowed: []ticket.Actor{ticket.Human}}
	}
	return &ticket.TransitionError{From: from, To: to, Actor: actor}
}

// Inbox returns the inbox among store's features, or nil.
func Inbox(store *feature.Store) *feature.Feature {
	for _, f := range store.Features {
		if feature.IsInbox(f) {
			return f
		}
	}
	return nil
}

// Open returns the inbox's concerns that are not resolved, by number.
func Open(inbox *feature.Feature) []*ticket.Ticket {
	if inbox == nil {
		return nil
	}
	var out []*ticket.Ticket
	for _, t := range inbox.Tickets {
		if t.Status != ticket.Done {
			out = append(out, t)
		}
	}
	return out
}

// IsInbox reports whether feature serial under root is the concern inbox. A feature that doesn't
// exist is not.
func IsInbox(root string, serial int) (bool, error) {
	dirs, err := filepath.Glob(filepath.Join(root, ticket.ScratchDir, "*-"+feature.FormatSerial(serial)))
	if err != nil || len(dirs) == 0 {
		return false, err
	}
	f, err := feature.Find(root, serial)
	if err != nil {
		return false, err
	}
	return feature.IsInbox(f), nil
}

// inboxDir finds the inbox's directory and serial under root: the one feature whose spec says
// kind: inbox. Call it under the ticket lock when the answer decides a write.
func inboxDir(root string) (string, int, error) {
	store, err := feature.Load(root)
	if err != nil {
		return "", 0, err
	}
	var found []*feature.Feature
	for _, f := range store.Features {
		if feature.IsInbox(f) {
			found = append(found, f)
		}
	}
	switch len(found) {
	case 0:
		return "", 0, ErrNoInbox
	case 1:
		return found[0].Dir, found[0].Serial, nil
	}
	return "", 0, fmt.Errorf("more than one concern inbox: %s and %s", found[0].Dir, found[1].Dir)
}

// createInbox makes the inbox feature with the next serial under root.
func createInbox(root string) (string, int, error) {
	serial, err := nextSerial(root)
	if err != nil {
		return "", 0, err
	}
	dir := filepath.Join(root, ticket.ScratchDir, Slug+"-"+feature.FormatSerial(serial))
	if err := os.MkdirAll(filepath.Join(dir, "issues"), 0o755); err != nil {
		return "", 0, err
	}
	spec := "---\nstatus: draft\nkind: " + feature.KindInbox + "\n---\n\n# Concern inbox\n\n" +
		"Concerns agents raised with `rotor concern`: things worth doing outside the scope of the work\n" +
		"they were on. rotor never readies or dispatches this feature. The planner groups concerns into\n" +
		"real features with the human and closes each with `rotor concern resolve <NN> \"<where it went>\"`;\n" +
		"mgmt only removes duplicates.\n"
	if err := ticket.WriteAtomic(filepath.Join(dir, feature.SpecFile), []byte(spec)); err != nil {
		return "", 0, err
	}
	return dir, serial, nil
}

// nextSerial is one more than the highest feature serial under root/.scratch, or 1.
func nextSerial(root string) (int, error) {
	entries, err := os.ReadDir(filepath.Join(root, ticket.ScratchDir))
	if err != nil && !os.IsNotExist(err) {
		return 0, err
	}
	top := 0
	for _, e := range entries {
		if _, serial, ok := ticket.ParseFeatureDir(e.Name()); ok && e.IsDir() {
			top = max(top, serial)
		}
	}
	return top + 1, nil
}

var numberRe = regexp.MustCompile(`^(\d{2})-.*\.md$`)

// nextNumber is one more than the highest ticket number in issues, counting files that don't
// parse, or 1.
func nextNumber(issues string) (int, error) {
	entries, err := os.ReadDir(issues)
	if err != nil && !os.IsNotExist(err) {
		return 0, err
	}
	top := 0
	for _, e := range entries {
		if m := numberRe.FindStringSubmatch(e.Name()); m != nil && !e.IsDir() {
			n, _ := strconv.Atoi(m[1])
			top = max(top, n)
		}
	}
	return top + 1, nil
}

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

// slugify turns a title into a file-name slug of at most 40 characters.
func slugify(title string) string {
	s := strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(title), "-"), "-")
	if len(s) > 40 {
		s = strings.TrimRight(s[:40], "-")
	}
	if s == "" {
		return "concern"
	}
	return s
}

// oneLine collapses s's whitespace, newlines included, to single spaces.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
