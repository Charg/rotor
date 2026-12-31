// The pieces main.js draws with: elements and colours, no state.
import { div } from "gpui-kit";
import { Button, h_flex, v_flex, Scrollbar } from "gpui-base";
import { toneColor } from "./model.js";

// scrolling is content in the rest of a column, scrolled. The bar is its own element because
// overflow_y_scrollbar wraps the content, which loses its flex sizing.
export function scrolling(id, content) {
  return div().flex_1().min_h(0).relative()
    .child(content.id(id).absolute().inset_0().overflow_y_scroll())
    .child(Scrollbar.vertical(id).absolute().inset_0());
}

// header draws the parts headerOf gives.
export function header(t, { state, concerns, project, version }) {
  return h_flex().flex_none().h(42).px(14).gap(10).items_center().border_b(1).border_color(t.border)
    .child(div().flex_none().font_semibold().text_color(toneColor(t, state.tone)).child(state.text))
    .when(Boolean(concerns), (el) => el.child(div().flex_none().text_color(t.muted).child(concerns)))
    .when(Boolean(project), (el) => el.child(div().flex_initial().min_w(0).truncate().text_color(t.dim).child(project)))
    .child(div().flex_1())
    .child(div().flex_none().text_size(11).text_color(t.dim).child(version));
}

export function heading(t, row) {
  return h_flex().flex_none().px(8).pt(10).pb(4).gap(6).items_center().text_size(12)
    .when(row.open !== undefined, (el) => el.child(fold(t, row.open)))
    .child(div().font_semibold().text_color(t.muted).child(row.title))
    .child(div().text_color(t.dim).child(String(row.count)));
}

// fold says that a click opens what is under it, or closes it.
export const fold = (t, open) => div().flex_none().w(10).text_color(t.dim).child(open ? "▾" : "▸");

// pickable makes an element one the person can click, marked while the arrow keys are on it.
export function pickable(t, el, id, picked, onClick) {
  return el.id(id).rounded(7).cursor_pointer().hover((s) => s.bg(t.hover)).when(picked, (el) => el.bg(t.raised)).on_click(onClick);
}

export function notice(t, { tone, text }) {
  return div().flex_none().px(14).py(6).border_b(1).border_color(t.border).text_size(12).text_color(toneColor(t, tone)).child(text);
}

export function note(t, text) {
  return div().p(14).text_color(t.dim).child(text);
}

// message is why there is no list to show, and what to do about it.
export function message(t, { title, fix, detail }) {
  return v_flex().p(14).gap(6)
    .child(div().font_semibold().child(title))
    .child(div().text_color(t.muted).child(fix))
    .when(Boolean(detail), (el) => el.child(div().text_size(12).text_color(t.dim).child(detail)));
}

// button is a push button; a primary one is what a form or a question is for.
export function button(t, id, label, { primary = false, disabled = false } = {}, onClick) {
  return Button.new(id).flex_none().px(10).py(4).rounded(7).text_size(12)
    .bg(primary ? t.solid : t.raised).text_color(primary ? t.solid_foreground : t.foreground)
    .disabled(disabled)
    .when(disabled, (el) => el.opacity(0.5))
    .when(!disabled, (el) => el.cursor_pointer())
    .on_click(onClick)
    .child(label);
}

export const partTitle = (t, title) => div().text_size(12).font_semibold().text_color(t.muted).child(title);

// part is a titled part of a job's detail.
export function part(t, title, content) {
  return v_flex().flex_none().w_full().gap(4).child(partTitle(t, title)).child(content);
}
