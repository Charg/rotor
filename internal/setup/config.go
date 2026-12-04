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

# Features worked at once.
# max_workers = 3

# Tries per feature before it fails.
# max_attempts = 3

# What happens to a submitted feature's branch:
#   "auto"  open a PR with auto-merge (needs required status checks on the default branch)
#   "pr"    open a PR and leave merging to a human
#   "local" no remote: a human accepts the branch on the board and rotor merges it locally
# merge_policy = "pr"

# Where feature worktrees go, relative to this file. {project} is replaced by the project name.
# worktree_root = "../{project}-wt"

# Commands workers and graders run to check their work.
# verify = ["just lint", "just test"]

# Each agent's command is a program and its arguments, run as given (no shell).

# Works one feature, ticket by ticket, in its own worktree.
[worker]
# command = ["claude"]
# Overrides the built-in worker prompt template.
# prompt = ".rotor/worker-prompt.md"

# Checks each ticket of a submitted feature against its acceptance criteria. Best a different agent or model.
[grader]
# command = ["codex"]

# Handles escalations (failed, stalled, done features and concerns), in the space's mgmt tab.
[mgmt]
# command = ["claude"]

# Your tab for planning features: shaping, specs, tickets and the concern inbox. rotor never types
# into it. Defaults to mgmt's command.
[planner]
# command = ["claude"]
`
