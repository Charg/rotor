package setup

import "fmt"

// DefaultConfig is the rotor.toml init writes: the project name set, every other setting shown
// commented out at its default.
func DefaultConfig(project string) string {
	return fmt.Sprintf(configTemplate, project)
}

const configTemplate = `# rotor configuration. Commented settings show their defaults; uncomment one to change it.

# Names this project's terminals and labels: a lowercase letter, then up to 22 of a-z 0-9 - _.
project = %q

# Jobs worked at once.
# max_workers = 3

# Tries per job before it fails.
# max_attempts = 3

# What happens to a submitted job's branch:
#   "auto"  open a PR with auto-merge (needs required status checks on the default branch)
#   "pr"    open a PR and leave merging to a human
#   "local" no remote: a human accepts the branch on the board and rotor merges it locally
# merge_policy = "pr"

# Where job worktrees go, relative to this file. {project} is replaced by the project name.
# worktree_root = "../{project}-wt"

# Commands workers and graders run to check their work.
# verify = ["just lint", "just test"]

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
# prompt = ".rotor/worker-prompt.md"

# Checks each ticket of a submitted job against its acceptance criteria. Best a different agent or model.
[grader]
# command = ["codex"]
# Or claude, with its session recorded:
#   command = ["claude", "--session-id", "{session}"]

# Handles escalations (failed, stalled, done jobs, workers' questions and concerns), in the space's
# mgmt tab.
[mgmt]
# command = ["claude"]

# Your tab for planning jobs: shaping, specs, tickets and the concern inbox. rotor never types
# into it. Defaults to mgmt's command.
[planner]
# command = ["claude"]
`
