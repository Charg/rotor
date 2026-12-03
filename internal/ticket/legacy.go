package ticket

import (
	"fmt"
	"strings"
)

// LegacyError is the refusal of the board and rotor doctor to start while tickets are still in the
// per-ticket lifecycle (LegacyStatuses), which rotor no longer runs.
type LegacyError struct {
	Tickets []*Ticket
}

func (e *LegacyError) Error() string {
	names := make([]string, len(e.Tickets))
	for i, t := range e.Tickets {
		names[i] = fmt.Sprintf("%s (%s)", t.ID, t.Status)
	}
	return fmt.Sprintf("%d ticket%s still in the per-ticket lifecycle, which rotor no longer runs: %s. "+
		"Features are the unit of work now: finish those tickets with the rotor release that started them, "+
		"or set their status to ready or done by hand",
		len(e.Tickets), plural(len(e.Tickets)), strings.Join(names, ", "))
}

// CheckLegacy returns a *LegacyError naming the tickets in s still in one of the LegacyStatuses, or
// nil when there are none.
func (s *Store) CheckLegacy() error {
	var legacy []*Ticket
	for _, t := range s.Tickets {
		if t.Legacy() {
			legacy = append(legacy, t)
		}
	}
	if len(legacy) == 0 {
		return nil
	}
	return &LegacyError{Tickets: legacy}
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// CheckLegacyAt loads the tickets under root and returns CheckLegacy's refusal, if any.
func CheckLegacyAt(root string) error {
	s, err := Load(root)
	if err != nil {
		return err
	}
	return s.CheckLegacy()
}
