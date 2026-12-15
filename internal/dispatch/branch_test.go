package dispatch_test

import (
	"testing"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/testutil"
)

// TestJobPlanBranch: the branch names the job's tracker key (first closes key, else first refs
// key), never a URL or an unsafe key, and a branch recorded on the spec always wins.
func TestJobPlanBranch(t *testing.T) {
	for _, tt := range []struct{ name, fm, want string }{
		{"no refs", "", "rotor/00068-oauth"},
		{"closes key", "refs: [\"LIN-9\"]\ncloses: [\"https://x.example/1\", \"LIN-123\"]\n", "rotor/00068-LIN-123-oauth"},
		{"only refs key", "refs: [\"https://x.example/1\", \"PROJ-42\"]\n", "rotor/00068-PROJ-42-oauth"},
		{"only urls", "refs: [\"https://x.example/1\"]\ncloses: [\"https://x.example/2\"]\n", "rotor/00068-oauth"},
		{"unsafe key", "closes: [\"LIN..1\"]\n", "rotor/00068-oauth"},
		{"leading dash", "closes: [\"-LIN-1\"]\n", "rotor/00068-oauth"},
		{"lock suffix", "refs: [\"X-1.lock\"]\n", "rotor/00068-oauth"},
		{"space", "refs: [\"LIN 1\"]\n", "rotor/00068-oauth"},
		{"recorded branch", "closes: [\"LIN-123\"]\nbranch: rotor/00068-oauth\n", "rotor/00068-oauth"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f, err := job.Parse(68, "oauth", "/d", "/d/spec.md", []byte("---\nstatus: ready\n"+tt.fm+"---\n# T\n"), nil)
			if err != nil {
				t.Fatal(err)
			}
			testutil.DataHome(t)
			cfg := config.Default(t.TempDir())
			cfg.Data = t.TempDir()
			if got := dispatch.JobPlanFor(cfg, f).Branch; got != tt.want {
				t.Errorf("branch = %q, want %q", got, tt.want)
			}
		})
	}
}
