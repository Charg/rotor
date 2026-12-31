import assert from "node:assert/strict";
import { test } from "node:test";
import { board, deferred, FOLDER, here, job, printed, refused } from "./board.js";
import { div, mount } from "./host.js";

const running = (...ids) => board({ running: ids.map((id) => job(id, { state: { text: "working", tone: "working", stale: false } })) });

test("the stand-in refuses what the app refuses", () => {
  for (const bad of [null, undefined, true, false, {}]) assert.throws(() => div().child(bad), TypeError);
  assert.throws(() => div().children([div(), null]), TypeError);
  const used = div();
  div().child(used);
  assert.throws(() => div().child(used), /single-use/);
  assert.throws(() => div().text_color(undefined), TypeError);
  assert.throws(() => div().frobnicate(1), TypeError);
});

test("a loaded board draws its sections and jobs", async () => {
  const mod = await mount({ ...here(), exec: () => printed(board({
    "needs-you": [job("00001", { callout: { text: "which one?\nmore", on: null, actions: [] } })],
    running: [job("00002", { state: { text: "working", tone: "working", stale: false } })],
    done: 12,
  })) });
  assert.match(mod.draw().text, /Loading/);
  const tree = await mod.idle();
  assert.match(tree.text, /demo .*Needs you 1 00001 Title of 00001 which one\? Running 1 00002 Title of 00002 working Queued 0 Drafts 0 Done 12/);
  const state = [...tree.find("rotor-job-00002").all()].find((el) => el.nodes[0] === "working");
  assert.equal(state.styles.text_color, "#working");
  assert.deepEqual(mod.app.commands[0], ["rotor", "-C", FOLDER, "board", "--json"]);
});

test("an empty board draws its headings", async () => {
  const mod = await mount({ ...here(), exec: () => printed(board()) });
  assert.match((await mod.idle()).text, /Needs you 0 Running 0 Queued 0 Drafts 0 Done 0/);
});

test("a failed first load draws the message and the fix", async () => {
  const mod = await mount({ ...here(), exec: () => { throw new Error("no such program"); } });
  assert.match((await mod.idle()).text, /rotor can't be run Install rotor .* no such program/);
});

test("a stale reconciler is said on the board", async () => {
  const mod = await mount({ ...here(), exec: () => printed(board({}, { reconciler: { stale: true } })) });
  assert.match((await mod.idle()).text, /Nothing is reconciling/);
});

test("a check runs no command and starts nothing", async () => {
  const mod = await mount({ ...here(), checking: true, window: null });
  assert.match((await mod.settled()).text, /Loading/);
  assert.deepEqual([mod.app.commands, mod.app.timers, mod.app.watches], [[], [], []]);
});

test("a change under the data directory reloads, one load at a time", async () => {
  const mod = await mount({ ...here(), exec: () => printed(running("00001")) });
  await mod.idle();
  assert.deepEqual(mod.app.watches.map((w) => w.path), ["/data"]);

  const loads = [];
  mod.app.exec = () => { const load = deferred(); loads.push(load); return load.promise; };
  await mod.changed();
  assert.equal(loads.length, 1);
  // Three more changes during that load are one load after it.
  await mod.changed();
  await mod.tick();
  await mod.changed();
  assert.equal(loads.length, 1);
  loads[0].resolve(printed(running("00001", "00002")));
  await mod.settled();
  assert.equal(loads.length, 1);
  await mod.wake();
  assert.equal(loads.length, 2);
  loads[1].resolve(printed(running("00003")));
  assert.match((await mod.idle()).text, /Running 1 00003/);
  assert.equal(loads.length, 2);
});

test("the timer reloads, and tries a refused watch again", async () => {
  const mod = await mount({ ...here(), watchError: new Error("too many folders"), exec: () => printed(running("00001")) });
  await mod.idle();
  const before = mod.app.commands.length;
  await mod.idle();
  assert.equal(mod.app.commands.length, before, "a refused watch reloads in a loop");
  mod.app.watchError = null;
  await mod.tick();
  await mod.idle();
  assert.ok(mod.app.commands.length > before);
  assert.equal(mod.app.watches.length, 1);
});

test("a failed reload keeps the last list and says it is old", async () => {
  const mod = await mount({ ...here(), exec: () => printed(running("00001")) });
  await mod.idle();
  mod.app.exec = () => refused("boom");
  await mod.changed();
  assert.match((await mod.idle()).text, /couldn't read the project\. This list is old, from .*Running 1 00001/);
  mod.app.exec = () => printed(running("00001"));
  await mod.changed();
  assert.doesNotMatch((await mod.idle()).text, /old/);
});

test("a hidden window pauses loading until it shows again", async () => {
  const mod = await mount({ ...here(), exec: () => printed(running("00001")) });
  await mod.idle();
  const before = mod.app.commands.length;
  mod.app.window = { visible: false };
  await mod.changed();
  await mod.tick();
  await mod.idle();
  assert.equal(mod.app.commands.length, before);
  mod.app.window = { visible: true };
  await mod.idle();
  assert.equal(mod.app.commands.length, before + 1);
});

test("closing it stops the watch, the timer and a load's follow-up", async () => {
  const mod = await mount({ ...here(), exec: () => printed(running("00001")) });
  await mod.idle();
  const before = mod.app.commands.length;
  const load = deferred();
  mod.app.exec = () => load.promise;
  await mod.changed();
  await mod.close();
  load.resolve(printed(running("00002")));
  await mod.tick();
  assert.equal(mod.app.commands.length, before + 1);
  assert.deepEqual(mod.app.watches, []);
});

test("another folder is another list, and a failure there doesn't keep this one", async () => {
  const mod = await mount({ ...here(), exec: () => printed(running("00001")) });
  await mod.idle();
  mod.app.spaces = [{ ...mod.app.spaces[0], machine: "vps" }];
  const text = (await mod.idle()).text;
  assert.match(text, /This space is on vps/);
  assert.doesNotMatch(text, /00001/);
  assert.deepEqual(mod.app.watches, []);
});

test("a load of the folder left behind is dropped", async () => {
  const slow = deferred();
  const mod = await mount({ ...here(), exec: (_c, args) => (args[1] === FOLDER ? slow.promise : printed(running("00002"))) });
  await mod.settled();
  mod.app.panes = [{ ...mod.app.panes[0], cwd: "/code/other" }, mod.app.panes[1]];
  await mod.settled();
  slow.resolve(printed(running("00001")));
  assert.match((await mod.idle()).text, /00002/);
});
