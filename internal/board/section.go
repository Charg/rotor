package board

import (
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/ticket"
)

// Section is where a job goes on the board, by what a person has to do with it.
type Section string

// Sections.
const (
	NeedsYou Section = "needs-you"
	Running  Section = "running"
	Queued   Section = "queued"
	Drafts   Section = "drafts"
	Done     Section = "done"
)

// Sections are the board's sections in order.
var Sections = []Section{NeedsYou, Running, Queued, Drafts, Done}

// Title is the section's heading.
func (s Section) Title() string {
	switch s {
	case NeedsYou:
		return "Needs you"
	case Running:
		return "Running"
	case Queued:
		return "Queued"
	case Drafts:
		return "Drafts"
	case Done:
		return "Done"
	}
	return string(s)
}

// Section is the section f belongs to: NeedsYou exactly when it has a Callout, else by its status.
func (s *State) Section(f *job.Job) Section {
	if _, ok := s.Callout(f); ok {
		return NeedsYou
	}
	switch f.Status {
	case ticket.Ready:
		return Queued
	case ticket.Draft:
		return Drafts
	case ticket.Done, ticket.Superseded:
		return Done
	}
	return Running
}
