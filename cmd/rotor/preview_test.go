package main

import (
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/ship/preview"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// previewRepo is a git repo with [preview] on, its data directory, and job 00007 in status.
func previewRepo(t *testing.T, toml string, status ticket.Status) (repo, data string) {
	t.Helper()
	repo = testutil.GitRepo(t)
	if toml != "" {
		testutil.WriteFile(t, repo, config.FileName, toml)
	}
	data = dataDir(t, repo)
	testutil.WriteFile(t, data, "jobs/x-00007/spec.md", "---\nstatus: "+string(status)+"\n---\n# X\n")
	return repo, data
}

const previewTOML = "[preview]\nbuild = ['make apk']\ndeliver = ['adb install app.apk']\n"

// rotor preview queues a rebuild of a merging job's preview, and rotor preview deliver a
// redelivery of its build, both in the job's preview record.
func TestPreviewRequests(t *testing.T) {
	repo, data := previewRepo(t, previewTOML, ticket.Merging)
	id := ticket.JobID(7)
	out, _, err := run(t, "-C", repo, "preview", "7")
	if err != nil || !strings.Contains(out, "job 00007: preview rebuild queued") {
		t.Fatalf("rotor preview: %q, %v", out, err)
	}
	if rec, _ := preview.Load(data, id); rec.Request == nil || rec.Request.At.IsZero() {
		t.Fatalf("record after rotor preview = %+v", rec)
	}
	if _, _, err := run(t, "-C", repo, "preview", "deliver", "00007"); err == nil || !strings.Contains(err.Error(), "no preview build to deliver") {
		t.Fatalf("deliver with no build: %v", err)
	}
	sha := "abc1234def5678abc1234def5678abc1234def56"
	if _, err := preview.Update(data, id, func(r *preview.Record) error {
		r.Built = sha
		r.Delivery = &preview.Delivery{SHA: sha, Attempts: 4}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	out, _, err = run(t, "-C", repo, "preview", "deliver", "00007")
	if err != nil || !strings.Contains(out, "job 00007: delivery of the preview of abc1234def56 queued") {
		t.Fatalf("rotor preview deliver: %q, %v", out, err)
	}
	if rec, _ := preview.Load(data, id); rec.Delivery == nil || rec.Delivery.SHA != sha || rec.Delivery.Attempts != 0 {
		t.Fatalf("record after rotor preview deliver = %+v", rec)
	}
}

func TestPreviewRefused(t *testing.T) {
	for _, tc := range []struct {
		name, toml string
		status     ticket.Status
		args       []string
		want       string
	}{
		{"previews off", "", ticket.Merging, []string{"preview", "7"}, "previews are off: add a [preview] section"},
		{"previews off, deliver", "", ticket.Merging, []string{"preview", "deliver", "7"}, "previews are off"},
		{"not merging", previewTOML, ticket.InProgress, []string{"preview", "7"}, "job 00007 is in-progress: a preview is built only while the job is merging"},
		{"not merging, deliver", previewTOML, ticket.Done, []string{"preview", "deliver", "7"}, "job 00007 is done"},
		{"no deliver commands", "[preview]\nbuild = ['make apk']\n", ticket.Merging, []string{"preview", "deliver", "7"}, "[preview] has no deliver commands"},
		{"not a job", previewTOML, ticket.Merging, []string{"preview", "7/01"}, "invalid job serial"},
		{"no such job", previewTOML, ticket.Merging, []string{"preview", "9"}, "00009"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, data := previewRepo(t, tc.toml, tc.status)
			_, _, err := run(t, append([]string{"-C", repo}, tc.args...)...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("rotor %s: %v, want %q", strings.Join(tc.args, " "), err, tc.want)
			}
			if preview.Exists(data, ticket.JobID(7)) {
				t.Error("a refused request wrote the record")
			}
		})
	}
}

// Preview requests are a person's, like rotor ship.
func TestPreviewPersonOnly(t *testing.T) {
	repo, _ := previewRepo(t, previewTOML, ticket.Merging)
	t.Setenv("ROTOR_JOB", "00003")
	if _, _, err := run(t, "-C", repo, "preview", "7"); err == nil {
		t.Fatal("a job's worker asked for a preview")
	}
}
