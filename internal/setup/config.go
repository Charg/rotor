package setup

import (
	"fmt"
	"strings"
)

// DefaultConfig is the rotor.toml init writes: the project name set, verify set to the given
// commands, and every other setting shown commented out at its default. With no verify commands
// the verify line is commented out too.
func DefaultConfig(project string, verify []string) string {
	line := `# verify = ["just lint", "just test"]`
	if len(verify) > 0 {
		quoted := make([]string, len(verify))
		for i, c := range verify {
			quoted[i] = fmt.Sprintf("%q", c)
		}
		line = "verify = [" + strings.Join(quoted, ", ") + "]"
	}
	return fmt.Sprintf(configTemplate, project, line)
}

const configTemplate = `# rotor configuration. Commented settings show their defaults; uncomment one to change it.

# Names this project's terminals and labels: a lowercase letter, then up to 22 of a-z 0-9 - _.
project = %q

# Jobs worked at once.
# max_workers = 3

# The weight of ad-hoc jobs (those of no running goal) when goals share max_workers: each goal
# gets weight/(sum of weights) of the workers and borrows idle ones. 0: ad-hoc jobs run only on
# borrowed workers. Whole-project: in a project with a project.toml, set it there.
# adhoc_weight = 1

# Tries per job before it fails.
# max_attempts = 3

# Times code review may send a job back to its worker before the job fails. Separate from
# max_attempts.
# max_review_rounds = 2

# Reviews on an open PR (requesting changes or only commenting) go back to the job's worker, which
# fixes each point or pushes back on it; rotor posts its replies on the PR and asks the reviewers
# who requested changes to review again. false: rotor leaves PR reviews to a person.
# respond_to_reviews = true

# Only reviews by the repository's owners, members and collaborators count, and those by these
# logins; anyone else's are ignored. Name a bot "<name>[bot]" (e.g. ["copilot-pull-request-reviewer[bot]"])
# so that a user account of the bare name doesn't count.
# trusted_reviewers = []

# What happens to a submitted job's branch:
#   "auto"  open a PR with auto-merge (needs required status checks on the default branch)
#   "pr"    open a PR and leave merging to a human
#   "local" no PR: a human accepts the branch on the board (m) or with rotor job merge, and rotor
#           merges it into the default branch in the main checkout (pr and auto fall back to it
#           when the repository has no remote)
# merge_policy = "pr"

# With merge_policy local: land each accepted job on the default branch as one commit (needs git
# 2.38 or newer), and push what landed to the remote's default branch (never forced) before the
# main checkout moves. Both are ignored under pr and auto.
# local_squash = false
# local_push = false

# With merge_policy local and local_push: "auto" lands each reviewed job itself (fetch, squash,
# verify when the base moved, push, fast-forward); "human" waits for m or rotor job merge.
# local_accept = "human"

# Where job worktrees go, relative to this file. {project} is replaced by the project name.
# worktree_root = "../{project}-wt"

# Commands workers and graders run to check their work, each through sh -c. With none they skip
# verification. rotor init sets them from the justfile's lint and test recipes.
%s

# Commands run in order, each through sh -c, in a job's new worktree before its worker starts
# (dependencies, local env files). The first failure fails the dispatch and removes the worktree.
# setup = ["just worktree-setup"]

# Commands run in order, each through sh -c, in a job's worktree just before rotor removes it
# (stopping containers it started). A failure is noted but never keeps the worktree.
# teardown = ["just worktree-teardown"]

# Touches globs of files many jobs change at once, each only by adding to them (a config struct,
# its schema, its docs table), e.g. ["internal/config/config.go", "docs/config.md"]. Jobs still
# list them in their touches, but rotor ignores an entry they cover when it decides whether two
# jobs overlap, so jobs that share only these run together; conflicts are resolved at merge time.
# shared_touches = []

# Whether a job in merging (its PR waiting on checks, reviews or a person) holds a ready job whose
# touches overlap its own only when the files its branch really changed reach them, rather than by
# its declared touches. Jobs in progress, grading or review still hold by declared touches. A job
# sent back from merging is told which jobs went ahead past it.
# diff_holds = false

# Each agent's command is a program and its arguments, run as given (no shell). In a worker's or
# grader's command, {session} becomes a fresh UUID at each launch, recorded with the agent and in
# the event log so its transcript can be found later. claude takes it as --session-id; other agent
# CLIs may have no such flag, so leave it out for them.

# Works one job, ticket by ticket, in its own worktree.
[worker]
# command = ["claude"]
# With its session recorded:
#   command = ["claude", "--session-id", "{session}"]
# Overrides the built-in worker prompt template.
# prompt = "prompts/worker.md"

# Checks each ticket of a submitted job against its acceptance criteria. Best a different agent or model.
[grader]
# command = ["claude"]
# With its session recorded:
#   command = ["claude", "--session-id", "{session}"]
# Or another agent, e.g. ["codex"].

# Handles escalations (failed, stalled, done jobs, workers' questions and concerns), in the space's
# mgmt tab.
[mgmt]
# command = ["claude"]
# When rotor init restarts mgmt (it exited, herdr restarted), it runs resume with {session} set to
# the session the tab last ran, so the conversation carries on; rotor init --fresh runs command.
# The default applies only while command is the default: with your own command and no resume,
# mgmt always starts fresh, and resume = [] turns resuming off.
# resume = ["claude", "--resume", "{session}"]

# Your tab for planning jobs: shaping, specs, tickets and the concern inbox. rotor never types
# into it. Defaults to mgmt's command, and then to mgmt's resume.
[planner]
# command = ["claude"]
# Resumes the planner's last session when rotor init restarts it, as for mgmt.
# resume = ["claude", "--resume", "{session}"]

# Links jobs to an external tracker's issues (Jira, Linear): what a bare key in a spec's refs or
# closes looks like (a regular expression, matched whole) and how to open one ({key} is replaced by
# it). Set both or neither; without them specs may name issues only by URL. Whole-project: in a
# project with a project.toml, set it there. For example:
#   key = '[A-Z][A-Z0-9]+-\d+'
#   url = "https://linear.app/acme/issue/{key}"
[tracker]

# Numbered slots for services: each job and review worktree gets the lowest free slot of min..max
# (inclusive, from 1) before its setup runs, as $ROTOR_SLOT in setup, teardown and every agent
# working in it, so ports, database names or Compose projects can be derived from it. A job waits
# while every slot is taken; a job that will be code reviewed also keeps one free for its review
# worktrees, so leave room for max_workers jobs plus their reviewers. busy, optional, is a shell command run with $ROTOR_SLOT set that exits
# 0 when the slot is in use on this machine (rotor then skips it). Unset, there are no slots.
# Whole-project: in a project with a project.toml, set it there. For example:
#   min = 1
#   max = 8
#   busy = "docker compose -p myproj-$ROTOR_SLOT ps -q | grep -q ."
[slots]

# A goal director's ticks: triggers (a goal job finished, failed or was sent back) settle for
# quiet before a tick starts, and ticks start at least gap apart. Stop triggers (budget, a
# regression, failures) never wait. Each tick runs command, which defaults to [planner]'s and then
# [mgmt]'s; a claude command gets --session-id {session} added, and goal.md's model its --model.
# Whole-project: in a project with a project.toml, set it there.
[director]
# quiet = "2m"
# gap = "5m"

# Builds this repo's default branch at its newest commit after it moves (merges made outside rotor
# count too) and delivers what the build made. build runs, each command through sh -c, in a
# persistent ship worktree (<worktree_root>/ship) detached at that commit, and copies its outputs
# into $ROTOR_ARTIFACTS (an empty directory fails the build); deliver then runs over them. Both get
# ROTOR_ROOT, ROTOR_REPO, ROTOR_PROJECT, ROTOR_SHIP_SHA, ROTOR_SHIP_PREV (the last commit shipped)
# and ROTOR_ARTIFACTS. A failed build goes to mgmt and isn't retried until the branch moves again
# (or rotor ship); a failed delivery is retried with backoff. With when (touches globs), a move
# that changes no matching file is recorded as shipped without a build. timeout bounds each
# command; keep is how many builds' artifacts are kept. Unset, nothing ships.
[ship]
# For example:
#   build = ["just apk"]
#   deliver = ["tailscale file cp $ROTOR_ARTIFACTS/*.apk my-phone:"]
#   when = ["app/**"]
# timeout = "30m"
# keep = 5

# Builds a merging job's branch head in the job's own worktree before it lands, so you can try it
# on a device first, delivers it and tears it down once the job is done or failed. build runs,
# each command through sh -c, when a job enters merging (again at each new head) and copies its
# outputs into $ROTOR_ARTIFACTS (an empty directory fails the build); the PR opens, auto-merge is
# enabled or the local accept notice goes out only once it has built, and a failed build sends
# the job back to its worker. deliver runs over the build like [ship]'s; teardown runs when the
# job is reaped. All get [ship]'s environment with ROTOR_PREVIEW_SHA for ROTOR_SHIP_*, plus
# ROTOR_JOB, ROTOR_BRANCH, ROTOR_WORKTREE and ROTOR_SLOT (with slots). With when (touches
# globs), a job whose diff changes no matching file gets no preview. Previews share [ship]'s
# build lane, ship first. Unset, there are no previews.
[preview]
# For example:
#   build = ["just apk-preview"]
#   deliver = ["tailscale file cp $ROTOR_ARTIFACTS/*.apk my-phone:"]
#   teardown = ["adb uninstall com.example.app.j$ROTOR_JOB || true"]
#   when = ["app/**"]
# timeout = "30m"

# Code review: after a job's grade is satisfied, reviewers (correctness, security, tests, design,
# performance) read the whole change at once, each in a worktree of its own, and a judge weighs
# their findings. Blocking findings send the job back to its worker; advisory ones go in the PR.
# Features, bugs and chores are reviewed; spikes never are.
[review]
# enabled = true
# The reviewers' command; defaults to [grader].command. A [[reviewer]] may set its own.
# command = ["claude"]
# Each reviewer and the judge in a worktree of its own; false shares one per job.
# isolate = true

# Weighs the reviewers' findings and writes the report. Defaults to [review].command; best a
# different agent or model from the worker's.
[review.judge]
# command = ["claude"]

# A reviewer of your own, or one replacing a default of the same name (enabled = false drops
# it). Give it a focus as a prompt file or a list of checks; an advisory reviewer
# (blocking = false) never sends a job back. With when (globs, as in touches) a reviewer runs only
# when the job changes a file one of them matches.
# [[reviewer]]
#   name = "docs"
#   checks = ["README and docs/ match the change", "New flags are documented"]
#   blocking = false
#   command = ["claude", "--model", "sonnet"]
#   when = ["internal/auth/**"]
`
