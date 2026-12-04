package grade_test

import (
	"errors"
	"io/fs"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

func TestParseVerdict(t *testing.T) {
	for _, tc := range []struct {
		name, json, err string
	}{
		{name: "satisfied", json: `{"verdict":"satisfied","criteria":[{"text":"a","met":true,"evidence":"e"}]}`},
		{name: "needs revision", json: `{"verdict":"needs_revision","criteria":[{"text":"a","met":false}],"feedback":"fix a"}`},
		{name: "failed", json: `{"verdict":"failed","criteria":[{"text":"a","met":false}],"feedback":"wrong approach"}`},
		{name: "extra fields are fine", json: `{"verdict":"satisfied","criteria":[{"text":"a","met":true}],"notes":"x"}`},
		{name: "not json", json: `verdict: satisfied`, err: "not JSON"},
		{name: "trailing data", json: `{"verdict":"satisfied","criteria":[{"text":"a","met":true}]} {}`, err: "not JSON"},
		{name: "unknown verdict", json: `{"verdict":"great","criteria":[{"text":"a","met":true}]}`, err: `verdict "great"`},
		{name: "no criteria", json: `{"verdict":"satisfied","criteria":[]}`, err: "no criteria"},
		{name: "criterion without text", json: `{"verdict":"satisfied","criteria":[{"met":true}]}`, err: "criterion 1 has no text"},
		{name: "satisfied with unmet", json: `{"verdict":"satisfied","criteria":[{"text":"a","met":false}]}`, err: "unmet"},
		{name: "satisfied with an unmet advisory", json: `{"verdict":"satisfied","criteria":[{"text":"a","met":true},{"text":"b","met":false,"advisory":true}]}`},
		{name: "revision without feedback", json: `{"verdict":"needs_revision","criteria":[{"text":"a","met":false}]}`, err: "no feedback"},
		{name: "failed without feedback", json: `{"verdict":"failed","criteria":[{"text":"a","met":false}]}`, err: "no feedback"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := grade.ParseVerdict([]byte(tc.json))
			switch {
			case tc.err == "" && err != nil:
				t.Fatalf("err = %v", err)
			case tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)):
				t.Fatalf("err = %v, want %q", err, tc.err)
			}
		})
	}
}

func TestReadVerdict(t *testing.T) {
	root := t.TempDir()
	id := ticket.ID{Feature: 1, Number: 9}
	if _, err := grade.ReadVerdict(root, id); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing: err = %v", err)
	}
	path := testutil.WriteFile(t, root, ".rotor/verdicts/00001-09.json",
		`{"verdict":"satisfied","criteria":[{"text":"a","met":true,"evidence":"tested"}]}`)
	if path != grade.VerdictPath(root, id) {
		t.Errorf("VerdictPath = %s, want %s", grade.VerdictPath(root, id), path)
	}
	v, err := grade.ReadVerdict(root, id)
	if err != nil || v.Verdict != grade.Satisfied || v.Criteria[0].Evidence != "tested" {
		t.Fatalf("verdict = %+v, %v", v, err)
	}
	testutil.WriteFile(t, root, ".rotor/verdicts/00001-09.json", `{}`)
	if _, err := grade.ReadVerdict(root, id); err == nil || !strings.Contains(err.Error(), "00001-09.json") {
		t.Errorf("invalid: err = %v", err)
	}
}
