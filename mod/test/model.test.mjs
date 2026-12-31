import assert from "node:assert/strict";
import { test } from "node:test";
import { loadBoard, noticesOf, placeOf, rowsOf, titleOf, toneColor } from "../rotor/model.js";
import { board, FOLDER, here, job, printed, refused } from "./board.js";

const place = (folders = [FOLDER], machine = null) => ({ folders, machine });

test("a row for each job, under its section's heading and count", () => {
  const rows = rowsOf(board({
    "needs-you": [job("00001", { callout: { text: "which one?", on: "00001/02", actions: [] }, held: { text: "hidden by the callout" }, state: { text: "needs input", tone: "waiting" } })],
    running: [job("00002", { state: { text: "working", tone: "working", stale: true } })],
    queued: [job("00003", { held: { text: "waits for a slot", stale: false } }), job("00004", { held: { text: "paused", stale: true } })],
    drafts: [job("00005")],
    done: 7,
  }));
  assert.deepEqual(rows, [
    { type: "section", id: "needs-you", title: "Needs you", count: 1 },
    { type: "job", id: "00001", title: "Title of 00001", state: "needs input", tone: "waiting", note: "which one?", noteTone: "warn" },
    { type: "section", id: "running", title: "Running", count: 1 },
    { type: "job", id: "00002", title: "Title of 00002", state: "working (stale)", tone: "working", note: "", noteTone: "muted" },
    { type: "section", id: "queued", title: "Queued", count: 2 },
    { type: "job", id: "00003", title: "Title of 00003", state: "", tone: undefined, note: "waits for a slot", noteTone: "muted" },
    { type: "job", id: "00004", title: "Title of 00004", state: "", tone: undefined, note: "paused (stale)", noteTone: "muted" },
    { type: "section", id: "drafts", title: "Drafts", count: 1 },
    { type: "job", id: "00005", title: "Title of 00005", state: "", tone: undefined, note: "", noteTone: "muted" },
    { type: "section", id: "done", title: "Done", count: 7 },
  ]);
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
  assert.deepEqual(ran, [["rotor", ["-C", FOLDER, "board", "--json"]]]);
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
