package ship

import (
	"strings"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/ticket"
)

// EventKey is the event log's ticket field for repo's ship events.
func EventKey(repo string) string { return "ship:" + repo }

// Log appends "ship: <detail>" to the event log on repo's key (EventKey), actor rotor.
func Log(data, repo, detail string) error {
	return events.Append(data, events.Event{Ticket: EventKey(repo), Actor: string(ticket.Rotor), Detail: "ship: " + detail})
}

// firstLine is s's first line.
func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}
