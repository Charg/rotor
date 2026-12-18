// Package proposal reads and changes the proposals a spike returns: its recommended follow-ups,
// part of its answer, each one spec-shaped markdown file P<n>-<slug>.md with YAML frontmatter
// (kind, title, touches, repo, after) and a body, and no tickets. Only spikes write them (a kind
// whose playbook delivers a report); anything else a worker notices outside its scope is still a
// concern (internal/concern).
//
// Two directories hold them. The worker's is Dir (state/proposals/<NNNNN>/, given to the worker as
// $ROTOR_PROPOSALS): it writes and revises its files freely until it submits, and Check is what
// rotor job submit runs over it. The kept one is KeptDir (proposals/ in the spike's job directory):
// Keep copies the worker's files there within the spike's move to done, each status open. A
// proposal's ID is <NNNNN>/P<n> (ID, ParseID), never confused with a ticket's <NNNNN>/<NN>.
//
// Only this package changes a kept proposal's status (open, closed), outcome and jobs: Close
// records the outcome under the frontmatter's outcome and jobs and a "## Outcome" section of the
// body, Reopen clears them. Callers (internal/action, rotor proposal) log the events. A
// worker-written file carries no status.
package proposal
