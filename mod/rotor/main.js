// The rotor board as a herdr-app mod: the view. What it shows comes from model.js, which gets it from
// "rotor board --json"; nothing here decides anything about a job.
import { View, div } from "gpui-kit";
import { h_flex, v_flex, Scrollbar } from "gpui-base";
import { checking, exec, panes, props, spaces, theme, watchFolder, window } from "herdr";
import { loadBoard, noticesOf, placeOf, rowsOf, toneColor } from "./model.js";

// The folder watch reloads the list; the timer is for a watch the app refused or dropped.
const RELOAD_MS = 30000;
// How long a reload waits after the one before it, so a burst of changes is one load.
const SETTLE_MS = 500;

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
    // A check runs init for real: it must run no command.
    if (checking()) return;
    this.timer = cx.timer.every(RELOAD_MS, (cx) => this.tick(cx));
    this.follow(cx);
  }

  async close() {
    this.closed = true;
    this.timer?.cancel();
    this.unwatch();
  }

  tick(cx) {
    if (this.watch?.failed) this.watch = null;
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
    const { folder, doc, failure } = await loadBoard(exec, this.place);
    if (this.closed) return;
    if (key !== this.key) {
      this.again = true;
      return;
    }
    this.failure = failure ?? null;
    if (doc) {
      this.board = { key, folder, doc, at: Date.now() };
      this.watchData(doc.data, cx);
    } else if (this.board && this.board.key !== key) {
      // The old list is another folder's.
      this.board = null;
      this.unwatch();
    }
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

  render(cx) {
    if (!checking()) {
      this.follow(cx);
      if (this.dirty) this.reload(cx);
    }
    const t = theme();
    const root = v_flex().id("rotor").size_full().min_h(0).overflow_hidden().bg(t.background).text_color(t.foreground).text_size(13);
    if (!this.board) return root.child(this.failure ? message(t, this.failure) : note(t, "Loading the board…"));
    const { doc, at } = this.board;
    return root
      .child(header(t, doc))
      .children(noticesOf(doc, this.failure, at).map((n) => notice(t, n)))
      .child(this.list(t, doc));
  }

  list(t, doc) {
    const rows = rowsOf(doc);
    return scrolling("rotor-list", v_flex().p(6).children(rows.map((row) => (row.type === "section" ? heading(t, row) : this.job(t, row)))));
  }

  job(t, row) {
    return v_flex().id(`rotor-job-${row.id}`).flex_none().px(8).py(5).gap(2).rounded(7).hover((s) => s.bg(t.hover))
      .child(h_flex().gap(8).items_center()
        .child(div().flex_none().text_color(t.dim).child(row.id))
        .child(div().flex_1().min_w(0).truncate().child(row.title))
        .when(Boolean(row.state), (el) => el.child(div().flex_none().text_size(12).text_color(toneColor(t, row.tone)).child(row.state))))
      .when(Boolean(row.note), (el) => el.child(div().truncate().text_size(12).text_color(toneColor(t, row.noteTone)).child(row.note.split("\n", 1)[0])));
  }
}

// scrolling is content in the rest of a column, scrolled. The bar is its own element because
// overflow_y_scrollbar wraps the content, which loses its flex sizing.
function scrolling(id, content) {
  return div().flex_1().min_h(0).relative()
    .child(content.id(id).absolute().inset_0().overflow_y_scroll())
    .child(Scrollbar.vertical(id).absolute().inset_0());
}

function header(t, doc) {
  return h_flex().flex_none().h(42).px(14).gap(8).items_center().border_b(1).border_color(t.border)
    .child(div().font_semibold().child(doc.project))
    .child(div().flex_1())
    .child(div().text_size(11).text_color(t.dim).child(`rotor ${doc.version}`));
}

function heading(t, row) {
  return h_flex().flex_none().px(8).pt(10).pb(4).gap(6).items_center().text_size(12)
    .child(div().font_semibold().text_color(t.muted).child(row.title))
    .child(div().text_color(t.dim).child(String(row.count)));
}

function notice(t, { tone, text }) {
  return div().flex_none().px(14).py(6).border_b(1).border_color(t.border).text_size(12).text_color(toneColor(t, tone)).child(text);
}

function note(t, text) {
  return div().p(14).text_color(t.dim).child(text);
}

// message is why there is no list to show, and what to do about it.
function message(t, { title, fix, detail }) {
  return v_flex().p(14).gap(6)
    .child(div().font_semibold().child(title))
    .child(div().text_color(t.muted).child(fix))
    .when(Boolean(detail), (el) => el.child(div().text_size(12).text_color(t.dim).child(detail)));
}
