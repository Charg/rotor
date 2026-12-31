import assert from "node:assert/strict";
import { test } from "node:test";
import { headerOf, lasting, loadBoard, noticesOf, paneTitle, placeOf, rowsOf, titleOf, toneColor } from "../rotor/model.js";
import { board, FOLDER, here, job, printed, refused } from "./board.js";

const place = (folders = [FOLDER], machine = null) => ({ folders, machine });

const NOW = Date.parse("2026-01-02T12:00:00Z");
const ago = (minutes) => new Date(NOW - minutes * 60000).toISOString();
const ticket = (id, status) => ({ id, title: `Ticket ${id}`, status, path: `/data/${id}.md` });

test("a row for each job, under its section's heading and count", () => {
  const rows = rowsOf(board({
    "needs-you": [job("00001", { callout: { text: "which one?", on: "00001/02", actions: [] }, held: { text: "hidden by the callout" }, state: { text: "needs input", tone: "waiting" } })],
    running: [job("00002", { state: { text: "working", tone: "working", stale: true } })],
    queued: [job("00003", { held: { text: "waits for a slot", stale: false } }), job("00004", { held: { text: "paused", stale: true } })],
    drafts: [job("00005")],
    done: 7,
  }), NOW);
  assert.deepEqual(rows, [
    { type: "section", id: "needs-you", title: "Needs you", count: 1 },
    { type: "job", id: "00001", title: "Title of 00001", facts: "x", state: "needs input", tone: "waiting", note: "which one?", noteTone: "warn" },
    { type: "section", id: "running", title: "Running", count: 1 },
    { type: "job", id: "00002", title: "Title of 00002", facts: "x", state: "working (stale)", tone: "working", note: "", noteTone: "muted" },
    { type: "section", id: "queued", title: "Queued", count: 2 },
    { type: "job", id: "00003", title: "Title of 00003", facts: "x", state: "", tone: undefined, note: "waits for a slot", noteTone: "muted" },
    { type: "job", id: "00004", title: "Title of 00004", facts: "x", state: "", tone: undefined, note: "paused (stale)", noteTone: "muted" },
    { type: "section", id: "drafts", title: "Drafts", count: 1 },
    { type: "job", id: "00005", title: "Title of 00005", facts: "x", state: "", tone: undefined, note: "", noteTone: "muted" },
    { type: "section", id: "done", title: "Done", count: 7, open: false },
  ]);
});

test("a row's second line: the status, tickets done, time in it and PR, each when there is one", () => {
  const facts = (more) => rowsOf(board({ running: [job("00001", { status: "merging", ...more })] }), NOW)[1].facts;
  const tickets = [ticket("00001/01", "done"), ticket("00001/02", "ready"), ticket("00001/03", "done")];
  assert.equal(facts({ tickets, since: ago(125), pr_status: { name: "#7", text: "checks running" } }), "merging · 2/3 tickets · 2h · #7");
  assert.equal(facts({ tickets }), "merging · 2/3 tickets");
  assert.equal(facts({ since: ago(5), pr_status: { name: "#7" } }), "merging · 5m · #7");
  assert.equal(facts({ since: null }), "merging");
});

test("how long ago a time was", () => {
  const got = [-3, 0, 1, 59, 60, 47 * 60 + 59, 48 * 60].map((m) => lasting(ago(m), NOW));
  assert.deepEqual(got, ["<1m", "<1m", "1m", "59m", "1h", "47h", "2d"]);
  assert.deepEqual([undefined, null, "", "soon"].map((since) => lasting(since, NOW)), ["", "", "", ""]);
});

test("a section without jobs is left out, and a board with nothing active says so", () => {
  const list = (jobs) => rowsOf(board(jobs), NOW).map((r) => r.id ?? r.text);
  assert.deepEqual(list({ queued: [job("00001")] }), ["queued", "00001"]);
  assert.deepEqual(list({ queued: [job("00001")], done: 3 }), ["queued", "00001", "done"]);
  for (const jobs of [{}, { done: 3 }]) {
    const rows = list(jobs);
    assert.match(rows[0], /^No active jobs/);
    assert.deepEqual(rows.slice(1), jobs.done ? ["done"] : []);
  }
});

test("Done open: the 20 done last, newest first, then all", () => {
  // The later the serial, the longer ago it was done; the last two have no time.
  const jobs = Array.from({ length: 25 }, (_, i) => job(String(i + 1).padStart(5, "0"), i < 23 ? { since: ago(i * 60) } : {}));
  const doc = board({ done: [...jobs].reverse() });
  const open = rowsOf(doc, NOW, { open: true });
  assert.deepEqual(open.slice(1, 4).map((r) => r.id), ["done", "00001", "00002"]);
  assert.equal(open.filter((r) => r.type === "job").length, 20);
  assert.deepEqual(open.at(-1), { type: "more", id: "done-more", text: "Show 5 more" });
  const rest = rowsOf(doc, NOW, { open: true, rest: true });
  assert.equal(rest.filter((r) => r.type === "job").length, 25);
  assert.deepEqual(rest.slice(-3).map((r) => r.id), ["00023", "00025", "00024"]);
  assert.deepEqual(rowsOf(doc, NOW).filter((r) => r.type === "job"), [], "closed, it lists them");
  assert.match(rowsOf(board({ done: 3 }), NOW, { open: true }).at(-1).text, /Loading/);
});

test("a spike's conclusion has a line of its own", () => {
  const [, , row] = rowsOf(board({ done: [job("00001", { state: { kind: "conclusion", text: "A long one.", tone: "muted" } })] }), NOW, { open: true });
  assert.deepEqual([row.state, row.note, row.noteTone], ["", "A long one.", "muted"]);
});

test("sections come from the document, known or not", () => {
  const doc = board();
  doc.sections = [{ id: "later", title: "Later", count: 1, jobs: [job("00009")] }];
  assert.deepEqual(rowsOf(doc).map((r) => r.title), ["Later", "Title of 00009"]);
});

test("a title keeps what isn't its heading's prefix", () => {
  assert.equal(titleOf(job("00001", { title: "Plain - title" })), "Plain - title");
});

test("a tone is a theme colour, an unknown one the text's", () => {
  const theme = { ansi1: "red", working: "blue", foreground: "white" };
  assert.deepEqual(["bad", "working", "sparkling", undefined].map((tone) => toneColor(theme, tone)), ["red", "blue", "white", "white"]);
});

test("it runs rotor board --json in the folder", async () => {
  const ran = [];
  const doc = board({ done: 1 });
  const got = await loadBoard(async (...args) => { ran.push(args.slice(0, 2)); return printed(doc); }, place());
  assert.deepEqual(got, { folder: FOLDER, doc });
  await loadBoard(async (...args) => { ran.push(args.slice(0, 2)); return printed(doc); }, place(), true);
  assert.deepEqual(ran, [["rotor", ["-C", FOLDER, "board", "--json"]], ["rotor", ["-C", FOLDER, "board", "--json", "--all"]]]);
});

for (const [name, answer, kind, words] of [
  ["rotor isn't on PATH", () => { throw new Error("cannot start rotor: program not found"); }, "missing", /can't be run.*PATH/],
  ["rotor hangs", () => { throw new Error("rotor took longer than 20s"); }, "failed", /too long.*rotor doctor/],
  ["rotor has no board --json", () => refused("unknown flag: --json"), "old", /too old.*Update rotor/],
  ["rotor has no board command", () => refused('unknown command "board" for "rotor"'), "old", /too old.*Update rotor/],
  ["a newer schema", () => printed(board({ done: 1 }, { schema: 2 })), "newer", /newer.*rotor mod install/],
  ["no schema", () => printed({}), "newer", /rotor mod install/],
  ["not a repository", () => refused("not inside a git repository: fatal: not a git repository"), "no-project", /isn't a rotor project.*rotor init/],
  ["a repository without rotor", () => printed(board({}, { reconciler: null })), "unused", /No rotor project.*rotor init/],
  ["not JSON", () => ({ code: 0, stdout: "hello", stderr: "" }), "failed", /can't be read/],
  ["any other error", () => refused("rotor.toml:3:1: bad"), "failed", /couldn't read the project.*rotor doctor/],
]) {
  test(`message: ${name}`, async () => {
    const { failure, doc } = await loadBoard(async () => answer(), place());
    assert.equal(doc, undefined);
    assert.equal(failure.kind, kind);
    assert.match(`${failure.title}. ${failure.fix}`, words);
  });
}

test("message: rotor's own words are kept", async () => {
  const { failure } = await loadBoard(async () => refused("rotor.toml:3:1: bad"), place());
  assert.equal(failure.detail, "rotor: rotor.toml:3:1: bad");
});

test("message: a space on another machine, without running anything", async () => {
  const { failure } = await loadBoard(() => assert.fail("ran a command"), place([], "vps"));
  assert.equal(failure.kind, "remote");
  assert.match(failure.title, /vps/);
});

test("message: a space without a folder", async () => {
  const { failure } = await loadBoard(() => assert.fail("ran a command"), place([]));
  assert.equal(failure.kind, "no-project");
});

test("the next folder is tried only when one isn't a project", async () => {
  const answers = { "/tmp": refused("not inside a git repository"), "/plain": printed(board({}, { reconciler: null })), [FOLDER]: printed(board()), "/broken": refused("boom") };
  const tried = [];
  const load = (...folders) => loadBoard(async (_c, args) => { tried.push(args[1]); return answers[args[1]]; }, place(folders));
  assert.equal((await load("/tmp", FOLDER)).folder, FOLDER);
  assert.equal((await load("/plain", FOLDER)).folder, FOLDER);
  assert.equal((await load("/plain", "/tmp")).failure.kind, "unused");
  tried.length = 0;
  assert.equal((await load("/broken", FOLDER)).failure.kind, "failed");
  assert.deepEqual(tried, ["/broken"]);
});

test("the place is the space the mod's pane is in, not the shown one", () => {
  const { spaces, panes } = here();
  assert.deepEqual(placeOf({}, spaces, panes, null), { folders: [FOLDER], machine: null, pin: "s1" });
  const other = { id: "s2", active: true, machine: null, folder: "/other", tabs: [] };
  const away = [{ ...spaces[0], active: false }, other];
  assert.deepEqual(placeOf({}, away, panes, "s1"), { folders: [FOLDER], machine: null, pin: "s1" });
  // Docked in the layout, it has no pane: the shown space.
  assert.deepEqual(placeOf({}, away, panes.slice(0, 1), null), { folders: ["/other"], machine: null, pin: null });
});

test("a space is where its first terminal is, then where it was made", () => {
  const { spaces, panes } = here();
  panes[0].cwd = "/tmp";
  assert.deepEqual(placeOf({}, spaces, panes, null).folders, ["/tmp", FOLDER]);
  assert.deepEqual(placeOf({}, spaces, panes.slice(1), null).folders, [FOLDER]);
  assert.deepEqual(placeOf({}, [], [], null).folders, []);
});

test("the folder prop fixes the folder, and another machine's space has none", () => {
  const { spaces, panes } = here();
  spaces[0].machine = "vps";
  assert.deepEqual(placeOf({}, spaces, panes, null), { folders: [], machine: "vps", pin: "s1" });
  assert.deepEqual(placeOf({ folder: "/fixed" }, spaces, panes, null), { folders: ["/fixed"], machine: null, pin: "s1" });
});

test("the header: the reconciler's state, the first of those that hold", () => {
  const down = { reconciler: { stale: true } }, paused = { paused: { by: "chris" } }, limited = { limited: { text: "usage limit" } };
  for (const [more, text, tone] of [
    [{}, "running", "good"], [down, "not running", "bad"], [{ reconciler: null }, "not running", "bad"], [paused, "paused", "warn"], [limited, "limited", "warn"],
    [{ ...down, ...paused }, "not running", "bad"], [{ ...down, ...limited }, "not running", "bad"], [{ ...paused, ...limited }, "paused", "warn"],
  ]) assert.deepEqual(headerOf(board({}, more)).state, { text, tone }, JSON.stringify(more));
});

test("the header: open concerns when there are any, the version, and the project unless the pane is called it", () => {
  assert.deepEqual([undefined, 0, 1, 12].map((open_concerns) => headerOf(board({}, { open_concerns })).concerns), ["", "", "1 open concern", "12 open concerns"]);
  assert.equal(headerOf(board()).version, "rotor 1.2.3");
  assert.deepEqual([null, "rotor", "demo"].map((title) => headerOf(board(), title).project), ["demo", "demo", ""]);
});

test("the pane's title is its name or the mod's, when it is known which pane this is", () => {
  const { spaces, panes } = here();
  const title = (...mods) => paneTitle(spaces, [panes[0], ...mods.map((m) => ({ ...panes[1], title: "rotor", name: null, ...m }))], "s1");
  assert.equal(title({}), "rotor");
  assert.equal(title({ name: "demo" }), "demo");
  assert.equal(title({}, { tab: "a" }), "rotor");
  assert.equal(title({}, { tab: "a", name: "demo" }), null);
  // One in another space is another copy.
  assert.equal(title({}, { tab: "z", name: "demo" }), "rotor");
  assert.equal(title(), null);
  assert.equal(paneTitle(spaces, panes, null), null);
});

test("notices: none on a good board, and one for each thing wrong", () => {
  assert.deepEqual(noticesOf(board(), null, 0), []);
  const texts = (doc, failure) => noticesOf(doc, failure, 0).map((n) => n.text).join("\n");
  assert.match(texts(board({}, { reconciler: { stale: true } })), /Nothing is reconciling.*board's tab/);
  assert.match(texts(board({}, { reconciler: null })), /Nothing is reconciling/);
  assert.match(texts(board({}, { core: "down" })), /herdr-core/);
  assert.match(texts(board({}, { paused: { by: "chris" } })), /Paused by chris/);
  assert.match(texts(board({}, { limited: { text: "usage limit" } })), /usage limit/);
  assert.match(texts(board({}, { problems: ["bad spec"] })), /bad spec/);
  assert.match(texts(board(), { title: "It broke", fix: "Mend it." }), /It broke\. This list is old, from \d\d:\d\d\. Mend it\./);
});
