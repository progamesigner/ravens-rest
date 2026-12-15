// An element that takes any builder call and remembers its text and images, so a test can read the tree.
export function element(kind, arg) {
  const node = { kind, arg, kids: [], calls: [] };
  const proxy = new Proxy(node, {
    get(target, key) {
      if (key in target) return target[key];
      if (typeof key === "symbol") return undefined;
      return (...args) => {
        target.calls.push(key);
        if (key === "child") target.kids.push(args[0]);
        if (key === "children") target.kids.push(...args[0]);
        if (key === "when" && args[0]) args[1](proxy);
        return proxy;
      };
    },
  });
  return proxy;
}
export const div = () => element("div");
export const image = path => element("image", path);
export const svg = path => element("svg", path);
export const Popup = { new: () => element("popup") };
export const h_flex = () => element("h_flex");
export const v_flex = () => element("v_flex");
export class View {}
const state = () => ({ value: () => "", set_value() {}, on() {}, focus() {} });
export const InputState = { new: state };
export const TextareaState = { new: state };
export const Input = { new: () => element("input") };
export const Textarea = { new: () => element("textarea") };
export function text(node) {
  if (node === null || node === undefined || node === false) return [];
  if (typeof node === "string") return [node];
  return [...(node.kind === "image" ? ["[" + node.arg + "]"] : []), ...node.kids.flatMap(text)];
}
