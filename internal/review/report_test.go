package review_test

import (
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/review"
	"github.com/Charg/rotor/internal/testutil"
)

func TestParseFindings(t *testing.T) {
	valid := `{"reviewer": "security", "findings": [
		{"severity": "blocking", "title": "Path escapes the root", "file": "x.go", "line": 4, "evidence": "TestEscape fails"},
		{"severity": "advisory", "title": "Name it better"},
		{"severity": "pre-existing", "title": "Old leak", "file": "y.go"}]}`
	fs, err := review.ParseFindings([]byte(valid), true)
	if err != nil {
		t.Fatal(err)
	}
	if len(fs.Findings) != 3 || fs.Findings[0].Where() != "x.go:4" || fs.Findings[2].Where() != "y.go" || fs.Findings[1].Where() != "" {
		t.Errorf("findings = %+v", fs.Findings)
	}
	if _, err := review.ParseFindings([]byte(`{"findings": []}`), false); err != nil {
		t.Errorf("no findings: %v", err)
	}

	for name, tc := range map[string]struct {
		data     string
		blocking bool
		want     string
	}{
		"not JSON":         {`{"findings": [`, true, "not JSON"},
		"two objects":      {`{"findings": []} {}`, true, "data after the object"},
		"no list":          {`{"reviewer": "x"}`, true, `no "findings" list`},
		"unknown severity": {`{"findings": [{"severity": "critical", "title": "x"}]}`, true, `severity "critical" is not blocking, advisory or pre-existing`},
		"rejected":         {`{"findings": [{"severity": "rejected", "title": "x"}]}`, true, `severity "rejected"`},
		"no title":         {`{"findings": [{"severity": "advisory"}]}`, true, "finding 1 has no title"},
		"capped reviewer":  {`{"findings": [{"severity": "blocking", "title": "Slow", "evidence": "bench"}]}`, false, `finding 1 ("Slow") is blocking, but this reviewer is capped at advisory`},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := review.ParseFindings([]byte(tc.data), tc.blocking)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestParseReport(t *testing.T) {
	blocking := map[string]bool{"correctness": true, "performance": false}
	valid := `{"verdict": "changes_requested", "findings": [
		{"id": "F1", "reviewer": "correctness", "severity": "blocking", "title": "Off by one", "file": "a.go", "line": 9, "evidence": "TestEdge fails"},
		{"id": "F2", "reviewer": "performance", "severity": "advisory", "title": "Quadratic"},
		{"id": "F3", "reviewer": "correctness", "severity": "rejected", "title": "Style", "reason": "taste"},
		{"id": "F4", "reviewer": "correctness", "severity": "pre-existing", "title": "Old", "concern": "00001/07"}]}`
	r, err := review.ParseReport([]byte(valid), blocking)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.With(review.Blocking)) != 1 || len(r.With(review.Advisory, review.PreExisting)) != 2 {
		t.Errorf("report = %+v", r)
	}
	if _, err := review.ParseReport([]byte(`{"verdict": "approved", "findings": []}`), blocking); err != nil {
		t.Errorf("approved with none: %v", err)
	}

	for name, tc := range map[string]struct{ data, want string }{
		"not JSON":         {`[]`, "not JSON"},
		"unknown verdict":  {`{"verdict": "lgtm"}`, `verdict "lgtm" is not approved or changes_requested`},
		"unknown severity": {`{"verdict": "approved", "findings": [{"id": "F1", "severity": "nit", "title": "x"}]}`, `finding F1: severity "nit"`},
		"no id":            {`{"verdict": "approved", "findings": [{"severity": "advisory", "title": "x"}]}`, "finding 1 has no id"},
		"duplicate id":     {`{"verdict": "approved", "findings": [{"id": "F1", "severity": "advisory", "title": "x"}, {"id": "F1", "severity": "advisory", "title": "y"}]}`, "finding F1: id used twice"},
		"no title":         {`{"verdict": "approved", "findings": [{"id": "F1", "severity": "advisory"}]}`, "finding F1 has no title"},
		"blocking, no evidence": {
			`{"verdict": "changes_requested", "findings": [{"id": "F1", "reviewer": "correctness", "severity": "blocking", "title": "x"}]}`,
			"finding F1 is blocking with no evidence",
		},
		"blocking from a capped reviewer": {
			`{"verdict": "changes_requested", "findings": [{"id": "F1", "reviewer": "performance", "severity": "blocking", "title": "x", "evidence": "y"}]}`,
			"finding F1 is blocking, but reviewer performance is capped at advisory",
		},
		"changes requested, none blocking": {
			`{"verdict": "changes_requested", "findings": [{"id": "F1", "severity": "advisory", "title": "x"}]}`,
			"changes_requested with no blocking finding",
		},
		"approved with a blocking finding": {
			`{"verdict": "approved", "findings": [{"id": "F1", "reviewer": "correctness", "severity": "blocking", "title": "x", "evidence": "y"}]}`,
			"approved with a blocking finding",
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := review.ParseReport([]byte(tc.data), blocking)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestReadAndProblem(t *testing.T) {
	dir := t.TempDir()
	_, err := review.ReadFindings(filepath.Join(dir, "none.json"), true)
	if !errors.Is(err, fs.ErrNotExist) || review.Problem("findings", err) != "no findings written" {
		t.Errorf("missing: %v, %q", err, review.Problem("findings", err))
	}
	testutil.WriteFile(t, dir, "bad.json", `{"verdict": "maybe"}`)
	_, err = review.ReadReport(filepath.Join(dir, "bad.json"), nil)
	if p := review.Problem("report", err); !strings.HasPrefix(p, "invalid report: ") || !strings.Contains(p, `verdict "maybe"`) {
		t.Errorf("problem = %q", p)
	}
	if _, ok, err := review.LoadReport(dir, 3); ok || err != nil {
		t.Errorf("LoadReport with none = %v, %v", ok, err)
	}
}
