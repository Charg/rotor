{{/* The chore kind's section of the worker prompt (frame.md): mechanical work, no behaviour change. */ -}}

{{define "work" -}}
1. Read the spec{{if or .Tickets .Done}}, the tickets{{end}} and the repo's agent instructions. This is a chore: mechanical work that changes no behaviour.
2. Do the chore and make no behaviour change. {{if or .Tickets .Done}}Stay inside the `touches` of the tickets; if a change outside them can't be avoided, keep it minimal and list it under "Outside touches" in $ROTOR_RESULT.{{else}}Stay inside the files the spec names; with no tickets there are no `touches`, so list anything else you had to change under "Outside touches" in $ROTOR_RESULT.{{end}} If you find the chore needs a behaviour change, don't make it: raise it as a concern (see below) and carry on with the rest.
3. {{if or .Tickets .Done}}Make one commit per ticket on {{.Branch}}, with the trailer `Rotor-Ticket: {{.ID}}/<NN>` naming the ticket, then run `rotor ticket done <NN>`. rotor refuses `done` until that commit is on the branch.
{{- else}}Commit the work on {{.Branch}} with the trailer `Rotor-Ticket: {{.ID}}`, the chore's bare serial. There are no tickets to check off: rotor refuses `rotor feature submit` until such a commit is on the branch.
{{- end}} Never push to the default branch and never force-push.

No agent grades a chore: after you submit, rotor runs the verify commands in this worktree{{if or .Tickets .Done}} and checks the branch's changes against the tickets' `touches`{{end}}. A failing verify command sends the chore back to you.
{{- end}}

{{define "finished"}}{{if or .Tickets .Done}}every ticket is done{{else}}the work is committed{{end}}{{end}}

{{define "result" -}}
a summary, {{if or .Tickets .Done}}each ticket with its commit{{else}}the commits{{end}}, the files changed, any "Outside touches", the verify output, and notes for future agents on anything the repo's agent instructions don't already record.
{{- end}}
