import assert from "node:assert/strict";
import { test } from "node:test";
import { bodyOf, commandOf, detailOf, needsYou, noticeOf, onScreen, outcomeOf } from "../rotor/model.js";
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

test("a spec is shown without its frontmatter", () => {
  assert.equal(bodyOf("---\ntitle: x\n---\n\n# A\n\n---\n\nb\n"), "# A\n\n---\n\nb");
  assert.equal(bodyOf("# A\n"), "# A");
});

test("the detail of a job with a question", async () => {
  const mod = await opened({
    callout: { text: "Which one?", on: "00001/02", actions: ["answer"] }, actions: ["answer", "merge"],
    state: { text: "asks", tone: "warn", stale: false },
    tickets: [{ id: "00001/01", title: "First", status: "done" }, { id: "00001/02", title: "Second", status: "ready" }],
  });
  const tree = mod.draw(), detail = tree.find("rotor-detail");
  assert.match(detail.text, /Title of 00001 asks Needs you Which one\? Raised on ticket 00001\/02 Answer Tickets ☑ 00001\/01 First done ☐ 00001\/02 Second ready Spec # The spec/);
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
