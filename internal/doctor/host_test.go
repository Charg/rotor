package doctor_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/doctor"
)

// gheView is gh repo view's answer for a repository on a GitHub Enterprise Server.
const gheView = `{"url":"https://ghe.example.com/acme/widget"}`

// A stale github.com login beside a working GHE one must not fail doctor: what matters is that gh
// can work on this repository, and the check names its host.
func TestDoctorGHEnterprise(t *testing.T) {
	rs := run(t, setup{remote: true, toml: `merge_policy = "auto"`, gh: fakeGH{
		"auth status":          {err: errors.New("gh auth status: github.com: token invalid")},
		"repo view --json url": {out: gheView},
		"api --hostname ghe.example.com repos/{owner}/{repo}/rules/branches/main": {out: rulesWithChecks},
	}})
	if l := level(t, rs, "gh"); l != doctor.Pass {
		t.Errorf("gh check %s, want ok", l)
	}
	i := slices.IndexFunc(rs, func(r doctor.Result) bool { return r.Name == "gh" })
	if !strings.Contains(rs[i].Detail, "ghe.example.com") {
		t.Errorf("gh check detail %q, want it to name ghe.example.com", rs[i].Detail)
	}
	if l := level(t, rs, "merge policy"); l != doctor.Pass {
		t.Errorf("merge policy %s, want ok", l)
	}
}

// gh api goes to github.com unless told the host, so the rules call must carry the repo's.
func TestAutoMergeSafeUsesRepoHost(t *testing.T) {
	gh := fakeGH{
		"repo view --json url": {out: gheView},
		"api --hostname ghe.example.com repos/{owner}/{repo}/rules/branches/main": {out: rulesWithChecks},
	}
	checks, err := doctor.AutoMergeSafe(t.Context(), gh, t.TempDir(), "main")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"lint", "test"}; !slices.Equal(checks, want) {
		t.Errorf("checks %v, want %v", checks, want)
	}
}
