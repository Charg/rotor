import assert from "node:assert/strict";
import { test } from "node:test";
import { commandOf, detailOf, needsYou, noticeOf, onScreen, outcomeOf, specOf, ticketTextOf } from "../rotor/model.js";
import { board, deferred, FOLDER, here, job, printed, refused } from "./board.js";
import { mount } from "./host.js";

const NASTY = "- it's \"quoted\" $HOME `x`\nand --force";
const said = (stdout) => ({ code: 0, stdout, stderr: "" });

// opened is the mod with one job in a section, its detail shown. mod.reply answers the job commands,
// mod.jobs is what the next load lists, mod.ran the job commands run.
async function opened(more = {}, options = {}) {
  const given = { jobs: { running: [job("00001", more)] }, reply: () => said("") };
  const mod = await mount({
    ...here(), files: { "/data/jobs/job-00001/spec.md": "---\ntitle: x\n---\n\n# The spec\n" },
    exec: (_command, args) => (args[2] === "board" ? printed(board(given.jobs)) : given.reply(args)), ...options,
  });
  Object.assign(mod, { given, ran: () => mod.app.commands.filter((c) => c[3] === "job") });
  await mod.idle();
  await mod.click("rotor-job-00001");
  return mod;
}

test("each action's exact arguments", () => {
  assert.deepEqual(commandOf("focus", FOLDER, "00001"), ["-C", FOLDER, "job", "focus", "00001"]);
  assert.deepEqual(commandOf("answer", FOLDER, "00001", NASTY), ["-C", FOLDER, "job", "answer", "00001", "--", NASTY]);
  assert.deepEqual(commandOf("tell", FOLDER, "00001", NASTY), ["-C", FOLDER, "job", "tell", "00001", "--", NASTY]);
  assert.deepEqual(commandOf("ready", FOLDER, "00001"), ["-C", FOLDER, "job", "ready", "00001"]);
  assert.deepEqual(commandOf("retry", FOLDER, "00001"), ["-C", FOLDER, "job", "retry", "00001"]);
});

test("an action this mod doesn't know has no button", () => {
  const { buttons } = detailOf(job("00001", { actions: ["merge", "focus", "constructor", "open-pr"] }));
  assert.deepEqual(buttons, [{ name: "focus", label: "Show worker" }, { name: "open-pr", label: "Open PR" }]);
});

test("what a command said", () => {
  assert.deepEqual(outcomeOf(said("done\n")), { ok: true, text: "done" });
  assert.deepEqual(outcomeOf({ code: 1, stdout: "half", stderr: "rotor: boom\n" }), { ok: false, text: "rotor: boom" });
  assert.deepEqual(outcomeOf({ code: 2, stdout: "", stderr: "" }), { ok: false, text: "rotor exited with 2" });
});

test("a spec is shown without its frontmatter, and without a first heading that repeats the title", () => {
  const given = job("00001"), shown = (text) => specOf(given, text);
  assert.equal(shown("---\ntitle: x\n---\n\n# A\n\n---\n\nb\n"), "# A\n\n---\n\nb");
  assert.equal(shown("---\ntitle: x\n---\n# job-00001 - Title of 00001\n\n## Problem\n\nb\n"), "## Problem\n\nb");
  assert.equal(shown("---\r\ntitle: x\r\n---\r\n# Title of 00001 #\r\n\r\nb"), "b");
  assert.equal(shown("# Title of 00001 and more\nb"), "# Title of 00001 and more\nb");
  assert.equal(shown("# Other\n\n# Title of 00001\nb"), "# Other\n\n# Title of 00001\nb", "a later heading was dropped");
  assert.equal(shown("Title of 00001"), "Title of 00001");
});

test("a ticket's heading can have its number before the title", () => {
  const shown = (text) => ticketTextOf({ id: "00001/02", title: "Second: it" }, text);
  for (const heading of ["# 02 - Second: it", "# Second: it", "## 02: Second:  it"]) assert.equal(shown(`${heading}\n\nDo it.`), "Do it.");
  for (const heading of ["# 03 - Second: it", "# 02 - Third", "# 02"]) assert.equal(shown(`${heading}\n\nDo it.`), `${heading}\n\nDo it.`);
});

test("the status line: the status, the state and the time in it", () => {
  const now = Date.parse("2026-01-02T12:00:00Z");
  const stage = (status, state, since) => detailOf(job("00001", { status, state: state && { tone: "working", ...state }, since }), now).stage;
  assert.deepEqual(stage("in-progress", { text: "working" }, "2026-01-02T09:00:00Z"), { text: "in-progress · working", tone: "working", time: "3h" });
  assert.deepEqual(stage("draft", null), { text: "draft", tone: undefined, time: "" });
  assert.equal(stage("in-progress", { text: "working", stale: true }).text, "in-progress · working (stale)");
  // Not twice.
  assert.equal(stage("failed", { text: "failed" }).text, "failed");
  assert.equal(stage("needs-input", { text: "needs input" }).text, "needs input");
  assert.equal(stage("superseded", { text: "superseded by 00002" }).text, "superseded by 00002");
  assert.equal(stage("review", { text: "reviewing" }).text, "review · reviewing");
});

test("the detail of a job with a question", async () => {
  const mod = await opened({
    callout: { text: "Which one?", on: "00001/02", actions: ["answer"] }, actions: ["answer", "merge"],
    state: { text: "asks", tone: "warn", stale: false },
    status: "needs-input", since: new Date(Date.now() - 5 * 60000).toISOString(),
    tickets: [{ id: "00001/01", title: "First", status: "done" }, { id: "00001/02", title: "Second", status: "ready" }, { id: "00001/03", title: "Third", status: "draft" }],
  });
  const tree = mod.draw(), detail = tree.find("rotor-detail");
  assert.match(detail.text, /Title of 00001 needs-input · asks for 5m Needs you Which one\? Raised on ticket 00001\/02 Answer Tickets ▸ ☑ 00001\/01 First ▸ ☐ 00001\/02 Second ▸ ☐ 00001\/03 Third draft Spec # The spec/);
  assert.equal(detail.find("rotor-act-merge"), undefined);
  assert.equal(detail.find("rotor-spec-00001").styles.selectable, true);
  assert.ok(tree.find("rotor-jobs"), "the list goes away beside a detail");
});

test("the detail of a job with a PR opens it", async () => {
  const mod = await opened({ pr: "https://x/7", actions: ["open-pr"], held: { text: "waits for CI", stale: false }, pr_status: { name: "#7", url: "https://x/7", text: "checks running", tone: "working", auto_merge: true, stale: true } });
  assert.match(mod.draw().find("rotor-detail").text, /On hold waits for CI Open PR PR #7 · checks running · auto-merge \(stale\)/);
  await mod.click("rotor-act-open-pr");
  assert.deepEqual(mod.app.urls, ["https://x/7"]);
  assert.deepEqual(mod.ran(), []);
});

test("the detail of a job with no tickets, and a spec that is gone", async () => {
  const mod = await opened({}, { files: {} });
  const { text } = mod.draw().find("rotor-detail");
  assert.doesNotMatch(text, /Tickets/);
  assert.match(text, /The spec isn't there/);
});

// ticketed is the detail of a job with two tickets and their files.
async function ticketed(options = {}) {
  const tickets = ["01", "02"].map((n) => ({ id: `00001/${n}`, title: `Ticket ${n}`, status: "ready", path: `/data/${n}.md` }));
  return opened({ tickets }, { files: {
    "/data/jobs/job-00001/spec.md": "# job-00001 - Title of 00001\n\nWhy.",
    "/data/01.md": "---\nstatus: ready\n---\n# 01 - Ticket 01\n\nBuild *it*.", "/data/02.md": "# Another heading\n\nTest it.",
  }, ...options });
}
const textOf = (mod, ticket) => mod.draw().find(`rotor-ticket-text-${ticket}`)?.text;

test("a click opens a ticket's text under it and another closes it", async () => {
  const mod = await ticketed();
  const title = mod.draw().find("rotor-detail").text;
  assert.equal(title.split("Title of 00001").length, 2, "the title is there twice");
  assert.equal(textOf(mod, "00001/01"), undefined);
  await mod.click("rotor-ticket-00001/01");
  assert.equal(textOf(mod, "00001/01"), "Build *it*.");
  assert.equal(mod.draw().find("rotor-ticket-text-00001/01").styles.selectable, true);
  assert.match(mod.draw().find("rotor-detail").text, /▾ ☐ 00001\/01 Ticket 01 Build \*it\*\. ▸ ☐ 00001\/02 Ticket 02 Spec Why\./);
  await mod.click("rotor-ticket-00001/02");
  assert.equal(textOf(mod, "00001/02"), "# Another heading\n\nTest it.");
  await mod.click("rotor-ticket-00001/01");
  assert.equal(textOf(mod, "00001/01"), undefined);
  assert.ok(textOf(mod, "00001/02"));
});

test("an open ticket is read again when the board reloads", async () => {
  const mod = await ticketed();
  await mod.click("rotor-ticket-00001/01");
  mod.app.files["/data/01.md"] = "# 01 - Ticket 01\n\nBuild that.";
  assert.equal(textOf(mod, "00001/01"), "Build *it*.");
  await mod.changed();
  await mod.idle();
  assert.equal(textOf(mod, "00001/01"), "Build that.");
  // One the job no longer has is closed.
  mod.given.jobs = { running: [job("00001")] };
  await mod.changed();
  await mod.idle();
  assert.equal(mod.view.tickets.size, 0);
});

test("a ticket that can't be read says so under it, and only there", async () => {
  const mod = await ticketed();
  mod.app.files["/data/01.md"] = new Error("permission denied");
  await mod.click("rotor-ticket-00001/01");
  await mod.click("rotor-ticket-00001/02");
  const { text } = mod.draw().find("rotor-detail");
  assert.match(text, /Ticket 01 The ticket can't be read: permission denied ▾ ☐ 00001\/02 Ticket 02 # Another heading\s+Test it\. Spec Why\./);
  assert.equal(text.split("can't be read").length, 2);
  delete mod.app.files["/data/02.md"];
  await mod.changed();
  await mod.idle();
  assert.match(mod.draw().find("rotor-detail").text, /Ticket 02 The ticket isn't there any more\./);
});

test("another job doesn't show the texts of the job before it, also when they are read late", async () => {
  const mod = await ticketed();
  mod.given.jobs = { running: [mod.view.job, job("00002")] };
  await mod.changed();
  await mod.idle();
  const slow = deferred(), read = mod.app.files["/data/01.md"];
  mod.app.files["/data/01.md"] = slow.promise;
  await mod.click("rotor-ticket-00001/01");
  assert.match(mod.draw().find("rotor-detail").text, /Reading the ticket…/);
  await mod.click("rotor-job-00002");
  slow.resolve(read);
  await mod.idle();
  assert.doesNotMatch(mod.draw().find("rotor-detail").text, /Build/);
  // Nor when the first job is shown again: its tickets are closed.
  await mod.click("rotor-job-00001");
  assert.equal(textOf(mod, "00001/01"), undefined);
  // An older read doesn't replace a newer one.
  const older = deferred();
  mod.app.files["/data/01.md"] = older.promise;
  await mod.click("rotor-ticket-00001/01");
  mod.app.files["/data/01.md"] = "Newer.";
  await mod.changed();
  await mod.idle();
  older.resolve("Older.");
  await mod.idle();
  assert.equal(textOf(mod, "00001/01"), "Newer.");
});

test("tickets open from the keyboard, beside the list and in its place", async () => {
  const mod = await ticketed();
  const press = async (name, ...keys) => { for (const key of keys) await mod.key(name, key); };
  // Beside the list, right goes to them and left comes back.
  await press("rotor-jobs", "right");
  assert.equal(mod.view.detailHandle.is_focused(), true);
  await press("rotor-detail", "down", "down", "enter");
  assert.match(textOf(mod, "00001/02"), /Test it/);
  const drawn = mod.draw().find("rotor-detail-body").nodes;
  assert.ok(drawn[mod.view.detailScroll.scrolled].find("rotor-ticket-00001/02"), "it scrolls to another row");
  await press("rotor-detail", "enter");
  assert.equal(textOf(mod, "00001/02"), undefined);
  await press("rotor-detail", "left");
  assert.equal(mod.view.handle.is_focused(), true);
  // In its place, the detail has the keyboard.
  await press("rotor-jobs", "right");
  mod.draw().handlers.on_size_change({ width: 300, height: 500 }, { notify() {} });
  assert.equal(mod.view.handle.is_focused(), true);
  await press("rotor-detail", "up", "enter");
  assert.equal(textOf(mod, "00001/01"), "Build *it*.");
  await press("rotor-detail", "escape");
  assert.ok(mod.draw().find("rotor-jobs"));
});

test("keys typed in the text field don't move or open tickets", async () => {
  const mod = await opened({ actions: ["tell"], tickets: [{ id: "00001/01", title: "T", status: "ready", path: "/data/01.md" }] });
  await mod.key("rotor-jobs", "right");
  await mod.click("rotor-act-tell");
  for (const key of ["down", "enter"]) await mod.key("rotor-detail", key);
  assert.equal(mod.view.tickets.size, 0);
});

test("narrow, the detail is in place of the list", async () => {
  const mod = await opened({}, { settings: { zoom: 2 } });
  const width = (px) => mod.draw().handlers.on_size_change({ width: px, height: 500 }, { notify() {} });
  width(1200);
  assert.equal(mod.draw().find("rotor-jobs"), undefined);
  await mod.key("rotor-detail", "escape");
  assert.ok(mod.draw().find("rotor-jobs"));
  assert.equal(mod.draw().find("rotor-detail"), undefined);
  await mod.click("rotor-job-00001");
  width(1600);
  assert.ok(mod.draw().find("rotor-jobs") && mod.draw().find("rotor-detail"));
});

test("arrow keys and enter open a job", async () => {
  const mod = await mount({ ...here(), exec: () => printed(board({ running: [job("00001")], drafts: [job("00002")] })) });
  await mod.idle();
  for (const key of ["down", "down", "down", "enter"]) await mod.key("rotor-jobs", key);
  assert.match(mod.draw().find("rotor-detail").text, /Title of 00002/);
  assert.equal(mod.view.scroll.scrolled, 3);
  await mod.key("rotor-jobs", "up");
  await mod.key("rotor-jobs", "enter");
  assert.match(mod.draw().find("rotor-detail").text, /Title of 00001/);
});

test("an answer is typed, sent as it is and cleared once taken", async () => {
  const mod = await opened({ actions: ["answer"] });
  await mod.click("rotor-act-answer");
  assert.equal(mod.view.text.focused, true);
  await mod.click("rotor-send");
  assert.deepEqual(mod.ran(), [], "an empty answer was sent");
  mod.view.text.type(NASTY);
  mod.given.reply = () => said("answered 00001");
  const loads = mod.app.commands.length;
  await mod.click("rotor-send");
  assert.deepEqual(mod.ran(), [["rotor", "-C", FOLDER, "job", "answer", "00001", "--", NASTY]]);
  const tree = await mod.idle();
  assert.match(tree.text, /answered 00001/);
  assert.equal(tree.find("rotor-field"), undefined);
  assert.ok(mod.app.commands.length > loads + 1, "the list wasn't loaded again");
  await mod.click("rotor-act-answer");
  assert.equal(mod.view.text.value(), "");
});

test("a failed command keeps the text and says why", async () => {
  const mod = await opened({ actions: ["tell"] });
  await mod.click("rotor-act-tell");
  mod.view.text.type(NASTY);
  mod.given.reply = () => refused("no worker");
  await mod.click("rotor-send");
  const tree = await mod.idle();
  assert.match(tree.text, /rotor: no worker/);
  assert.ok(tree.find("rotor-field"));
  assert.equal(mod.view.text.value(), NASTY);
  // It is still there after a look at the list, and gone after Cancel.
  await mod.key("rotor-jobs", "escape");
  await mod.click("rotor-job-00001");
  await mod.click("rotor-act-tell");
  assert.equal(mod.view.text.value(), NASTY);
  await mod.click("rotor-cancel");
  assert.equal(mod.draw().find("rotor-field"), undefined);
  await mod.click("rotor-act-tell");
  assert.equal(mod.view.text.value(), "");
});

test("a command that can't start is said", async () => {
  const mod = await opened({ actions: ["focus"] });
  mod.given.reply = () => { throw new Error("took longer than 120s"); };
  await mod.click("rotor-act-focus");
  assert.match((await mod.idle()).text, /rotor can't be run: took longer/);
});

test("a second click while a command runs does nothing", async () => {
  const mod = await opened({ actions: ["focus", "tell"] });
  const slow = deferred();
  mod.given.reply = () => slow.promise;
  const button = mod.draw().find("rotor-act-focus");
  await mod.click("rotor-act-focus");
  assert.equal(mod.draw().find("rotor-act-focus").styles.disabled, true);
  assert.equal(mod.draw().find("rotor-act-tell").styles.disabled, false);
  await mod.click("rotor-act-focus");
  // Even one that was on its way before the button was drawn disabled.
  button.handlers.on_click({}, { notify() {}, spawn: () => assert.fail("ran twice") });
  assert.equal(mod.ran().length, 1);
  slow.resolve(said("shown"));
  assert.equal((await mod.idle()).find("rotor-act-focus").styles.disabled, false);
});

for (const action of ["ready", "retry"]) {
  test(`${action} asks first`, async () => {
    const mod = await opened({ actions: [action] });
    await mod.click(`rotor-act-${action}`);
    assert.match(mod.draw().text, /rotor then starts an agent/);
    await mod.click("rotor-cancel");
    assert.equal(mod.draw().find("rotor-confirm"), undefined);
    assert.deepEqual(mod.ran(), []);
    await mod.click(`rotor-act-${action}`);
    await mod.click("rotor-confirm");
    assert.deepEqual(mod.ran(), [["rotor", "-C", FOLDER, "job", action, "00001"]]);
    assert.equal(mod.draw().find("rotor-confirm"), undefined);
  });
}

test("a question goes when the job no longer offers its action", async () => {
  const mod = await opened({ actions: ["ready"] });
  await mod.click("rotor-act-ready");
  mod.given.jobs = { running: [job("00001", { actions: ["focus"] })] };
  await mod.changed();
  assert.equal((await mod.idle()).find("rotor-confirm"), undefined);
});

test("a shown job that leaves the list stays, without actions", async () => {
  const mod = await opened({ actions: ["focus"] });
  mod.given.jobs = { done: 1 };
  await mod.changed();
  const tree = await mod.idle();
  assert.match(tree.find("rotor-detail").text, /no longer on the list/);
  assert.equal(tree.find("rotor-act-focus"), undefined);
});

test("a notification for a job that starts to need a person, once", async () => {
  const waiting = (id) => job(id, { callout: { text: "Which one?\nmore", on: null, actions: [] } });
  const mod = await opened();
  mod.given.jobs = { "needs-you": [waiting("00001")] };
  await mod.changed();
  await mod.idle();
  assert.deepEqual(mod.app.notices, [{
    title: "00001 needs you", body: "Title of 00001: Which one?", level: "warning", action: { name: "rotor.show-demo-00001" },
  }]);
  await mod.changed();
  await mod.idle();
  assert.equal(mod.app.notices.length, 1, "told again while it stays");
  mod.given.jobs = { running: [job("00001")] };
  await mod.changed();
  await mod.idle();
  mod.given.jobs = { "needs-you": [waiting("00001")] };
  await mod.changed();
  await mod.idle();
  assert.equal(mod.app.notices.length, 2);
});

test("no notification for what needed a person at the first load", async () => {
  const mod = await mount({ ...here(), exec: () => printed(board({ "needs-you": [job("00001")] })) });
  await mod.idle();
  await mod.changed();
  await mod.idle();
  assert.deepEqual(mod.app.notices, []);
});

test("clicking a notification shows the job", async () => {
  const mod = await mount({ ...here(), exec: () => printed(board({ "needs-you": [job("00001")] })) });
  await mod.idle();
  await mod.command("show-other-00001");
  assert.equal(mod.draw().find("rotor-detail"), undefined);
  await mod.command("show-demo-00001");
  assert.match(mod.draw().find("rotor-detail").text, /Title of 00001/);
});

test("a click opens a tab on the job when the mod isn't on screen", async () => {
  const { spaces, panes } = here();
  assert.equal(onScreen(spaces, panes, "s1"), true);
  assert.equal(onScreen([{ ...spaces[0], active: false }], panes, "s1"), false);
  assert.equal(onScreen([{ ...spaces[0], tabs: [{ id: "a", active: true }, { id: "b", active: false }] }], panes, "s1"), false);
  assert.equal(onScreen(spaces, [], null), true);
  const props = { folder: FOLDER, job: "00001" };
  assert.deepEqual(noticeOf(job("00001"), { project: "demo", folder: FOLDER, space: "s1", onScreen: false }).action, {
    name: "tab.new", args: { name: "rotor 00001", mod: "rotor", space: "s1", props },
  });
  // That tab shows the job, and leaves notifying to the first one.
  let jobs = { "needs-you": [job("00001")] };
  const mod = await mount({ ...here(), props, exec: () => printed(board(jobs)) });
  assert.match((await mod.idle()).find("rotor-detail").text, /Title of 00001/);
  jobs = { "needs-you": [job("00001"), job("00002")] };
  await mod.changed();
  await mod.idle();
  assert.deepEqual(mod.app.notices, []);
});

test("the needs-you section is the document's", () => {
  assert.deepEqual(needsYou({ sections: [] }), []);
});
