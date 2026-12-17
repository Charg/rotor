package goal

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/ticket"
)

var noteRe = regexp.MustCompile(`(?m)^## n(\d+) `)

// AppendNote appends a steering note to goal slug's steering.md under the ticket lock, headed by
// its id n<k> (one more than the highest there) and the time, and returns the id. The goal must
// exist and not be final.
func AppendNote(data, slug, text string, now time.Time) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", errors.New("empty note")
	}
	unlock, err := ticket.Lock(data)
	if err != nil {
		return "", err
	}
	defer unlock()
	g, err := Load(data, slug)
	if err != nil {
		return "", err
	}
	if g.Status.Final() {
		return "", fmt.Errorf("goal %s is %s: it takes no more notes", slug, g.Status)
	}
	return WriteNote(g, text, now)
}

// WriteNote is AppendNote for a goal already read under the ticket lock, such as in a
// Transition's Edit (rotor goal reopen --note): it takes no lock and doesn't check the status.
func WriteNote(g *Goal, text string, now time.Time) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", errors.New("empty note")
	}
	path := filepath.Join(g.Dir, SteeringFile)
	old, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	next := 1
	for _, m := range noteRe.FindAllSubmatch(old, -1) {
		if n, _ := strconv.Atoi(string(m[1])); n >= next {
			next = n + 1
		}
	}
	id := "n" + strconv.Itoa(next)
	var b strings.Builder
	b.Write(old)
	if len(old) == 0 {
		b.WriteString("# Steering notes for " + g.Slug + "\n")
	}
	fmt.Fprintf(&b, "\n## %s %s\n\n%s\n", id, now.UTC().Format(time.RFC3339), text)
	return id, ticket.WriteAtomic(path, []byte(b.String()))
}
