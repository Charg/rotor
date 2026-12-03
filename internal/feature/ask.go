package feature

import (
	"bufio"
	"bytes"
	"fmt"
	"strings"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/ticket"
)

// Section headings a question and its answer are recorded under, in the spec or in the ticket the
// question is about.
const (
	QuestionHeading = "Question"
	AnswerHeading   = "Answer"
)

// AppendSection appends a "## heading" section holding text to the end of the spec's body.
func (f *Feature) AppendSection(heading, text string) {
	f.Body = ticket.WithSection(f.Body, heading, text)
	f.dirty = true
}

// Ask moves feature serial from in-progress to needs-input for its worker (`rotor feature ask`)
// and records question under ## Question: in ticket n's file when n is set, else in the spec.
func Ask(root string, serial, n int, question string) (events.Event, error) {
	question = strings.TrimSpace(question)
	if question == "" {
		return events.Event{}, fmt.Errorf("empty question")
	}
	detail := question
	if n != 0 {
		detail = fmt.Sprintf("on ticket %02d: %s", n, question)
	}
	_, ev, err := Transition(root, Request{
		Serial: serial, From: ticket.InProgress, To: ticket.NeedsInput, Actor: ticket.Worker, Detail: detail,
		Edit: func(f *Feature) error {
			if n == 0 {
				f.AppendSection(QuestionHeading, question)
				return nil
			}
			t := f.Ticket(n)
			if t == nil {
				return fmt.Errorf("no ticket %02d", n)
			}
			t.AppendSection(QuestionHeading, question)
			return ticket.WriteFile(t)
		},
	})
	return ev, err
}

// Question returns the feature's open question and the ticket it is on (nil for the spec): the
// last section of the spec or of a ticket when that section is a ## Question, which no ## Answer
// has followed yet. It returns "" and nil when no question is open.
func (f *Feature) Question() (string, *ticket.Ticket) {
	if h, text := lastSection(f.Body); h == QuestionHeading {
		return text, nil
	}
	for _, t := range f.Tickets {
		if h, text := lastSection(t.Body); h == QuestionHeading {
			return text, t
		}
	}
	return "", nil
}

// RecordAnswer appends answer under ## Answer where the open question is (Question): in its
// ticket's file, which it writes, or in the spec, which the caller writes. With no open question
// it goes in the spec. Run it in a Transition's Edit, under the ticket lock.
func RecordAnswer(f *Feature, answer string) (*ticket.Ticket, error) {
	if _, t := f.Question(); t != nil {
		t.AppendSection(AnswerHeading, answer)
		return t, ticket.WriteFile(t)
	}
	f.AppendSection(AnswerHeading, answer)
	return nil, nil
}

// lastSection returns the heading and text of body's last "## " section, skipping fenced code.
func lastSection(body []byte) (heading, text string) {
	var lines []string
	fenced := false
	sc := bufio.NewScanner(bytes.NewReader(body))
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			fenced = !fenced
		}
		switch {
		case !fenced && strings.HasPrefix(line, "## "):
			heading, lines = strings.TrimSpace(strings.TrimPrefix(line, "## ")), nil
		case !fenced && strings.HasPrefix(line, "# "):
			heading, lines = "", nil
		case heading != "":
			lines = append(lines, line)
		}
	}
	return heading, strings.TrimSpace(strings.Join(lines, "\n"))
}
