// The rotor board as a herdr-app mod: the view. What it shows comes from model.js, which gets it from
// "rotor board --json"; nothing here decides anything about a job.
import { View, div } from "gpui-kit";
import { h_flex, ScrollHandle, Textarea, TextareaState, TextView, v_flex } from "gpui-base";
import { checking, exec, nextCommand, notify, panes, props, readTextFile, settings, spaces, theme, watchFolder, window } from "herdr";
import {
  actionOf, commandOf, detailOf, DONE, headerOf, jobsOf, loadBoard, MORE, needsYou, noticeOf, noticesOf, onScreen, outcomeOf, paneTitle,
  picksOf, placeOf, prURL, rowsOf, showCommand, specOf, ticketTextOf, toneColor,
} from "./model.js";
import { button, fold, header, heading, message, note, notice, part, partTitle, pickable, scrolling } from "./ui.js";

// The folder watch reloads the list; the timer is for a watch the app refused or dropped.
const RELOAD_MS = 30000;
// How long a reload waits after the one before it, so a burst of changes is one load.
const SETTLE_MS = 500;
// rotor job tell waits for an idle worker to take the text.
const ACTION_TIMEOUT_MS = 120000;
// From this width a job's detail is beside the list, below it in its place.
const WIDE = 720;

// null while there is no window, as in a check.
const visible = () => window()?.visible !== false;

export default class Rotor extends View {
  init(_props, cx) {
    this.board = null; // the last good load: { key, folder, doc, at }
    this.failure = null; // why the last load failed, null when it didn't
    this.loading = false;
    this.again = false; // something changed during a load
    this.dirty = false; // something changed while the window was hidden
    this.closed = false;
    this.watch = null; // { dir, pending, failed }
    this.pinned = null;
    this.needs = null; // the ids of the jobs that needed a person at the last load, null before the first
    this.cursor = null; // the id of the row the arrow keys are on
    this.done = { open: false, rest: false }; // what is shown of Done, see rowsOf
    this.job = null; // the job shown in detail, as last loaded
    this.gone = false; // the last load didn't list it
    this.spec = null; // its spec's text, or why there is none: { text } or { error }, null until read
    this.tickets = new Map(); // its open tickets by id: { content, read }, content as spec is
    this.ticket = null; // the id of the ticket the arrow keys are on
    this.ticketAt = new Map(); // where each ticket was last drawn in the detail
    this.form = null; // the open text field: { id, action }
    this.confirm = null; // the open question: { id, action }
    this.drafts = new Map(); // what was typed and not sent, by draftKey
    this.busy = new Set(); // the actions running, by busyKey
    this.outcomes = new Map(); // what the last action of a job said: { ok, text }
    this.wide = true;
    this.handle = cx.focus_handle();
    this.scroll = ScrollHandle.new();
    this.detailHandle = cx.focus_handle(); // the detail's while it is beside the list
    this.detailScroll = ScrollHandle.new();
    this.text = TextareaState.new({ rows: 4 });
    this.text.on("change", (_event, cx) => {
      if (this.form) this.drafts.set(this.draftKey(this.form), this.text.value());
      cx.notify();
    });
    // A check runs init for real: it must run no command.
    if (checking()) return;
    this.timer = cx.timer.every(RELOAD_MS, (cx) => this.tick(cx));
    this.follow(cx);
    cx.spawn(async (cx) => {
      for (;;) {
        const command = await nextCommand();
        if (this.closed) return;
        this.command(command, cx);
      }
    });
  }

  async close() {
    this.closed = true;
    this.timer?.cancel();
    this.unwatch();
  }

  tick(cx) {
    if (this.watch?.failed) this.watch = null;
    cx.notify(); // the times on screen, also when a load takes long
    this.reload(cx);
  }

  // follow loads the project of the place this copy is in, when that is another one than before.
  follow(cx) {
    const place = placeOf(props(), spaces(), panes(), this.pinned);
    this.pinned = place.pin;
    const key = JSON.stringify([place.machine, place.folders]);
    if (key === this.key) return;
    this.key = key;
    this.place = place;
    this.reload(cx);
  }

  // reload loads the list, one load at a time: a change during one makes one more after it.
  reload(cx) {
    if (this.closed) return;
    if (!visible()) {
      this.dirty = true;
      return;
    }
    if (this.loading) {
      this.again = true;
      return;
    }
    this.loading = true;
    this.dirty = false;
    cx.spawn(async (cx) => {
      try {
        for (;;) {
          this.again = false;
          await this.load(cx);
          if (this.closed) return;
          cx.notify();
          if (!this.again) return;
          await cx.sleep(SETTLE_MS);
          if (this.closed) return;
          if (!visible()) {
            this.dirty = true;
            return;
          }
        }
      } finally {
        this.loading = false;
      }
    });
  }

  async load(cx) {
    const key = this.key;
    const { folder, doc, failure } = await loadBoard(exec, this.place, this.done.open);
    if (this.closed) return;
    if (key !== this.key) {
      this.again = true;
      return;
    }
    this.failure = failure ?? null;
    if (doc) {
      const before = this.board;
      this.board = { key, folder, doc, at: Date.now() };
      this.loaded(before, cx);
      this.watchData(doc.data, cx);
    } else if (this.board && this.board.key !== key) {
      // The old list is another folder's.
      this.board = null;
      this.unwatch();
    }
  }

  // loaded brings what is shown and who was told up to date with a new list.
  loaded(before, cx) {
    const { folder, doc } = this.board;
    if (before?.doc.data !== doc.data) {
      this.needs = null;
      this.cursor = null;
      this.done = { open: false, rest: false };
      this.leave();
      const wanted = jobsOf(doc).find((job) => job.id === props()?.job);
      if (wanted) this.show(wanted, cx);
    } else if (this.job) {
      const job = jobsOf(doc).find((j) => j.id === this.job.id);
      this.gone = !job;
      if (job) this.job = job;
      if (this.confirm && !job?.actions.includes(this.confirm.action)) this.confirm = null;
      this.readSpec(cx);
      for (const id of this.tickets.keys()) this.readTicket(id, cx);
    }
    const needs = needsYou(doc);
    // A copy opened from a notification is one more beside the copy that sent it.
    if (this.needs && !props()?.job) {
      const place = { project: doc.project, folder, space: this.pinned, onScreen: onScreen(spaces(), panes(), this.pinned) };
      for (const job of needs) if (!this.needs.has(job.id)) notify(noticeOf(job, place));
    }
    this.needs = new Set(needs.map((job) => job.id));
  }

  unwatch() {
    this.watch?.pending?.cancel();
    this.watch = null;
  }

  watchData(dir, cx) {
    if (this.watch?.dir === dir) return;
    this.unwatch();
    const watch = { dir, pending: null, failed: false };
    this.watch = watch;
    // What changed between the load and the watch.
    this.again = true;
    cx.spawn(async (cx) => {
      try {
        while (this.watch === watch) {
          watch.pending = watchFolder(dir);
          const paths = await watch.pending;
          if (this.watch !== watch) return;
          // Nothing, and not cancelled here: the app took the watch back.
          if (!paths.length) break;
          this.reload(cx);
        }
      } catch {
        // Too many folders, or no such folder: the timer reloads, and tries the watch again.
      }
      watch.failed = true;
    });
  }

  command(command, cx) {
    if (command === "focus") this.handle.focus();
    const doc = this.board?.doc;
    const job = doc && jobsOf(doc).find((j) => command === showCommand(doc.project, j.id));
    if (job) this.show(job, cx);
    cx.notify();
  }

  // show opens a job's detail. A text typed for another stays in its draft.
  show(job, cx) {
    if (this.job?.id !== job.id) {
      this.leave();
      this.job = job;
    }
    this.cursor = job.id;
    this.readSpec(cx);
  }

  // leave closes the detail.
  leave() {
    this.job = this.spec = this.form = this.confirm = this.ticket = null;
    this.tickets = new Map();
    this.gone = false;
    if (this.detailHandle.is_focused()) this.handle.focus();
  }

  readSpec(cx) {
    const job = this.job;
    const read = (this.reading = {}); // the last read asked for wins
    cx.spawn(async (cx) => {
      const spec = await contentOf(job.path, "spec", (text) => specOf(job, text));
      if (this.closed || this.reading !== read || this.job?.id !== job.id) return;
      this.spec = spec;
      cx.notify();
    });
  }

  // readTicket reads an open ticket's text, and closes one the job no longer has.
  readTicket(id, cx) {
    const ticket = this.job.tickets.find((t) => t.id === id), open = this.tickets.get(id);
    if (!ticket) {
      this.tickets.delete(id);
      return;
    }
    const read = (open.read = {}); // the last read asked for wins
    cx.spawn(async (cx) => {
      const content = await contentOf(ticket.path, "ticket", (text) => ticketTextOf(ticket, text));
      // Closed since, perhaps with its job.
      if (this.closed || this.tickets.get(id) !== open || open.read !== read) return;
      open.content = content;
      cx.notify();
    });
  }

  // toggle opens or closes a ticket.
  toggle(id, cx) {
    this.ticket = id;
    if (!this.tickets.delete(id)) {
      this.tickets.set(id, { content: null, read: null });
      this.readTicket(id, cx);
    }
    cx.notify();
  }

  draftKey({ id, action }) {
    return JSON.stringify([this.board?.doc.data, id, action]);
  }

  // act is a click on an action's button: it runs it, or first asks for the text or the go-ahead.
  act(action, cx) {
    const id = this.job.id, { text, confirm, args } = actionOf(action);
    this.form = this.confirm = null;
    if (text) {
      const form = { id, action };
      this.text.set_value(this.drafts.get(this.draftKey(form)) ?? "");
      this.form = form;
      this.text.focus();
    } else if (confirm) {
      this.confirm = { id, action };
    } else if (args) {
      this.run(id, action, cx);
    } else {
      this.openPR(cx);
    }
    cx.notify();
  }

  openPR(cx) {
    try {
      cx.open_url(prURL(this.job));
    } catch (error) {
      this.outcomes.set(this.job.id, { ok: false, text: `The PR can't be opened: ${error?.message ?? error}` });
    }
  }

  send(cx) {
    const { id, action } = this.form, text = this.text.value();
    if (text.trim()) this.run(id, action, cx, text);
  }

  cancel(cx) {
    if (this.form) this.drafts.delete(this.draftKey(this.form));
    this.form = this.confirm = null;
    this.handle.focus();
    cx.notify();
  }

  // run runs an action's command, once at a time for each job and action.
  run(id, action, cx, text) {
    const key = busyKey(id, action);
    if (this.busy.has(key) || !this.board) return;
    this.busy.add(key);
    this.outcomes.delete(id);
    const args = commandOf(action, this.board.folder, id, text), draft = this.draftKey({ id, action });
    cx.notify();
    cx.spawn(async (cx) => {
      let outcome;
      try {
        outcome = outcomeOf(await exec("rotor", args, { timeout: ACTION_TIMEOUT_MS }));
      } catch (error) {
        outcome = { ok: false, text: `rotor can't be run: ${error?.message ?? error}` };
      }
      if (this.closed) return;
      this.busy.delete(key);
      this.outcomes.set(id, outcome);
      // A text that wasn't taken stays, to send again.
      if (outcome.ok && text !== undefined) {
        this.drafts.delete(draft);
        if (this.form?.id === id && this.form.action === action) this.form = null;
      }
      cx.notify();
      this.reload(cx);
    });
  }

  rows() {
    return rowsOf(this.board.doc, Date.now(), this.done);
  }

  // pick is a click on a row of the list, or enter on it.
  pick(id, cx) {
    this.cursor = id;
    if (id === DONE) {
      this.done = { open: !this.done.open, rest: false };
      // The list was loaded without the done jobs.
      if (this.done.open) this.reload(cx);
    } else if (id === MORE) {
      const at = this.rows().findIndex((row) => row.id === MORE);
      this.done = { open: true, rest: true };
      this.cursor = this.rows()[at]?.id ?? null; // the first of the rest
    } else {
      const job = jobsOf(this.board.doc).find((job) => job.id === id);
      if (job) this.show(job, cx);
    }
    cx.notify();
  }

  clicked(id, cx) {
    this.pick(id, cx);
    this.handle.focus();
  }

  listKey(event, cx) {
    const rows = this.rows(), ids = picksOf(rows);
    const at = ids.indexOf(this.cursor), step = { up: -1, down: 1 }[event.key];
    if (step && ids.length) {
      this.cursor = ids[at < 0 ? 0 : Math.min(Math.max(at + step, 0), ids.length - 1)];
      this.scroll.scroll_to_item(rows.findIndex((row) => row.id === this.cursor));
    } else if (event.key === "enter" && at >= 0) {
      this.pick(this.cursor, cx);
    } else if (event.key === "right" && this.job?.tickets?.length) {
      this.detailHandle.focus();
      this.toTicket(this.ticket ?? this.job.tickets[0].id);
    } else if (event.key === "escape" && this.job) {
      this.leave();
    } else {
      return;
    }
    cx.stop_propagation();
    cx.notify();
  }

  toTicket(id) {
    this.ticket = id;
    if (this.ticketAt.has(id)) this.detailScroll.scroll_to_item(this.ticketAt.get(id));
  }

  // ticketKey is the arrow keys and enter on the tickets, while the detail itself has the keyboard: the
  // text field's and a button's keys come by here too. It reports whether it took the key.
  ticketKey(key, cx) {
    if (!(this.wide ? this.detailHandle : this.handle).is_focused()) return false;
    const ids = (this.job.tickets ?? []).map((t) => t.id), at = ids.indexOf(this.ticket), step = { up: -1, down: 1 }[key];
    if (step && ids.length) {
      this.toTicket(ids[at < 0 ? 0 : Math.min(Math.max(at + step, 0), ids.length - 1)]);
    } else if (key === "enter" && at >= 0) {
      this.toggle(this.ticket, cx);
    } else if (key === "left" && this.wide) {
      this.ticket = null;
      this.handle.focus();
    } else {
      return false;
    }
    return true;
  }

  // detailKey is the tickets' keys, and escape: out of the text field first, then out of the detail.
  detailKey(event, cx) {
    if (event.key !== "escape") {
      if (!this.ticketKey(event.key, cx)) return;
      cx.stop_propagation();
      cx.notify();
      return;
    }
    if (this.form) {
      this.form = null;
      this.text.blur();
    } else if (this.confirm) this.confirm = null;
    else this.leave();
    this.handle.focus();
    cx.stop_propagation();
    cx.notify();
  }

  sized(width, cx) {
    const wide = width / (settings().zoom || 1) >= WIDE;
    if (wide === this.wide) return;
    this.wide = wide;
    // Its handle isn't drawn in place of the list.
    if (!wide && this.detailHandle.is_focused()) this.handle.focus();
    cx.notify();
  }

  render(cx) {
    if (!checking()) {
      this.follow(cx);
      if (this.dirty) this.reload(cx);
    }
    const t = theme();
    const root = v_flex().id("rotor").size_full().min_h(0).overflow_hidden().bg(t.background).text_color(t.foreground).text_size(13)
      .on_size_change((size, cx) => this.sized(size.width, cx));
    if (!this.board) return root.child(this.failure ? message(t, this.failure) : note(t, "Loading the board…"));
    const { doc, at } = this.board;
    return root
      .child(header(t, headerOf(doc, paneTitle(spaces(), panes(), this.pinned))))
      .children(noticesOf(doc, this.failure, at).map((n) => notice(t, n)))
      .child(h_flex().flex_1().min_h(0).w_full()
        .when(this.wide || !this.job, (el) => el.child(this.list(t)))
        .when(Boolean(this.job), (el) => el.child(this.detail(t))));
  }

  list(t) {
    // One element a row: listKey scrolls to a row by its index.
    const rows = this.rows().map((row) => this.row(t, row));
    return v_flex().id("rotor-jobs").h_full().min_w(0).track_focus(this.handle).on_key_down((event, cx) => this.listKey(event, cx))
      .when(Boolean(this.job), (el) => el.w(340).flex_none())
      .when(!this.job, (el) => el.flex_1())
      .child(scrolling("rotor-list", v_flex().p(6).track_scroll(this.scroll).children(rows)));
  }

  row(t, row) {
    const pickableRow = (el, id) => pickable(t, el, id, row.id === this.cursor, (_event, cx) => this.clicked(row.id, cx));
    if (row.type === "note") return div().flex_none().px(8).py(5).text_color(t.dim).child(row.text);
    if (row.type === "section") return row.open === undefined ? heading(t, row) : pickableRow(heading(t, row), `rotor-section-${row.id}`);
    if (row.type === "more") return pickableRow(div().flex_none().px(8).py(5).text_size(12).text_color(t.muted).child(row.text), "rotor-done-more");
    return pickableRow(v_flex().flex_none().px(8).py(5).gap(2), `rotor-job-${row.id}`)
      .when(row.id === this.job?.id, (el) => el.bg(t.selected))
      .child(h_flex().gap(8).items_center()
        .child(div().flex_none().text_color(t.dim).child(row.id))
        // It shrinks but doesn't grow, so the state is right after it.
        .child(div().flex_initial().min_w(0).truncate().child(row.title))
        .when(Boolean(row.state), (el) => el.child(div().flex_none().text_size(12).text_color(toneColor(t, row.tone)).child(row.state))))
      .when(Boolean(row.facts), (el) => el.child(div().truncate().text_size(12).text_color(t.dim).child(row.facts)))
      .when(Boolean(row.note), (el) => el.child(div().truncate().text_size(12).text_color(toneColor(t, row.noteTone)).child(row.note.split("\n", 1)[0])));
  }

  detail(t) {
    const job = detailOf(this.job), outcome = this.outcomes.get(job.id);
    // The body's direct children, each with its space above: ticketKey scrolls to one by its index.
    const blocks = [];
    const add = (el, space = 14) => blocks.push(v_flex().flex_none().w_full().pt(blocks.length ? space : 0).child(el));
    add(v_flex().gap(4)
      .child(div().text_size(15).font_semibold().child(job.title))
      .child(h_flex().gap(8).items_start()
        .child(div().flex_initial().min_w(0).text_color(toneColor(t, job.stage.tone)).child(job.stage.text))
        .when(Boolean(job.stage.time), (el) => el.child(div().flex_none().text_color(t.dim).child(`for ${job.stage.time}`))))
      .when(this.gone, (el) => el.child(div().text_color(t.muted).child("This job is no longer on the list."))));
    if (job.callout) {
      add(part(t, "Needs you", v_flex().gap(4)
        .child(prose(`rotor-callout-${job.id}`, job.callout.text))
        .child(div().text_size(12).text_color(t.dim).child(job.callout.where))));
    }
    if (job.held) add(part(t, "On hold", div().child(job.held)));
    if (!this.gone && job.buttons.length) {
      add(h_flex().flex_wrap().gap(8)
        .children(job.buttons.map(({ name, label }) => button(t, `rotor-act-${name}`, label, { disabled: this.busy.has(busyKey(job.id, name)) },
          (_event, cx) => this.act(name, cx)))));
    }
    if (this.form) add(this.field(t));
    if (this.confirm) add(this.question(t));
    if (outcome?.text) add(div().text_size(12).text_color(toneColor(t, outcome.ok ? "good" : "bad")).child(outcome.text));
    if (job.pr) add(part(t, "PR", div().text_color(toneColor(t, job.pr.tone)).child(job.pr.text)));
    this.ticketAt = new Map();
    if (job.tickets.length) add(partTitle(t, "Tickets"));
    for (const ticket of job.tickets) {
      const open = this.tickets.get(ticket.id);
      this.ticketAt.set(ticket.id, blocks.length);
      add(this.ticketRow(t, ticket, Boolean(open)), 2);
      if (open) add(div().px(18).child(this.read(t, `rotor-ticket-text-${ticket.id}`, "ticket", open.content)), 4);
    }
    add(part(t, "Spec", this.read(t, `rotor-spec-${job.id}`, "spec", this.spec)));
    const body = v_flex().p(14).track_scroll(this.detailScroll).children(blocks);
    return v_flex().id("rotor-detail").h_full().flex_1().min_w(0).on_key_down((event, cx) => this.detailKey(event, cx))
      .when(this.wide, (el) => el.border_l(1).border_color(t.border))
      // In place of the list, it has the list's keys.
      .track_focus(this.wide ? this.detailHandle : this.handle)
      .child(h_flex().flex_none().px(14).py(6).gap(8).items_center().border_b(1).border_color(t.border)
        .child(div().text_color(t.dim).child(job.id))
        .child(div().flex_1())
        .child(button(t, "rotor-leave", this.wide ? "Close" : "Back to the list", {}, (_event, cx) => {
          this.leave();
          this.handle.focus();
          cx.notify();
        })))
      .child(scrolling("rotor-detail-body", body));
  }

  ticketRow(t, ticket, open) {
    return pickable(t, h_flex().px(4).py(2).gap(8).items_start(), `rotor-ticket-${ticket.id}`, ticket.id === this.ticket, (_event, cx) => {
      this.toggle(ticket.id, cx);
      (this.wide ? this.detailHandle : this.handle).focus();
    })
      .child(fold(t, open))
      .child(div().flex_none().text_color(ticket.done ? toneColor(t, "good") : t.dim).child(ticket.done ? "☑" : "☐"))
      .child(div().flex_none().text_color(t.dim).child(ticket.id))
      .child(div().flex_initial().min_w(0).child(ticket.title))
      .when(Boolean(ticket.status), (el) => el.child(div().flex_none().text_size(12).text_color(t.dim).child(ticket.status)));
  }

  // read is the text of a file, or why it isn't there: content is as spec is.
  read(t, id, what, content) {
    if (content?.text) return prose(id, content.text);
    return div().text_color(t.dim).child(content?.error ?? (content ? `The ${what} is empty.` : `Reading the ${what}…`));
  }

  // field is where an answer or a message is typed.
  field(t) {
    const { id, action } = this.form, busy = this.busy.has(busyKey(id, action));
    return v_flex().id("rotor-field").flex_none().w_full().gap(6)
      .child(div().text_size(12).text_color(t.muted).child(actionOf(action).text))
      .child(div().id("rotor-text").w_full().p(8).rounded(8).border_1().border_color(t.input).cursor_text()
        // Else the press goes on to the pane, which takes the keyboard back.
        .on_mouse_down("left", (_event, cx) => cx.stop_propagation())
        .child(Textarea.new(this.text).h(88).w_full().text_color(t.foreground).disabled(busy)))
      .child(h_flex().gap(8)
        .child(button(t, "rotor-send", busy ? "Sending…" : "Send", { primary: true, disabled: busy || !this.text.value().trim() }, (_event, cx) => this.send(cx)))
        .child(button(t, "rotor-cancel", "Cancel", { disabled: busy }, (_event, cx) => this.cancel(cx))));
  }

  // question asks before an action after which rotor starts an agent.
  question(t) {
    const { id, action } = this.confirm, { confirm, label } = actionOf(action);
    return v_flex().flex_none().w_full().gap(6)
      .child(div().child(confirm))
      .child(h_flex().gap(8)
        .child(button(t, "rotor-confirm", label, { primary: true }, (_event, cx) => {
          this.confirm = null;
          this.run(id, action, cx);
        }))
        .child(button(t, "rotor-cancel", "Cancel", {}, (_event, cx) => this.cancel(cx))));
  }
}

const busyKey = (id, action) => `${id} ${action}`;

// contentOf reads a file: { text }, what shape makes of it, or { error }. It never throws.
async function contentOf(path, what, shape) {
  try {
    const text = await readTextFile(path);
    return text === null ? { error: `The ${what} isn't there any more.` } : { text: shape(text) };
  } catch (error) {
    return { error: `The ${what} can't be read: ${error?.message ?? error}` };
  }
}

// prose is markdown the person can select.
const prose = (id, text) => TextView.markdown(id, text).selectable(true).raw_html(false);
