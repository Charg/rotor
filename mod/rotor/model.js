// Everything about the board that needs no window: which folder to read, running and reading
// "rotor board --json", and turning its document into what main.js draws. It imports nothing, so
// tests run it as it is.
//
// It knows no rule about jobs. Which section a job is in, what it waits on, how its state reads and
// what can be done with it are the document's (rotor's internal/board): a field or value this file
// doesn't know is left out, never an error.

// SCHEMA is the newest document this mod reads (rotor's boardSchema).
export const SCHEMA = 1;

// MOD is this mod's folder name, as panes() reports it.
const MOD = "rotor";

const LOAD_TIMEOUT_MS = 20000;

// spaceOf is the space this copy of the mod is in. The app doesn't tell a mod, so: the space that
// holds a pane of this mod, the one found before (pinned) first and then the shown one. A copy docked
// in the layout is in no space and follows the shown one.
function spaceOf(spaces, panes, pinned) {
  const holding = spaces.filter((s) => s.tabs.some((tab) => panes.some((p) => p.mod === MOD && p.tab === tab.id)));
  if (!holding.length) return { space: spaces.find((s) => s.active), pin: null };
  const space = holding.find((s) => s.id === pinned) ?? holding.find((s) => s.active) ?? holding[0];
  return { space, pin: space.id };
}

// placeOf says where to look for the project: folders to try in order, or the machine a space is on
// when that isn't this one. A space is where its first terminal is now, as the app itself names it,
// and else the folder it was made in. The folder prop fixes the folder.
export function placeOf(props, spaces, panes, pinned) {
  const { space, pin } = spaceOf(spaces, panes, pinned);
  if (props?.folder) return { folders: [props.folder], machine: null, pin };
  if (!space) return { folders: [], machine: null, pin };
  if (space.machine) return { folders: [], machine: space.machine, pin };
  const terminals = space.tabs.flatMap((tab) => panes.filter((p) => p.tab === tab.id && p.terminal));
  const folders = [terminals[0]?.cwd, space.folder].filter(Boolean);
  return { folders: [...new Set(folders)], machine: null, pin };
}

const firstLine = (text) => String(text ?? "").trim().split("\n", 1)[0];
const errorText = (error) => String(error?.message ?? error);

// loadBoard reads the project of place with exec (herdr's), with its done jobs when all is set. It
// returns {folder, doc}, or {failure}: a title, how to fix it, and rotor's own words when there are
// any. It never throws.
export async function loadBoard(exec, place, all = false) {
  if (place.machine) {
    return { failure: {
      kind: "remote", title: `This space is on ${place.machine}`,
      fix: "The rotor board only shows projects on this computer. Open it in a space here.",
    } };
  }
  let failure = { kind: "no-project", title: "This space has no folder", fix: "Open the rotor board in a space that is in a project." };
  for (const folder of place.folders) {
    const result = await loadFolder(exec, folder, all);
    if (result.doc) return result;
    // A repository rotor was never used in says more than a folder in no repository.
    if (failure.kind !== "unused") failure = result.failure;
    // Only a folder that isn't a project is worth trying another for.
    if (failure.kind !== "no-project" && failure.kind !== "unused") break;
  }
  return { failure };
}

async function loadFolder(exec, folder, all) {
  let out;
  try {
    out = await exec("rotor", ["-C", folder, "board", "--json", ...(all ? ["--all"] : [])], { timeout: LOAD_TIMEOUT_MS });
  } catch (error) {
    const detail = errorText(error);
    if (/timed out|took longer/.test(detail)) {
      return { failure: { kind: "failed", title: "rotor took too long to answer", fix: "Run rotor doctor in the project.", detail } };
    }
    return { failure: {
      kind: "missing", title: "rotor can't be run", detail,
      fix: "Install rotor (github.com/Charg/rotor) and check that it is on the PATH the app starts with.",
    } };
  }
  if (out.code !== 0) return { failure: failureOf(folder, firstLine(out.stderr || out.stdout) || `rotor exited with ${out.code}`) };
  let doc;
  try {
    doc = JSON.parse(out.stdout);
  } catch (error) {
    return { failure: { kind: "failed", title: "rotor's answer can't be read", fix: "Update rotor, then run rotor mod install.", detail: errorText(error) } };
  }
  if (!(doc?.schema <= SCHEMA) || !Array.isArray(doc.sections)) {
    return { failure: {
      kind: "newer", title: "This rotor is newer than its board here",
      fix: "Run rotor mod install to update the mod.", detail: `the board's schema is ${doc?.schema}, and this mod reads up to ${SCHEMA}`,
    } };
  }
  // rotor answers in any repository. No job and no reconciler, ever: it isn't used there.
  if (!doc.reconciler && doc.sections.every((s) => !s.count)) {
    return { failure: { kind: "unused", title: `No rotor project in ${folder}`, fix: "Run rotor init there to start one." } };
  }
  return { folder, doc };
}

function failureOf(folder, detail) {
  if (/not inside a git repository/.test(detail)) {
    return { kind: "no-project", title: `${folder} isn't a rotor project`, fix: "Open the rotor board in a space of the project, or run rotor init in its repository.", detail };
  }
  if (/unknown flag: --json|unknown command "board"/.test(detail)) {
    return { kind: "old", title: "This rotor is too old for the mod", fix: "Update rotor to a version that has rotor board --json.", detail };
  }
  return { kind: "failed", title: "rotor couldn't read the project", fix: "Run rotor doctor in the project.", detail };
}

const TONES = { good: "ansi2", working: "working", waiting: "ansi3", warn: "blocked", bad: "ansi1", muted: "muted" };

// toneColor is the colour of a document tone in the app's theme.
export const toneColor = (theme, tone) => theme[TONES[tone]] ?? theme.foreground;

const stale = (text, isStale) => (isStale ? `${text} (stale)` : text);

// titleOf is a job's title without the "<slug>-<serial> - " its spec's heading starts with.
export function titleOf(job) {
  const prefix = `${job.slug}-${job.id} - `;
  return job.title.startsWith(prefix) ? job.title.slice(prefix.length) : job.title;
}

// lasting is how long ago the document's time since was at now (ms), "" for a time it doesn't have.
export function lasting(since, now) {
  const minutes = Math.floor((now - Date.parse(since ?? "")) / 60000);
  if (Number.isNaN(minutes)) return "";
  if (minutes < 1) return "<1m";
  if (minutes < 60) return `${minutes}m`;
  return minutes < 48 * 60 ? `${Math.floor(minutes / 60)}h` : `${Math.floor(minutes / 60 / 24)}d`;
}

// factsOf is a row's second line: the job's status, its tickets, how long it has had the status, its PR.
function factsOf(job, now) {
  const tickets = job.tickets ?? [], done = tickets.filter((t) => t.status === "done").length;
  return [job.status, tickets.length ? `${done}/${tickets.length} tickets` : "", lasting(job.since, now), job.pr_status?.name]
    .filter(Boolean).join(" · ");
}

// DONE is the section that is closed until the person opens it, and the id of its heading; MORE is the
// id of the row that shows the rest of it.
export const DONE = "done";
export const MORE = "done-more";
// How many done jobs are listed before the person asks for the rest.
const DONE_SHOWN = 20;

// lastFirst orders jobs by when they entered their status, the last one first, and those without a time
// after the others.
const lastFirst = (jobs) => {
  const at = (job) => Date.parse(job.since ?? "") || 0;
  return [...jobs].sort((a, b) => at(b) - at(a) || b.id.localeCompare(a.id));
};

// stateOf is a job's state for its row. A done spike's conclusion is too long to stand beside a title: it
// is the row's note instead.
function stateOf(job) {
  const text = job.state ? stale(job.state.text, job.state.stale) : "", long = job.state?.kind === "conclusion";
  return {
    state: long ? "" : text,
    tone: job.state?.tone,
    note: job.callout ? job.callout.text : job.held ? stale(job.held.text, job.held.stale) : long ? text : "",
    noteTone: job.callout ? "warn" : "muted",
  };
}

// rowsOf is the list at now (ms): a heading per section that has jobs, with its count, and under it a
// row per job the document gives it. done is what the person opened of Done: {open, rest}, rest for
// more than the jobs done last. Only Done's heading has open.
export function rowsOf(doc, now = Date.now(), done = {}) {
  const rows = [];
  const add = (jobs) => rows.push(...jobs.map((job) => ({
    type: "job",
    id: job.id,
    title: titleOf(job),
    facts: factsOf(job, now),
    ...stateOf(job),
  })));
  if (doc.sections.every((section) => section.id === DONE || !section.count)) {
    rows.push({ type: "note", text: "No active jobs: nothing needs you, runs, is queued or is a draft." });
  }
  for (const { id, title, count, jobs } of doc.sections) {
    if (!count) continue;
    if (id !== DONE) {
      rows.push({ type: "section", id, title, count });
      add(jobs);
      continue;
    }
    rows.push({ type: "section", id, title, count, open: Boolean(done.open) });
    if (!done.open) continue;
    // The document has them only when it was loaded with Done open.
    if (!jobs.length) rows.push({ type: "note", text: "Loading the done jobs…" });
    const shown = done.rest ? jobs.length : DONE_SHOWN;
    add(lastFirst(jobs).slice(0, shown));
    if (jobs.length > shown) rows.push({ type: "more", id: MORE, text: `Show ${jobs.length - shown} more` });
  }
  return rows;
}

// picksOf are the ids of the rows the arrow keys stop at.
export const picksOf = (rows) => rows.filter((row) => row.type === "job" || row.type === "more" || row.open !== undefined).map((row) => row.id);

const clock = (ms) => {
  const at = new Date(ms), two = (n) => String(n).padStart(2, "0");
  return `${two(at.getHours())}:${two(at.getMinutes())}`;
};

// paneTitle is what the app titles this copy of the mod, in space pin: its name, or the mod's. null when
// it isn't known: a copy docked in the layout is in no space, and with several in a space the app doesn't
// say which this one is.
export function paneTitle(spaces, panes, pin) {
  const tabs = spaces.find((s) => s.id === pin)?.tabs ?? [];
  const titles = new Set(panes.filter((p) => p.mod === MOD && tabs.some((tab) => tab.id === p.tab)).map((p) => p.name || p.title));
  return titles.size === 1 ? ([...titles][0] ?? null) : null;
}

// headerOf is the header's parts. state is the first that holds of not running, paused and limited:
// noticesOf says what to do about each. project is "" when the pane's title says it already.
export function headerOf(doc, title = null) {
  const concerns = doc.open_concerns ?? 0;
  let state = { text: "running", tone: "good" };
  if (!doc.reconciler || doc.reconciler.stale) state = { text: "not running", tone: "bad" };
  else if (doc.paused) state = { text: "paused", tone: "warn" };
  else if (doc.limited) state = { text: "limited", tone: "warn" };
  return {
    state,
    concerns: concerns ? `${concerns} open ${concerns === 1 ? "concern" : "concerns"}` : "",
    project: doc.project === title ? "" : doc.project,
    version: `rotor ${doc.version}`,
  };
}

// noticesOf is what the person should know about the list as a whole, each a tone and a text. failure
// is why the last reload failed, when the list shown is the one loaded before it, at at.
export function noticesOf(doc, failure, at) {
  const out = [];
  if (failure) out.push({ tone: "bad", text: `${failure.title}. This list is old, from ${clock(at)}. ${failure.fix}` });
  if (!doc.reconciler || doc.reconciler.stale) {
    out.push({ tone: "warn", text: "Nothing is reconciling, so no job moves. The board's tab runs it: open that tab, or run rotor in the project." });
  }
  if (doc.core === "down") out.push({ tone: "warn", text: "herdr-core doesn't answer, so workers aren't shown." });
  if (doc.paused) out.push({ tone: "warn", text: `Paused by ${doc.paused.by}: no new job starts until rotor resume.` });
  if (doc.limited) out.push({ tone: "warn", text: doc.limited.text });
  for (const problem of doc.problems ?? []) out.push({ tone: "bad", text: problem });
  return out;
}

// ACTIONS are the document's actions this mod has a button for; it leaves out any other. args are the
// rotor job arguments: after "--" a text is never read as a flag. text asks for one first, and confirm
// asks before a command after which rotor starts an agent. open-pr has no command: it opens the PR.
const ACTIONS = {
  focus: { label: "Show worker", args: (id) => ["focus", id] },
  answer: { label: "Answer", text: "Your answer. The worker gets it and goes on.", args: (id, text) => ["answer", id, "--", text] },
  tell: { label: "Tell", text: "A message to the worker, also while it works.", args: (id, text) => ["tell", id, "--", text] },
  ready: { label: "Ready", confirm: "Make this job ready? rotor then starts an agent on it.", args: (id) => ["ready", id] },
  retry: { label: "Retry", confirm: "Retry this job? rotor then starts an agent on it again.", args: (id) => ["retry", id] },
  "open-pr": { label: "Open PR" },
};

// actionOf is what is known of an action, undefined for one this mod has no button for.
export const actionOf = (name) => (Object.hasOwn(ACTIONS, name) ? ACTIONS[name] : undefined);

// commandOf is the arguments rotor runs an action with, on a job of the project in folder.
export const commandOf = (name, folder, id, text) => ["-C", folder, "job", ...ACTIONS[name].args(id, text)];

// jobsOf are the jobs the document lists, in its order.
export const jobsOf = (doc) => doc.sections.flatMap((section) => section.jobs);

// needsYou are the jobs waiting on a person.
export const needsYou = (doc) => doc.sections.find((section) => section.id === "needs-you")?.jobs ?? [];

// noticeOf is the notification that job waits on a person. Clicking it runs its action: show takes this
// copy to the job when it is on screen. A command only reaches a copy on screen, so elsewhere the click
// opens a tab on the job.
export function noticeOf(job, { project, folder, space, onScreen }) {
  return {
    title: `${job.id} needs you`,
    body: `${titleOf(job)}: ${firstLine(job.callout?.text)}`,
    level: "warning",
    action: onScreen
      ? { name: `${MOD}.${showCommand(project, job.id)}` }
      : { name: "tab.new", args: { name: `rotor ${job.id}`, mod: MOD, ...(space ? { space } : {}), props: { folder, job: job.id } } },
  };
}

// showCommand is the mod command that shows a job: every copy on screen gets it, so it names the project.
export const showCommand = (project, id) => `show-${project}-${id}`;

// onScreen reports whether a copy of the mod in space pin is on screen. One docked in the layout (no
// pin) is.
export function onScreen(spaces, panes, pin) {
  if (!pin) return true;
  const space = spaces.find((s) => s.id === pin);
  const tab = space?.active ? space.tabs.find((t) => t.active) : undefined;
  return Boolean(tab) && panes.some((p) => p.mod === MOD && p.tab === tab.id);
}

// stageOf is a job's status with its state: "in-progress · working". A state that starts with the status,
// as "failed" and "superseded by 00002" do, says it already.
function stageOf(job) {
  const state = job.state ? stale(job.state.text, job.state.stale) : "";
  const said = `${state} `.startsWith(`${job.status.replaceAll("-", " ")} `);
  return (said ? [state] : [job.status, state]).filter(Boolean).join(" · ");
}

// detailOf is what a job's detail shows at now (ms), beside its spec and its tickets' texts.
export function detailOf(job, now = Date.now()) {
  const pr = job.pr_status;
  return {
    id: job.id,
    title: titleOf(job),
    stage: { text: stageOf(job), tone: job.state?.tone, time: lasting(job.since, now) },
    callout: job.callout ? { text: job.callout.text, where: job.callout.on ? `Raised on ticket ${job.callout.on}` : "Raised on the job" } : null,
    held: job.held ? stale(job.held.text, job.held.stale) : "",
    pr: pr ? { text: [pr.name, pr.text || "not read yet", ...(pr.auto_merge ? ["auto-merge"] : [])].join(" · ") + (pr.stale ? " (stale)" : ""), tone: pr.tone } : null,
    // The checkbox says ready and done.
    tickets: (job.tickets ?? []).map((t) => ({ id: t.id, title: t.title, done: t.status === "done", status: ["ready", "done"].includes(t.status) ? "" : t.status })),
    buttons: (job.actions ?? []).filter(actionOf).map((name) => ({ name, label: ACTIONS[name].label })),
  };
}

// prURL is where open-pr goes.
export const prURL = (job) => job.pr_status?.url || job.pr;

// bodyOf is a spec's or a ticket's text without its frontmatter.
const bodyOf = (text) => text.replace(/^---\r?\n[\s\S]*?\r?\n---\r?\n/, "").trim();

const words = (text) => text.trim().split(/\s+/).join(" ");

// untitled is a text without its first heading, when that is one repeats says is on screen already.
function untitled(text, repeats) {
  const heading = /^#{1,6}[ \t]+(.+?)(?:[ \t]+#+)?[ \t]*$/m.exec(text);
  if (!heading || !repeats(words(heading[1]))) return text;
  return (text.slice(0, heading.index) + text.slice(heading.index + heading[0].length)).trim();
}

// specOf is the text of job's spec to show under its title, from the file's.
export const specOf = (job, text) => untitled(bodyOf(text), (heading) => [words(job.title), words(titleOf(job))].includes(heading));

// ticketTextOf is the text of a ticket to show under its title, from the file's. Its heading can start
// with the ticket's number: "02 - ".
export function ticketTextOf(ticket, text) {
  const number = ticket.id.split("/").at(-1), title = words(ticket.title);
  return untitled(bodyOf(text), (heading) => heading === title
    || (heading.startsWith(number) && heading.slice(number.length).replace(/^\s*[-–—:.]\s*/, "") === title));
}

// outcomeOf is what a command said: {ok, text}.
export function outcomeOf(result) {
  const ok = result.code === 0;
  const said = [result.stdout, result.stderr].map((s) => String(s ?? "").trim());
  if (ok) return { ok, text: said.filter(Boolean).join("\n") };
  return { ok, text: said[1] || said[0] || `rotor exited with ${result.code}` };
}
