// Package tui is rotor's board: a Bubble Tea view of a project's jobs, grouped by what a person has
// to do with them (or, behind v, placed by status), with their tickets as a checklist and the live
// state of their agents.
//
// The Model is pure state: everything it learns arrives as a message, so tests drive it with Update
// and render View without a terminal. What feeds it lives outside, as Loops that Run starts next to
// the program and that post messages with send:
//
//   - FilesMsg: the ticket files, event log and verdicts, reloaded whole (WatchFiles).
//   - CoreMsg: one event from the core subscription (WatchCore).
//   - NoticeMsg: a one-line status for the status bar, from any loop.
//   - ReconcileMsg: a reconcile pass, from the reconciler's Loop (Reconcile) when this board holds
//     the lock.
//
// Action keys (actions.go) run the same internal/action functions as the `rotor job` and `rotor
// ticket` commands; the ones that change a job or ticket are refused on a ReadOnly board. The ship
// keys (ship.go: S rebuild, L redeliver, for every repo with [ship] on) run ship.RequestBuild and
// ship.Redeliver, as `rotor ship` and `rotor ship deliver` do, and are refused there too. The
// preview keys (preview.go: V rebuild, U redeliver, on a merging job of a repo with [preview] on)
// run preview.RequestBuild and preview.Redeliver, as `rotor preview` and `rotor preview deliver`
// do; a merging card ends its state with the job's preview badge (previewBadge, Files.Previews).
//
// The board names a job's repo on its card and takes per-job limits (max_attempts,
// max_review_rounds, reviewers) from the job's repo ((*Model).repoConfig).
//
// The board's global state (drafts, the inbox badge, the core, the reconciler, notices, rotor's
// version) lives in the header and the status bar (header.go), never in the detail pane or between
// it and the footer. The header has the project, drafts, goals and each shipped repo's
// state (shipParts, from Files.Ships) on the left and the core, the inbox badge and the terminal
// count on the right; it drops its lower-priority parts (headPart.drop)
// rather than cut a word. The version sits muted at the status bar's far right, dropped first when
// room runs out. Render puts a blank line after the header block (header, banners, filter) on
// boards of minGapHeight lines or more; it is part of top, so every view's y origin (len(top))
// already counts it.
//
// The default view is the attention list (attention, sections from sections()); v switches to the
// kanban (m.kanban), with its b draft toggle. A job is under Needs you exactly when jobCallout
// returns a callout, whatever its status: change what needs a person there, never in the list. The
// rest go by status (Running, Queued, Drafts, Done). Each section carries a ┃ rail along its rows
// coloured by its meaning (group.rail, set in sections(): stRailWarn, stRailInfo, stRailMuted from
// applyTheme), so a new section picks a rail there. The rails show only when the pane sits beside
// the list (at NarrowWidth and wider), not in the narrow layout or on the kanban. Beside the detail
// pane a │ divider in stBorder separates the list from it (paneGap).
//
// The footer lists only the selected job's action keys (actionHints) and navHints. Every board key
// is listed in the ? overlay's groups (helpGroups, help.go): a new key goes there, and a new card
// action also in jobHints.
//
// The Goals view (goals.go, g g; a click on the header's goals part or a goal callout) is a mode
// like the inbox view: goal cards in the list column (Needs you, Goals, Closed), the selected
// goal's detail pane beside or under them, its cursor goalSel (a slug) while m.sel holds no job,
// and the board's selection kept in boardSel. What the board knows of a goal is Files.Goals
// (GoalInfo: goal.md, live spend read through the file watcher's cost.SpendCache, the measure
// history and the director's records under state/director/, which the watcher also watches). A
// goal is under Needs you, in the Goals view and at the top of the attention list's Needs you
// (as a card that opens the Goals view), exactly when goalCallout returns a callout: change what
// needs a person there. The header's goals part ("2 goals · $212/$450") drops before the inbox.
// The pane ends with the goal's tick timeline (ticks.go: the uncollected record, then the
// collected ticks' logs, newest first); [ and ] select a tick (tickSel) and tab (tickOpen)
// expands it under the timeline. The view's action keys (goal_keys.go) are goalHints, offered by
// the goal's status and selected tick, each through the internal/action function its `rotor goal`
// command calls: n note, p pause/resume, a accept, r reopen and b budget (n, r and b open the goal
// forms, modeGoalNote, modeGoalReopen, modeGoalBudget, in the answer form's text area; a read-only
// board refuses these five), l the selected tick's transcript in $PAGER (Options.Page in tests),
// c a fork of its session (action.ForkTick), s a running tick's screen (selectedWorker is that
// tick's terminal while the view is open), J the job list filtered to the goal (goalFilter, its own
// line under the header, esc clears it). Job cards carry a muted goal tag outside that filter.
//
// The detail pane (detail.go) leads with what needs a person. Anything a job waits on a person for
// (a question, a failure, a PR to review or merge, a worker to reap) is a case of jobCallout, whose
// keys are a subset of actionHints; facts only needed when digging (PR refs and checks, every
// ticket, every event) go in the expanded pane (m.expanded, tab). A card's second line has one
// state (cardState, a glyph and a short phrase). On the attention list at NarrowWidth and wider the
// pane sits right of the list (listWidth), full height, with the worker's screen (s) under its
// body; narrower, and on the kanban, it sits under the board. A detail line of plain text wraps to
// the pane with a hanging indent (wrapHanging) so none of it is cut; a line with hits keeps its
// layout. The job view's content wraps to its viewport (TestJobViewWrapsWide). detail takes the pane's x origin, so
// its hits land where it is drawn. The expanded pane names a live shaping session
// ((*Model).jobShaper); B (brainstorm, offered when action.Shapeable is nil) runs action.ShapeJob
// with the job's repo config, refuses a second B on a job while one is still opening
// (Model.shaping, cleared by shapedMsg), attaches as f does when headless, and works on a read-only
// board (mutates).
//
// Text in the right-hand pane (the job view's viewport, the detail pane's body) is selectable with
// the mouse still captured (select.go): Render records each text region it draws (addRegion) and
// the selection is held in that region's content coordinates, so it survives re-renders and
// scrolling. A press on a region's own hit (hitViewport, hitDetail) starts a selection; a press on
// anything drawn over it (a ticket, a ref) is a click as before. A new text region in the right-hand
// pane records itself with addRegion and draws through highlight. Releasing a drag copies the
// selection, and y in the job view the open entry's markdown, through copyText (clipboard.go):
// OSC 52 (tea.SetClipboard) and Options.Clipboard, the local clipboard (SystemClipboard), which
// tests replace with a fake. Every copy goes through copyText, which also sets the notice.
//
// Code review on the board (review.go) reads Files.Reviews (the last report, and the reviewers'
// records while in review, loaded through internal/review). A job in review's card state is
// "reviewing <finished>/<total>" (a failed or skipped reviewer counts as finished; the total is
// cfg.Reviewers()), then "judging"; back in progress after a send-back it is "changes requested
// (round <n>/<max>)" (review.SentBack of max_review_rounds). A job failed at review
// (job.FailedFrom) is the jobCallout case with W waive, R retry and e report; a reviewer that
// failed in a round is never a callout, only a line in the expanded pane, which lists each
// reviewer's status and the report's findings by severity (rejected ones counted). W opens the
// waive form (modeWaive, the answer form's text area) for the reason; e opens the review report for
// a job in or failed at review, a done spike's report otherwise. T on an in-progress job opens the
// tell form (modeTell). A slot wait shows on the card's review state and in the expanded pane
// ((*Model).slotWait); merges_after waits and auto-accept holds are mergeWaiting and autoStatus /
// autoCallout.
//
// A done spike's proposals (proposals.go) come from Files.Proposals (proposal.LoadKept) and its
// report's ## Conclusion from Report.Conclusion; the board never reads them in a render. A done
// spike with open proposals is the jobCallout case "<n> proposals to triage" with B brainstorm
// (the triage session, action.ShapeableWith), X close all and e report; its card state is the
// conclusion. X opens the close-all form (modeCloseAll) for one note that closes every open
// proposal through action.CloseProposal, as rotor proposal close does. The expanded pane lists the
// proposals with status and outcome.
//
// Colours come from the slots of a Theme (theme.go: text, muted, surface, border, accent, info, ok,
// warn, held, err), chosen by meaning. Every style is built in applyTheme; never write a
// lipgloss.Color(...) or a glamour colour string outside theme.go. A new style gets its slot there.
// Paint a line on the surface (the selected card, the callout) with onSurface, which keeps the
// background through the styles inside it; a theme with no Surface (ansi) gets bright black there,
// so the selected card always shows as a block. Pills (the attention list's headings; the header
// has none) are stPill, footer keys stKey. The theme is ChooseTheme: $ROTOR_THEME, else the user
// config's theme (config.User), else catppuccin (DefaultTheme).
//
// Tests: goldens live in testdata; regenerate them with `go test ./internal/tui -update`. golden()
// strips ANSI, so assert styles (dim, struck-through) in code. The styles are package globals that
// applyTheme rebuilds, and New applies the model's theme (the default when it is zero); a test that
// checks colours calls useTheme (theme_test.go) after building the model, which restores the theme
// in t.Cleanup. Goldens run under the ansi theme, which has plain colours, so they miss bugs that
// show only under hex themes (glamour puts a line's padding inside the colour escape there, so a
// TrimRight(" ") on rendered output removes nothing): width and layout checks for rendered markdown
// also run under a hex theme (TestMarkdownWidthHexThemes), measured with ansi.StringWidth. Job
// cards mark selection only with the surface (onSurface), no glyph (▌ is left only on inbox concern
// cards), so a golden can't show it: check m.sel, or the surface escape in the raw line.
package tui
