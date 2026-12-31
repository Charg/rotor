// A stand-in for the herdr app: the "herdr", "gpui-kit" and "gpui-base" modules a mod imports, enough
// to mount the mod and look at what it draws. It is as strict as the app where a mod gets it wrong:
// children that aren't elements or are used twice, methods the app doesn't have, a missing colour, a
// cx kept after its call, notify or new text state during render.
import { registerHooks } from "node:module";

const SELF = import.meta.url;

registerHooks({
  resolve(specifier, context, next) {
    if (["herdr", "gpui-kit", "gpui-base"].includes(specifier)) return { url: SELF, shortCircuit: true };
    return next(specifier, context);
  },
});

// The element methods the mod uses; each is in the app's gpui-kit.d.ts. Add one here only from there.
const STYLES = [
  "absolute", "bg", "border_1", "border_b", "border_color", "border_l", "cursor_pointer", "cursor_text", "disabled", "flex_1", "flex_initial", "flex_none", "flex_wrap",
  "font_semibold", "gap", "h", "h_full", "inset_0", "items_center", "items_start", "min_h", "min_w", "opacity", "overflow_hidden",
  "overflow_y_scroll", "p", "pb", "pt", "px", "py", "raw_html", "relative", "rounded", "selectable", "size_full", "text_color",
  "text_size", "track_focus", "track_scroll", "truncate", "w", "w_full",
];
const EVENTS = ["on_click", "on_key_down", "on_mouse_down", "on_size_change"];

class Element {
  constructor(kind, own = {}) {
    Object.assign(this, { kind, own, nodes: [], handlers: {}, styles: {}, name: undefined, used: false });
  }
  id(name) {
    this.name = String(name);
    return this;
  }
  child(node) {
    if (node === null || node === undefined || typeof node === "boolean") throw new TypeError(`child(${node}) expects an element or a string`);
    if (typeof node === "string" || typeof node === "number") {
      this.nodes.push(String(node));
      return this;
    }
    if (!(node instanceof Element)) throw new TypeError("child(value) expects an element or a string");
    if (node.used) throw new Error(`element ${node.kind} was already added to a parent; elements are single-use values`);
    node.used = true;
    this.nodes.push(node);
    return this;
  }
  children(nodes) {
    for (const node of nodes) this.child(node);
    return this;
  }
  when(condition, then) {
    return condition ? then(this) : this;
  }
  hover(style) {
    style(new Element("hover"));
    return this;
  }
  // What a test asks of a drawn element.
  get text() {
    return this.nodes.map((n) => (typeof n === "string" ? n : n.text)).join(" ") || this.own.text || "";
  }
  *all() {
    yield this;
    for (const node of this.nodes) if (node instanceof Element) yield* node.all();
  }
  find(name) {
    for (const el of this.all()) if (el.name === name) return el;
    return undefined;
  }
}
for (const name of STYLES) {
  Element.prototype[name] = function style(...args) {
    if (args.some((arg) => arg === undefined || arg === null)) throw new TypeError(`${name}(${args}) expects a value`);
    this.styles[name] = args.length ? args[0] : true;
    return this;
  };
}
for (const name of EVENTS) {
  Element.prototype[name] = function on(...args) {
    this.handlers[name] = args.at(-1);
    return this;
  };
}

const COLORS = [
  "background", "surface", "canvas", "chrome", "popover", "raised", "hover", "selected", "border", "input", "foreground", "muted", "dim",
  "accent", "accent_foreground", "solid", "solid_foreground", "selection", "working", "blocked", "done", "idle", "unknown",
  ...Array.from({ length: 16 }, (_, i) => `ansi${i}`),
];

// app is the state of the stand-in, fresh for every mount.
let app;

function reset(options) {
  app = {
    checking: false, window: { visible: true }, spaces: [], panes: [], props: {}, settings: { zoom: 1 }, files: {},
    // exec answers a command: (command, args, options) => a result, or a promise of one.
    exec: () => ({ code: 0, stdout: "", stderr: "" }),
    ...options,
    commands: [], watches: [], timers: [], sleeps: [], waiting: [], notices: [], ran: [], urls: [], errors: [],
    // focused is the handle or text state that has the keyboard: one at a time.
    focused: null, rendering: false, redraw: false, closed: false, busy: 0,
  };
}

function context(kept) {
  let live = true;
  const alive = (what) => {
    if (app.closed) throw new Error(`cx.${what}: this copy of the mod is closed`);
    if (!live) throw new Error(`cx.${what}: a cx is only good for the call it was given to`);
  };
  const cx = {
    notify() {
      alive("notify");
      if (app.rendering) throw new Error("cx.notify() is not allowed during the render phase");
      app.redraw = true;
    },
    spawn(body) {
      alive("spawn");
      const task = context(true);
      app.busy++;
      Promise.resolve().then(() => body(task.cx)).catch((error) => { if (!app.closed) app.errors.push(error); }).finally(() => { app.busy--; });
      return { cancel() {}, is_done: () => false };
    },
    sleep: () => new Promise((resolve) => { alive("sleep"); app.sleeps.push(resolve); }),
    focus_handle() {
      alive("focus_handle");
      const handle = { focus() { app.focused = handle; }, is_focused: () => app.focused === handle };
      return handle;
    },
    open_url(url) { alive("open_url"); app.urls.push(url); },
    stop_propagation() { alive("stop_propagation"); },
    timer: {
      every(ms, run) {
        alive("timer");
        const timer = { run, cancelled: false };
        app.timers.push(timer);
        return { cancel() { timer.cancelled = true; } };
      },
    },
  };
  return { cx, end() { if (!kept) live = false; } };
}

// call gives fn a cx that is dead once it returns, as an event handler's is.
function call(fn, ...args) {
  const { cx, end } = context(false);
  try {
    return fn(...args, cx);
  } finally {
    end();
  }
}

// settle lets every promise that can go on go on.
async function settle() {
  for (let i = 0; i < 5; i++) await new Promise((resolve) => setImmediate(resolve));
  if (app.errors.length) throw app.errors[0];
}

// mount starts the mod as the app would. options replace the stand-in's state (see reset).
export async function mount(options = {}) {
  reset(options);
  const { default: Mod } = await import("../rotor/main.js");
  const view = new Mod(app.props);
  view.init(app.props, context(true).cx);
  const mod = {
    app, view,
    draw() {
      app.redraw = false;
      app.rendering = true;
      try {
        return call((cx) => view.render(cx));
      } finally {
        app.rendering = false;
      }
    },
    // settled waits for what is running, and draws.
    async settled() {
      await settle();
      const tree = mod.draw();
      await settle();
      return app.redraw ? mod.draw() : tree;
    },
    // changed reports a change under the watched folders.
    async changed(paths = ["/data/state/x"]) {
      for (const watch of app.watches.splice(0)) watch.resolve(paths);
      await settle();
    },
    async tick() {
      for (const timer of app.timers) if (!timer.cancelled) timer.run(context(true).cx);
      await settle();
    },
    // wake ends every cx.sleep.
    async wake() {
      for (const resolve of app.sleeps.splice(0)) resolve();
      await settle();
    },
    // idle goes on until nothing sleeps, then draws.
    async idle() {
      await settle();
      while (app.sleeps.length) await mod.wake();
      return mod.settled();
    },
    async click(name) {
      const el = mod.draw().find(name);
      if (!el) throw new Error(`nothing drawn is called ${name}`);
      if (el.styles.disabled !== true) call(el.handlers.on_click, {});
      await settle();
    },
    async key(name, key) {
      call(mod.draw().find(name).handlers.on_key_down, { key, keystroke: key });
      await settle();
    },
    async command(name) {
      for (const resolve of app.waiting.splice(0)) resolve(name);
      await settle();
    },
    async close() {
      const closing = view.close(context(true).cx);
      app.closed = true;
      await closing;
      await settle();
    },
  };
  return mod;
}

// gpui-kit and gpui-base.
export class View {
  constructor(props) { this.given = props; }
}
export const div = () => new Element("div");
export const h_flex = () => new Element("h_flex");
export const v_flex = () => new Element("v_flex");
export const Button = { new: (id) => new Element("button").id(id) };
export const Scrollbar = { vertical: (id) => new Element("scrollbar", { of: id }) };
export const ScrollHandle = { new: () => ({ scrolled: null, scroll_to_item(index) { this.scrolled = index; } }) };
export const TextView = { markdown: (id, text) => new Element("markdown", { text: String(text) }).id(id) };
export const Textarea = { new: (state) => new Element("textarea", { state }) };
export const TextareaState = {
  new({ value = "", placeholder = "" } = {}) {
    if (app.rendering) throw new Error("TextareaState.new(...) cannot run during render");
    const handlers = {};
    const state = {
      placeholder,
      get focused() { return app.focused === state; },
      value: () => value,
      set_value(next) { value = String(next); },
      on(event, handler) { handlers[event] = handler; },
      focus() { app.focused = state; },
      blur() { if (app.focused === state) app.focused = null; },
      // What the person does.
      type(text) { value = text; if (handlers.change) call(handlers.change, {}); },
    };
    return state;
  },
};

// herdr.
export const checking = () => app.checking;
export const window = () => app.window;
export const spaces = () => app.spaces;
export const panes = () => app.panes;
export const props = () => app.props;
export const settings = () => app.settings;
export const theme = () => Object.fromEntries(COLORS.map((name) => [name, "#" + name]));
export const run = (name, args) => { app.ran.push([name, args]); return null; };
export const notify = (notice) => { app.notices.push(notice); return "n" + app.notices.length; };
export const nextCommand = () => new Promise((resolve) => { app.waiting.push(resolve); });
export async function exec(command, args = [], options = {}) {
  app.commands.push([command, ...args]);
  return app.exec(command, args, options);
}
export async function readTextFile(path) {
  // A promise is a slow read.
  const text = await app.files[path];
  if (text instanceof Error) throw text;
  return text ?? null;
}
export function watchFolder(path) {
  if (app.watchError) return Object.assign(Promise.reject(app.watchError), { cancel() {} });
  const watch = { path };
  const pending = new Promise((resolve) => { watch.resolve = resolve; });
  pending.cancel = () => {
    watch.cancelled = true;
    app.watches = app.watches.filter((w) => w !== watch);
    watch.resolve([]);
  };
  app.watches.push(watch);
  return pending;
}
