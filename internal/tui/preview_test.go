package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/ship/preview"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

func previewConfig() config.Config {
	c := config.Default("/repo")
	c.Preview = config.Preview{Build: []string{"just apk-preview"}, Deliver: []string{"adb install"}, Timeout: time.Minute}
	return c
}

// previewBoard is an action board whose job 00001 is in status, selected.
func previewBoard(t *testing.T, cfg config.Config, status ticket.Status) *actionBoard {
	t.Helper()
	b := newActionBoard(t, Options{Config: cfg})
	testutil.WriteFile(t, b.root, "jobs/rotor-00001/spec.md", "---\nstatus: "+string(status)+"\n---\n# The feature\n")
	b.reload(t)
	b.pickJob(t, 1)
	return b
}

func (b *actionBoard) previewRecord(t *testing.T, r preview.Record) {
	t.Helper()
	if _, err := preview.Update(b.root, ticket.JobID(1), func(rec *preview.Record) error { *rec = r; return nil }); err != nil {
		t.Fatal(err)
	}
	b.reload(t)
}

// A merging job's card shows its preview's state from its record.
func TestPreviewBadge(t *testing.T) {
	b := previewBoard(t, previewConfig(), ticket.Merging)
	if s := b.screen(); strings.Contains(s, "preview ✓") || strings.Contains(s, "preview building") {
		t.Errorf("badge before any build:\n%s", s)
	}
	retry := time.Date(2026, 1, 2, 14, 5, 0, 0, time.Local)
	for _, tc := range []struct {
		rec  preview.Record
		want string
	}{
		{preview.Record{Attempt: &preview.Attempt{SHA: "h", Outcome: preview.Building}}, "preview building"},
		{preview.Record{Attempt: &preview.Attempt{SHA: "h", Outcome: preview.Built}, Built: "h"}, "preview ✓"},
		{preview.Record{Attempt: &preview.Attempt{SHA: "h", Outcome: preview.Failed}}, "preview failed"},
		{preview.Record{Attempt: &preview.Attempt{SHA: "h", Outcome: preview.Built}, Built: "h", Delivery: &preview.Delivery{SHA: "h"}}, "preview delivering"},
		{preview.Record{Attempt: &preview.Attempt{SHA: "h", Outcome: preview.Built}, Built: "h",
			Delivery: &preview.Delivery{SHA: "h", Attempts: 2, Next: retry}}, "preview delivering (retry 14:05)"},
		{preview.Record{Attempt: &preview.Attempt{SHA: "h", Outcome: preview.Skipped}}, "preview skipped"},
	} {
		b.previewRecord(t, tc.rec)
		if s := b.screen(); !strings.Contains(s, tc.want) {
			t.Errorf("board lacks %q:\n%s", tc.want, s)
		}
	}
}

// Without [preview], or off merging, a card shows no badge and V says why.
func TestPreviewBadgeOff(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cfg    config.Config
		status ticket.Status
		notice string
	}{
		{"previews off", config.Default("/repo"), ticket.Merging, "V: previews are off for repo"},
		{"not merging", previewConfig(), ticket.Failed, "V: job 00001 is failed: a preview is built only while the job is merging"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := previewBoard(t, tc.cfg, tc.status)
			b.previewRecord(t, preview.Record{Attempt: &preview.Attempt{SHA: "h", Outcome: preview.Built}, Built: "h"})
			if s := b.screen(); strings.Contains(s, "preview ✓") {
				t.Errorf("badge shown:\n%s", s)
			}
			if hasHint(b.actionHints(), "V rebuild preview") {
				t.Errorf("hints %v", b.actionHints())
			}
			b.keys(t, "V")
			b.wantNotice(t, tc.notice, true)
		})
	}
}

// V and U write the same request to the job's preview record as rotor preview and rotor
// preview deliver (preview.RequestBuild, preview.Redeliver), and help lists them.
func TestPreviewKeys(t *testing.T) {
	b := previewBoard(t, previewConfig(), ticket.Merging)
	for _, h := range []string{"V rebuild preview", "U redeliver preview"} {
		if !hasHint(b.helpHints(), h) || !hasHint(b.actionHints(), h) {
			t.Errorf("help or footer lacks %q: %v, %v", h, b.helpHints(), b.actionHints())
		}
	}
	sha := strings.Repeat("a", 40)
	b.previewRecord(t, preview.Record{Built: sha, Delivery: &preview.Delivery{SHA: sha, Attempts: 3, Error: "offline"}})

	b.keys(t, "V", "y")
	b.wantNotice(t, "job 00001: preview rebuild queued", false)
	cli := previewConfig()
	cli.Data = t.TempDir()
	testutil.WriteFile(t, cli.Data, "jobs/rotor-00001/spec.md", "---\nstatus: merging\n---\n# The feature\n")
	if err := preview.RequestBuild(cli, 1, now); err != nil {
		t.Fatal(err)
	}
	got, _ := preview.Load(b.root, ticket.JobID(1))
	want, _ := preview.Load(cli.Data, ticket.JobID(1))
	if got.Request == nil || *got.Request != *want.Request {
		t.Errorf("request %+v, want %+v", got.Request, want.Request)
	}

	b.keys(t, "U", "y")
	b.wantNotice(t, "job 00001: delivery of the preview of aaaaaaa queued", false)
	if got, _ := preview.Load(b.root, ticket.JobID(1)); got.Delivery == nil || *got.Delivery != (preview.Delivery{SHA: sha}) {
		t.Errorf("delivery %+v, want the build's, fresh", got.Delivery)
	}
}

func TestPreviewKeysReadOnly(t *testing.T) {
	b := newActionBoard(t, Options{Config: previewConfig(), ReadOnly: true})
	testutil.WriteFile(t, b.root, "jobs/rotor-00001/spec.md", "---\nstatus: merging\n---\n# The feature\n")
	b.reload(t)
	b.pickJob(t, 1)
	b.keys(t, "V")
	b.wantNotice(t, "V: read-only board", true)
	if preview.Exists(b.root, ticket.JobID(1)) {
		t.Error("a read-only board wrote the record")
	}
}
