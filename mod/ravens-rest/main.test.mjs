import assert from "node:assert/strict";
import { registerHooks } from "node:module";
import test from "node:test";

const stub = `
  export class View {}
  export function div() {
    const node = { nodes: [] };
    const el = new Proxy(node, { get(target, key) {
      if (key in target) return target[key];
      return (...args) => {
        if (key === "id") target.elementId = args[0];
        if (key === "child") target.nodes.push(args[0]);
        if (key === "children") target.nodes.push(...args[0]);
        if (key === "when" && args[0]) args[1](el);
        return el;
      };
    } });
    return el;
  }
  export const h_flex = div, v_flex = div;
  export const Input = { new: div };
  export const InputState = { new: () => ({
    text: "", on() {}, focus() {}, blur() {},
    set_value(text) { this.text = text; }, value() { return this.text; },
  }) };
  export const ScrollHandle = { new: () => ({ scroll_to_item() {} }) };
  export const theme = () => ({}), checking = () => true;
  export const home = () => "", readTextFile = () => "", nextCommand = () => {};
  export const notify = () => {}, setBadge = () => {};
`;
registerHooks({ resolve(specifier, context, nextResolve) {
  if (["gpui-kit", "gpui-base", "herdr"].includes(specifier)) {
    return { url: `data:text/javascript,${encodeURIComponent(stub)}`, shortCircuit: true };
  }
  return nextResolve(specifier, context);
} });
const { default: RavensRest } = await import("./main.js");
const cx = { focus_handle: () => ({ focus() {} }), notify() {} };

function view() {
  const v = new RavensRest();
  v.init({}, cx);
  v.state = {
    residents: [{ id: "first", name: "First", wake: { type: "none" } }, { id: "second", name: "Second", wake: { type: "none" } }],
    needsYou: [1, 2, 3].map((i) => ({ id: `Q-${i}`, kind: "question", text: "Question", at: "2026-01-01T10:00:00Z" })),
    tasks: [],
  };
  v.calls = [];
  v.act = (...args) => v.calls.push(args.slice(1, 4));
  return v;
}

test("answer stays with the question selected before a snapshot update", () => {
  const v = view();
  v.item = 1;
  v.edit("answer");
  v.state.needsYou = v.state.needsYou.slice(1);
  v.announce();
  v.input.set_value("My answer");
  v.submit(cx);
  assert.deepEqual(v.calls, [["POST", "/questions/Q-2/answer", { answer: "My answer" }]]);
});

for (const mode of ["dispatch", "message"]) {
  test(`${mode} stays with the resident selected before a snapshot update`, () => {
    const v = view();
    v.edit(mode);
    v.state.residents = v.state.residents.slice(1);
    v.announce();
    v.input.set_value("Hello");
    v.submit(cx);
    assert.deepEqual(v.calls, mode === "dispatch"
      ? [["POST", "/tasks", { to: "first", title: "Hello", body: undefined }]]
      : [["POST", "/residents/first/message", { text: "Hello" }]]);
  });
}

function ids(node) {
  return typeof node === "object" ? [node.elementId, ...node.nodes.flatMap(ids)] : [];
}

for (const kind of ["task.waiting", "task.failed"]) {
  test(`${kind} retry availability matches the hub`, () => {
    const v = view();
    v.state.needsYou = [{ id: "T-1", kind, text: "Task", at: "2026-01-01T10:00:00Z" }];
    const rendered = ids(v.render(cx));
    assert.equal(rendered.includes("re-T-1"), kind === "task.failed");
    assert.equal(rendered.includes("ca-T-1"), true);
    v.onKey({ keystroke: "r" }, cx);
    assert.deepEqual(v.calls, kind === "task.failed" ? [["POST", "/tasks/T-1/status", { status: "queued" }]] : []);
    v.calls = [];
    v.resolve(cx, v.selectedItem(), "retry");
    assert.equal(v.calls.length, kind === "task.failed" ? 1 : 0);
    v.calls = [];
    v.onKey({ keystroke: "c" }, cx);
    assert.deepEqual(v.calls, [["POST", "/tasks/T-1/status", { status: "cancelled" }]]);
  });
}

for (const mode of ["dispatch", "message"]) {
  test(`${mode} keeps the removed id when a resident with the same name is added`, () => {
    const v = view();
    v.edit(mode);
    v.state.residents = [{ id: "replacement", name: "First", wake: { type: "none" } }];
    v.announce();
    v.input.set_value("Hello");
    v.submit(cx);
    assert.deepEqual(v.calls, mode === "dispatch"
      ? [["POST", "/tasks", { to: "first", title: "Hello", body: undefined }]]
      : [["POST", "/residents/first/message", { text: "Hello" }]]);
    assert.equal(v.name("replacement"), "First");
  });
}

test("history shows the removed resident's name", () => {
  const v = view();
  v.state.residents = [{ id: "new-id", name: "New name", wake: { type: "none" } }];
  v.state.residentNames = { first: "First", "new-id": "New name" };
  assert.equal(v.name("first"), "First");
  assert.equal(v.name("new-id"), "New name");
});
