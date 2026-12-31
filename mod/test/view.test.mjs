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
  assert.match(tree.text, /^running demo  rotor 1\.2\.3 Needs you 1 00001 Title of 00001 x which one\? Running 1 00002 Title of 00002 working x ▸ Done 12\s*$/);
  const state = [...tree.find("rotor-job-00002").all()].find((el) => el.nodes[0] === "working");
  assert.equal(state.styles.text_color, "#working");
  assert.deepEqual(mod.app.commands[0], ["rotor", "-C", FOLDER, "board", "--json"]);
});

test("the header leaves out a project the pane is named after, and counts concerns", async () => {
  const place = here();
  Object.assign(place.panes[1], { title: "rotor", name: null });
  const mod = await mount({ ...place, exec: () => printed(board({}, { open_concerns: 2, paused: { by: "chris" }, project: "rotor" })) });
  assert.match((await mod.idle()).text, /^paused 2 open concerns  rotor 1\.2\.3 Paused by chris/);
  mod.app.panes = [place.panes[0], { ...place.panes[1], name: "board" }];
  assert.match(mod.draw().text, /^paused 2 open concerns rotor  rotor 1\.2\.3/);
});

test("an empty board draws one line and no headings", async () => {
  const mod = await mount({ ...here(), exec: () => printed(board()) });
  const { text } = await mod.idle();
  assert.match(text, /No active jobs/);
  assert.doesNotMatch(text, /Needs you \d|Running|Queued|Drafts|Done/);
});

test("a row's state is right after its title, with nothing stretching between them", async () => {
  const mod = await mount({ ...here(), exec: () => printed(running("00001")) });
  const row = (await mod.idle()).find("rotor-job-00001"), line = row.nodes[0].nodes;
  const at = line.findIndex((el) => el.text === "Title of 00001");
  assert.equal(line[at + 1].text, "working");
  assert.equal(at + 2, line.length);
  assert.ok(line.every((el) => !el.styles.flex_1), "something in the row grows");
  // The title is what gives way.
  assert.deepEqual([line[at].styles.flex_initial, line[at].styles.min_w, line[at].styles.truncate], [true, 0, true]);
  assert.equal(line[at + 1].styles.flex_none, true);
});

const LIST = ["rotor", "-C", FOLDER, "board", "--json"];

// finished is a mod whose board has 25 done jobs, listed only with --all as rotor does.
async function finished() {
  const jobs = Array.from({ length: 25 }, (_, i) => job(String(i + 1).padStart(5, "0"), { since: new Date(i * 60000).toISOString() }));
  const mod = await mount({ ...here(), exec: (_c, args) => printed(board({ running: [job("00099")], done: args.includes("--all") ? jobs : 25 })) });
  await mod.idle();
  return mod;
}
const listed = (tree) => [...tree.all()].filter((el) => /^rotor-job-/.test(el.name)).map((el) => el.name.slice(10));

test("Done opens, shows the rest and closes by click, and loads with --all only while open", async () => {
  const mod = await finished();
  assert.deepEqual(listed(mod.draw()), ["00099"]);
  assert.ok(mod.app.commands.every((c) => c.length === LIST.length));

  mod.app.commands.length = 0;
  await mod.click("rotor-section-done");
  assert.deepEqual(mod.app.commands, [[...LIST, "--all"]]);
  let tree = await mod.idle();
  assert.deepEqual(listed(tree).slice(0, 3), ["00099", "00025", "00024"]);
  assert.equal(listed(tree).length, 21);
  assert.match(tree.text, /▾ Done 25 .*Show 5 more\s*$/);

  await mod.click("rotor-done-more");
  assert.equal(listed(mod.draw()).length, 26);
  assert.equal(mod.draw().find("rotor-done-more"), undefined);

  mod.app.commands.length = 0;
  await mod.changed();
  tree = await mod.idle();
  assert.deepEqual(mod.app.commands, [[...LIST, "--all"]]);
  assert.equal(listed(tree).length, 26, "a reload closed it");

  mod.app.commands.length = 0;
  await mod.click("rotor-section-done");
  assert.deepEqual(listed(mod.draw()), ["00099"]);
  assert.deepEqual(mod.app.commands, [], "closing it ran rotor");
  await mod.changed();
  await mod.idle();
  assert.deepEqual(mod.app.commands, [LIST]);
});

test("Done opens, shows the rest and closes from the keyboard", async () => {
  const mod = await finished();
  const press = async (...keys) => { for (const key of keys) await mod.key("rotor-jobs", key); };
  await press("down", "down", "enter");
  assert.equal(listed(await mod.idle()).length, 21);
  await press(...Array(21).fill("down"), "enter");
  assert.equal(listed(mod.draw()).length, 26);
  // It goes on at the first of the rest.
  assert.equal(mod.view.cursor, "00005");
  await press(...Array(21).fill("up"), "enter");
  assert.deepEqual(listed(mod.draw()), ["00099"]);
});

test("times go on while rotor is slow, without running it more", async (t) => {
  let now = Date.parse("2026-01-02T12:00:00Z");
  t.mock.method(Date, "now", () => now);
  const mod = await mount({ ...here(), exec: () => printed(board({ running: [job("00001", { since: "2026-01-02T11:55:00Z" })] })) });
  assert.match((await mod.idle()).text, /x · 5m/);
  mod.app.exec = () => deferred().promise;
  const before = mod.app.commands.length;
  for (const minutes of [6, 7]) {
    now += 60000;
    await mod.tick();
    assert.equal(mod.app.redraw, true);
    assert.match(mod.draw().text, new RegExp(`x · ${minutes}m`));
  }
  assert.equal(mod.app.commands.length, before + 1);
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
