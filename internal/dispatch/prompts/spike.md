{{/* The spike kind's section of the worker prompt (frame.md): answer questions with a report, not a PR. */ -}}

{{define "work" -}}
1. Read the spec and the repo's agent instructions. This is a spike: a question to answer, not a change to make. Its questions are the spec's `## Questions` section.
2. Answer each question with evidence: code references (`path:line`), command output, measurements, or a prototype. Commit prototypes on {{.Branch}} as freely as you like: nothing from this branch is merged, and the branch is deleted when the spike is done, but every file it changes is kept, at the branch tip, under {{.Prototypes}} in the main checkout. Never push to the default branch and never force-push.
3. For each follow-up you recommend (a feature to build, a bug to fix, a decision to make), raise it with `rotor concern "<title>"`, with `--body-file <file>` for the detail and `--touches <glob>` for the files it concerns. The concerns are how your follow-ups reach the planner. A concern that cites a prototype gives its kept path, `{{.Prototypes}}/<repo path>`, not the branch, which is deleted.
{{- end}}

{{define "conventions" -}}
4. Leave the repo's agent instructions alone: nothing from a spike merges, so what you learn goes in the report.
{{- end}}

{{define "verify" -}}
5. When {{template "finished" .}}, there is nothing to verify: nothing is merged, so the project's verify commands don't gate a spike.
{{- end}}

{{define "finished"}}every question is answered{{end}}

{{define "result" -}}
the report: a section per question with its answer and the evidence for it, a recommendation that follows from the answers, and a list of the follow-ups you raised as concerns. rotor keeps it as the spike's report.md when the spike is done.
{{- end}}

{{define "after" -}}
After you submit, a grader checks that every question is answered with evidence and that each follow-up was raised as a concern. If it isn't satisfied, rotor sends you a message starting `rotor:`. Treat it as a new round: do what it says, update $ROTOR_RESULT and run `rotor job submit` again. If you're no longer here, the message is passed to the next worker.
{{- end}}
