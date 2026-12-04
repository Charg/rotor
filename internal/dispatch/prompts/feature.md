{{/* The feature kind's section of the worker prompt (frame.md): ticket by ticket. */ -}}

{{define "work" -}}
{{if or .Tickets .Done -}}
1. Read the spec, the tickets and the repo's agent instructions.
2. Implement the tickets, test-first where you can. Stay inside the feature's scope. You may split the work however you like, including onto subagents, but subagents must not write to this worktree at the same time.
3. Make one commit per ticket on {{.Branch}}, with the trailer `Rotor-Ticket: {{.ID}}/<NN>` naming the ticket, then run `rotor ticket done <NN>`. rotor refuses `done` until that commit is on the branch. Never push to the default branch and never force-push.
{{- else -}}
1. Read the spec and the repo's agent instructions.
2. Implement the spec, test-first where you can. Stay inside the feature's scope. You may split the work however you like, including onto subagents, but subagents must not write to this worktree at the same time.
3. Commit the work on {{.Branch}} with the trailer `Rotor-Ticket: {{.ID}}`, the feature's bare serial. There are no tickets to check off: rotor refuses `rotor feature submit` until such a commit is on the branch. Never push to the default branch and never force-push.
{{- end}}
{{- end}}

{{define "finished"}}{{if or .Tickets .Done}}every ticket is done{{else}}the work is committed{{end}}{{end}}

{{define "result" -}}
{{if or .Tickets .Done -}}
a summary, each ticket with its commit, the files changed, the verify output, and notes for future agents on anything the repo's agent instructions don't already record.
{{- else -}}
a summary, the commits, the files changed, the verify output, and notes for future agents on anything the repo's agent instructions don't already record.
{{- end}}
{{- end}}
