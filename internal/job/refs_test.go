package job_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/job"
)

func TestParseRefs(t *testing.T) {
	f := parseSpec(t, 3, "status: draft\nrefs: [\"LIN-1\", \"https://x.example/9\"]\ncloses: [\"LIN-2\"]\n")
	if !slices.Equal(f.Refs, []string{"LIN-1", "https://x.example/9"}) || !slices.Equal(f.Closes, []string{"LIN-2"}) {
		t.Fatalf("refs %v closes %v", f.Refs, f.Closes)
	}
	want := []job.Ref{{Field: job.FieldCloses, Ref: "LIN-2"}, {Field: job.FieldRefs, Ref: "LIN-1"}, {Field: job.FieldRefs, Ref: "https://x.example/9"}}
	if got := f.TrackerRefs(); !slices.Equal(got, want) {
		t.Fatalf("TrackerRefs = %v", got)
	}
}

func TestRefURL(t *testing.T) {
	const tmpl = "https://linear.app/acme/issue/{key}"
	for _, tt := range []struct{ ref, tmpl, want string }{
		{"LIN-1", tmpl, "https://linear.app/acme/issue/LIN-1"},
		{"https://x.example/2", tmpl, "https://x.example/2"},
		{"http://x.example/2", "", "http://x.example/2"},
		{"LIN-1", "", ""},
		{"ftp://x.example/2", "", ""},
	} {
		if got := job.RefURL(tt.ref, tt.tmpl); got != tt.want {
			t.Errorf("RefURL(%q, %q) = %q, want %q", tt.ref, tt.tmpl, got, tt.want)
		}
	}
}

func TestCheckRefs(t *testing.T) {
	const key = `[A-Z][A-Z0-9]+-\d+`
	for _, tt := range []struct {
		name, fm, key string
		want          []string
	}{
		{"valid", "refs: [\"LIN-1\"]\ncloses: [\"https://x.example/2\"]\n", key, nil},
		{"none", "", "", nil},
		{"urls without tracker", "refs: [\"https://x.example/1\"]\n", "", nil},
		{"key without tracker", "closes: [\"LIN-1\"]\n", "", []string{`closes entry "LIN-1"`, "no [tracker]"}},
		{"key not matching", "refs: [\"lin-1\"]\n", key, []string{`refs entry "lin-1"`, "neither"}},
		{"partial match", "refs: [\"xLIN-1\"]\n", key, []string{`refs entry "xLIN-1"`}},
		{"non-http url", "closes: [\"ftp://x.example/1\"]\n", key, []string{`closes entry "ftp://x.example/1"`}},
		{"duplicate", "refs: [\"LIN-1\"]\ncloses: [\"LIN-1\"]\n", key, []string{`"LIN-1" twice (in closes and refs)`}},
		{"bad pattern", "refs: [\"LIN-1\"]\n", "(", []string{"tracker key"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := job.CheckRefs(parseSpec(t, 4, "status: draft\n"+tt.fm), tt.key)
			if tt.want == nil {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil {
				t.Fatal("no error")
			}
			for _, w := range tt.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("err = %v, want %q", err, w)
				}
			}
		})
	}
}
