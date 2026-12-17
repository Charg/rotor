# Transcript fixtures

`opus.jsonl`, `mixed.jsonl` and `unknown.jsonl` are hand-made for `Summarize`.

The `refusal-*.jsonl` fixtures pin `cost.Refusal` and `cost.RefusalKinds`. Each refusal entry is
the record quoted in the Claude Code issue named below (abridged to the fields rotor reads, the
rest of the session hand-made around it). Replace one with a transcript recorded from a real
refused session when one turns up, and name its Claude Code version and date here.

| fixture | kind | source |
| --- | --- | --- |
| `refusal-limit.jsonl` | `limit` (`five_hour`), then bookkeeping lines | anthropics/claude-code#94577 (September 2026) |
| `refusal-weekly.jsonl` | `limit` by text, no `quotaLimits` | anthropics/claude-code#103820 (Claude Code 2.1.304) |
| `refusal-throttle.jsonl` | `throttle` | anthropics/claude-code#64177 |
| `refusal-poisoned.jsonl` | `poisoned`, then bookkeeping lines | anthropics/claude-code#107331, #58427 |
| `refusal-auth.jsonl` | `auth` (`authentication_failed`) | recorded here (rotor's host), Claude Code 2.1.319, 2026-11-19 |
| `refusal-oauth.jsonl` | `auth` by text | anthropics/claude-code#107331 |
| `refusal-server-error.jsonl` | `other` (`server_error`, no `apiErrorStatus`: the API was unreachable) | recorded here (rotor's host), Claude Code 2.1.332, 2026-12-04 |
| `refusal-none.jsonl` | no refusal: a normal finished turn | hand-made |
| `refusal-then-user.jsonl` | no refusal: a user entry after the refusal | hand-made |
| `refusal-then-turn.jsonl` | no refusal: a normal turn after the refusal | hand-made |
| `refusal-tool-output.jsonl` | no refusal: "usage limit" in a tool result | hand-made, after claudeflow's `runner_test.go` |
| `refusal-agent-text.jsonl` | no refusal: "usage limit" in the agent's text | hand-made, after claudeflow's `runner_test.go` |
