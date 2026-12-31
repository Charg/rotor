// Package hc is a client for herdr-core, the process that owns herdr's terminals.
//
// The wire format is JSON-RPC 2.0 over a unix socket, one JSON object per line. Each call opens its
// own connection, sends one request and reads one response. events.subscribe is the exception: its
// connection stays open and carries notifications (see Stream). The authoritative API is the core's
// own OpenRPC document (`hc schema`).
//
// rotor talks to the core only through this package, never by shelling out to the hc CLI, which
// starts a core when none is running. Terminal labels and roles are the constants in labels.go
// (LabelProject, LabelJob, LabelGrades, LabelReviewer, RoleWorker, RoleReviewer, RoleJudge,
// RoleVerifier, RoleShaper, ...), never inline strings. Find terminals by label, not name: a job's
// through Terminal.Job or ListJob. Terminal.Judges is true for a terminal that judges a job's work
// rather than doing it (grader, reviewer, judge, landing verifier, a goal's measurer, labelled
// LabelGoal: Terminal.Measures); Terminal.Shapes for a shaping session. SendWhenReady types into a terminal; its terminal.send if accepts only idle or working,
// so a done terminal needs a status check first.
//
// hctest is an in-memory API and an in-process socket server, as strict as the real core (it
// rejects an if other than idle or working). Fake.After(method, fn) replaces that method's hook; it
// doesn't add one.
package hc
