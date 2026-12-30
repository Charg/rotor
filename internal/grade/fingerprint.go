package grade

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"github.com/Charg/rotor/internal/ticket"
)

// Fingerprint is a short stable hash of the settings and texts a result was made under, so a kept
// result can be told from one the current configuration would give (Kept.Config, and
// review.Report.Config). Pass resolved values and contents, never a path or anything else that
// varies between runs; parts and their items are told apart, and order counts.
func Fingerprint(parts ...[]string) string {
	h := sha256.New()
	for _, p := range parts {
		fmt.Fprintf(h, "%q\n", p)
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// ticketConfig is the Fingerprint of what ticket t is graded under: the grader's command, the
// grader prompt template in use, and the ticket's title and body (not its frontmatter's status).
func (g *Grader) ticketConfig(t *ticket.Ticket) (string, error) {
	_, text, err := jobPrompt(g.root(), g.D.Config.Grader.Prompt)
	if err != nil {
		return "", err
	}
	return Fingerprint(g.D.Config.Grader.Command, []string{text, t.Title, string(t.Body)}), nil
}

// configMatches reports whether a result saved under fingerprint saved still stands under current.
// A result saved before fingerprints has none and matches, so upgrading rotor regrades nothing.
func configMatches(saved, current string) bool { return saved == "" || saved == current }
