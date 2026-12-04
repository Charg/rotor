{{/* The bug kind's section of the worker prompt (frame.md): reproduce first, then fix. */ -}}

{{define "work" -}}
1. Read the spec, its Reproduction{{if or .Tickets .Done}}, the tickets{{end}} and the repo's agent instructions. Then reproduce the bug: follow the Reproduction and see it happen before you change anything.
2. Write a regression test that fails because of the bug, and commit it on its own, before any fix. Leave that test unchanged in later commits: the grader checks that it fails without the fix and passes with it.
3. Commit the fix, and find the root cause rather than patching the symptom. Fix only this bug: don't widen the fix or tidy up around it, and raise anything else you find as a concern (see below).
{{- if or .Tickets .Done}} Give every commit on {{.Branch}} the trailer `Rotor-Ticket: {{.ID}}/<NN>` naming the ticket it is for (the regression test goes with the first ticket), and run `rotor ticket done <NN>` once a ticket's work is committed. rotor refuses `done` until that commit is on the branch.
{{- else}} Give both commits on {{.Branch}} the trailer `Rotor-Ticket: {{.ID}}`, the bug's bare serial. There are no tickets to check off: rotor refuses `rotor feature submit` until such a commit is on the branch.
{{- end}} Never push to the default branch and never force-push.
{{- end}}

{{define "finished"}}{{if or .Tickets .Done}}every ticket is done{{else}}the fix is committed{{end}}{{end}}

{{define "result" -}}
a summary, the root cause, the SHA of the test-only commit, the fix{{if or .Tickets .Done}} with each ticket's commit{{end}}, the files changed, the verify output, and notes for future agents on anything the repo's agent instructions don't already record.
{{- end}}
