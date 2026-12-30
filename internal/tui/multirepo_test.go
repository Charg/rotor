package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/config"
)

// multiRepo makes m's project two repos, api (the primary) and web, whose max_attempts is 5 and
// which has one reviewer fewer.
func multiRepo(t *testing.T, m *Model) {
	t.Helper()
	api := m.opts.Config
	web := api
	web.Root, web.MaxAttempts = t.TempDir(), 5
	web.ReviewerConfigs = append(web.ReviewerConfigs, config.ReviewerConfig{Name: "performance", Enabled: new(false)})
	p := config.NewProject(api, config.Repo{Name: "api", Config: api}, config.Repo{Name: "web", Config: web})
	m.opts.Config = p.Repos[0].Config
}

// In a project of several repos a card leads its second line with the job's repo, a job with no
// repo field being the primary's, and the facts and limits are the job's repo's.
func TestGoldenMultiRepoCards(t *testing.T) {
	m, _ := mixed(t)
	multiRepo(t, m)
	m.files.Jobs[3].Repo = "web"
	m.files.Jobs[3].Attempts = 2
	var b strings.Builder
	for _, serial := range []int{1, 3} {
		for _, l := range m.jobCard(m.files.Jobs[serial], 48) {
			b.WriteString(l + "\n")
		}
		b.WriteString("\n")
	}
	golden(t, "multirepo_cards", b.String())
	plain := ansi.Strip(b.String())
	for _, w := range []string{" api · ", " web · "} {
		if !strings.Contains(plain, w) {
			t.Errorf("cards lack %q:\n%s", w, plain)
		}
	}
	facts := ansi.Strip(strings.Join(m.jobFacts(m.files.Jobs[3]), "\n"))
	if !strings.Contains(facts, "try 2/5") || !strings.Contains(facts, "repo web") {
		t.Errorf("web job's facts:\n%s", facts)
	}
	if got, want := len(m.state().ReviewerNames(m.files.Jobs[3])), len(m.state().ReviewerNames(m.files.Jobs[1]))-1; got != want {
		t.Errorf("web job has %d reviewers, want %d", got, want)
	}
}

// A single-repo project's cards don't name a repo.
func TestCardsSingleRepoNoRepo(t *testing.T) {
	m, _ := mixed(t)
	if r := m.jobRepo(m.files.Jobs[1]); r != "" {
		t.Fatalf("jobRepo = %q in a single-repo project", r)
	}
}
