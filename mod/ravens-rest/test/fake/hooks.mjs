// Maps the app's built-in modules to the fakes beside this file, for render tests under node.
const fakes = { "gpui-kit": "kit.mjs", "gpui-base": "kit.mjs", herdr: "herdr.mjs" };
export async function resolve(spec, ctx, next) {
  if (fakes[spec]) return { url: new URL(fakes[spec], import.meta.url).href, shortCircuit: true };
  return next(spec, ctx);
}
