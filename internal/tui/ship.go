package tui

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/lock"
	"github.com/Charg/rotor/internal/ship"
)

// The header shows each repo with [ship] on (shipRepos) as one part (shipPart), from its ship
// record (Files.Ships): "ship <sha> ✓", "building <sha>", "ship failed <sha>" or "delivering <sha>"
// with "(retry 14:05)" after a failed try; prefixed by the repo's name in a project of several
// repos, and absent before its first build. S asks for a build of every such repo's head and L
// delivers each one's newest kept build again, after a confirmation: ship.RequestBuild and
// ship.Redeliver, as rotor ship and rotor ship deliver do.

// shipRepos are the configs of the project's repos with [ship] on.
func (m *Model) shipRepos() []config.Config {
	var out []config.Config
	for _, r := range m.opts.Config.ProjectOf().Repos {
		if r.Config.Ship.Enabled() {
			out = append(out, r.Config)
		}
	}
	return out
}

// shipSHA is how the board shows a commit.
func shipSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// shipText is repo's ship state on the board, styled; "" before anything happened.
func shipText(r ship.Record) string {
	switch d := r.Delivery; {
	case r.Building():
		return stWarn.Render("building " + shipSHA(r.Attempt.SHA))
	case r.Attempt != nil && r.Attempt.Outcome == ship.Failed:
		return stErrText.Render("ship failed " + shipSHA(r.Attempt.SHA))
	case d != nil && d.Attempts > 0 && !r.Delivering():
		return stWarn.Render(fmt.Sprintf("delivering %s (retry %s)", shipSHA(d.SHA), d.Next.Local().Format("15:04")))
	case d != nil:
		return stWarn.Render("delivering " + shipSHA(d.SHA))
	case r.Shipped != "":
		return stOK.Render("ship " + shipSHA(r.Shipped) + " ✓")
	}
	return ""
}

// shipParts are the header's ship parts, one per repo with ship on and a record.
func (m *Model) shipParts() []headPart {
	repos := m.shipRepos()
	var out []headPart
	for _, rc := range repos {
		s := shipText(m.files.Ships[rc.Repo])
		if s == "" {
			continue
		}
		if len(m.opts.Config.ProjectOf().Repos) > 1 {
			s = stDim.Render(rc.Repo+":") + " " + s
		}
		out = append(out, headPart{text: s, drop: dropShip, dot: len(out) > 0})
	}
	return out
}

// shipHints are the board's ship keys, when a repo has ship on.
func (m *Model) shipHints() []string {
	if len(m.shipRepos()) == 0 {
		return nil
	}
	return []string{"S rebuild", "L redeliver"}
}

// shipKey handles S (a build of each ship repo's head) and L (each one's newest kept build
// delivered again), after a confirmation.
func (m *Model) shipKey(key string) tea.Cmd {
	if m.opts.ReadOnly {
		m.fail(fmt.Errorf("%s: read-only board (another board or rotor command holds %s)", key, lock.Board))
		return nil
	}
	repos := m.shipRepos()
	if len(repos) == 0 {
		m.fail(fmt.Errorf("%s: ship is off: add a [ship] section with build commands to %s", key,
			filepath.Join(m.opts.Config.Root, config.FileName)))
		return nil
	}
	names := make([]string, len(repos))
	for i, rc := range repos {
		names[i] = rc.Repo
	}
	data, now := m.opts.Data, m.opts.Now()
	if key == "S" {
		m.ask("build the default branch's head of "+strings.Join(names, ", ")+" now?", m.run("ship", func(context.Context) (string, error) {
			for _, n := range names {
				if err := ship.RequestBuild(data, n, "", now); err != nil {
					return "", fmt.Errorf("repo %s: %w", n, err)
				}
			}
			return "build of " + strings.Join(names, ", ") + " queued", nil
		}))
		return nil
	}
	m.ask("deliver the newest build of "+strings.Join(names, ", ")+" again?", m.run("deliver", func(context.Context) (string, error) {
		var done []string
		for _, n := range names {
			sha, err := ship.Redeliver(data, n, "")
			if err != nil {
				return "", fmt.Errorf("repo %s: %w", n, err)
			}
			done = append(done, n+" "+shipSHA(sha))
		}
		return "delivery of " + strings.Join(done, ", ") + " queued", nil
	}))
	return nil
}

// loadShips reads every ship record under data's state/ship, by repo.
func loadShips(data string) (map[string]ship.Record, error) {
	ents, err := os.ReadDir(ship.Dir(data))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := map[string]ship.Record{}
	var errs []error
	for _, ent := range ents {
		repo, ok := strings.CutSuffix(ent.Name(), ".json")
		if !ok || ent.IsDir() {
			continue
		}
		r, err := ship.Load(data, repo)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		out[repo] = r
	}
	return out, errors.Join(errs...)
}
