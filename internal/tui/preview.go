package tui

import (
	"context"
	"errors"
	"fmt"

	tea "charm.land/bubbletea/v2"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/ship/preview"
	"github.com/Charg/rotor/internal/ticket"
)

// A merging job's card, in a repo with [preview] on, ends its state with the job's preview
// (previewBadge, from Files.Previews): "preview building", "preview ✓", "preview failed",
// "preview skipped" or "preview delivering" with "(retry 14:05)" after a failed try; nothing
// before its first build. V rebuilds the selected merging job's preview and U delivers its build
// again, after a confirmation: preview.RequestBuild and preview.Redeliver, as rotor preview and
// rotor preview deliver do.

// previewRepo is the config of f's repo, with the board's data directory, and whether it has
// [preview] on.
func (m *Model) previewRepo(f *job.Job) (config.Config, bool) {
	cfg := m.opts.Config
	cfg.Data = m.opts.Data
	rc, err := cfg.ForRepo(f.Repo)
	if err != nil {
		return config.Config{}, false
	}
	rc.Data = m.opts.Data
	return rc, rc.Preview.Enabled()
}

// previewOn reports whether f is a merging job of a repo with [preview] on.
func (m *Model) previewOn(f *job.Job) bool {
	_, on := m.previewRepo(f)
	return on && f.Status == ticket.Merging
}

// previewText is a job's preview state on the board, styled; "" before anything happened.
func previewText(r preview.Record) string {
	a, d := r.Attempt, r.Delivery
	switch {
	case r.Building():
		return stWarn.Render("preview building")
	case a != nil && a.Outcome == preview.Failed:
		return stErrText.Render("preview failed")
	case d != nil && d.Attempts > 0 && !r.Delivering():
		return stWarn.Render(fmt.Sprintf("preview delivering (retry %s)", d.Next.Local().Format("15:04")))
	case d != nil:
		return stWarn.Render("preview delivering")
	case a != nil && a.Outcome == preview.Skipped:
		return stDim.Render("preview skipped")
	case r.Built != "":
		return stOK.Render("preview ✓")
	}
	return ""
}

// previewBadge is the badge a merging job's card shows after its state; "" for any other card,
// and without [preview].
func (m *Model) previewBadge(f *job.Job) string {
	if !m.previewOn(f) {
		return ""
	}
	return previewText(m.files.Previews[ticket.JobID(f.Serial)])
}

// previewKey handles V (rebuild the preview) and U (deliver its build again) on job f's card,
// after a confirmation.
func (m *Model) previewKey(key string, f *job.Job) tea.Cmd {
	rc, on := m.previewRepo(f)
	switch {
	case !on:
		m.fail(fmt.Errorf("%s: previews are off for repo %s: add a [preview] section to its %s", key, rc.Repo, config.FileName))
		return nil
	case f.Status != ticket.Merging:
		m.fail(fmt.Errorf("%s: job %s is %s: a preview is built only while the job is %s", key, f.ID(), f.Status, ticket.Merging))
		return nil
	}
	cfg, serial, now := m.opts.Config, f.Serial, m.opts.Now()
	cfg.Data = m.opts.Data
	if key == "V" {
		m.ask(fmt.Sprintf("rebuild job %s's preview now?", f.ID()), m.run("preview", func(context.Context) (string, error) {
			if err := preview.RequestBuild(cfg, serial, now); err != nil {
				return "", err
			}
			return "job " + f.ID() + ": preview rebuild queued", nil
		}))
		return nil
	}
	m.ask(fmt.Sprintf("deliver job %s's preview again?", f.ID()), m.run("deliver preview", func(context.Context) (string, error) {
		sha, err := preview.Redeliver(cfg, serial)
		if err != nil {
			return "", err
		}
		return "job " + f.ID() + ": delivery of the preview of " + shipSHA(sha) + " queued", nil
	}))
	return nil
}

// loadPreviews reads every job's preview record under data, by job (preview.LoadAll).
func loadPreviews(data string) (map[ticket.ID]preview.Record, error) {
	recs, bad, err := preview.LoadAll(data)
	if err != nil {
		return nil, err
	}
	var errs []error
	for _, err := range bad {
		errs = append(errs, err)
	}
	return recs, errors.Join(errs...)
}
