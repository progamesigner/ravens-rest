// From progamesigner/shepherd mods/shepherd-overview/changes.js.
// An agent's changed files as a tree: each folder once, with how many paths changed under it
// and their lines, then its files. No host imports, so tests run in node.

// files: [{ path, mark, add?, del? }] (paths from the repo's top). folded: Set of folder paths.
// -> [{ dir: true, path, name, depth, count, add, del, open } | { dir: false, ...file, name, depth }]
export function changeRows(files, folded = new Set()) {
  const root = { dirs: new Map(), files: [] };
  for (const f of files) {
    const parts = f.path.replace(/\/$/, "").split("/");
    let node = root;
    for (const part of parts.slice(0, -1)) node = node.dirs.get(part) ?? node.dirs.set(part, { dirs: new Map(), files: [] }).get(part);
    node.files.push({ ...f, name: parts.at(-1) + (f.path.endsWith("/") ? "/" : "") });
  }
  // A folder holding only one folder reads as one row: "src/search".
  const sum = (node) => {
    let count = node.files.length, add = 0, del = 0;
    for (const f of node.files) { add += f.add ?? 0; del += f.del ?? 0; }
    for (const d of node.dirs.values()) { const s = sum(d); count += s.count; add += s.add; del += s.del; }
    return Object.assign(node, { count, add, del });
  };
  sum(root);
  const out = [];
  const walk = (node, prefix, depth) => {
    for (const [name, d] of [...node.dirs].sort(([a], [b]) => a.localeCompare(b))) {
      let label = name, at = d;
      while (at.files.length === 0 && at.dirs.size === 1) { const [[n, next]] = at.dirs; label += "/" + n; at = next; }
      const path = prefix ? prefix + "/" + label : label, open = !folded.has(path);
      out.push({ dir: true, path, name: label, depth, count: d.count, add: d.add, del: d.del, open });
      if (open) walk(at, path, depth + 1);
    }
    for (const f of [...node.files].sort((a, b) => a.name.localeCompare(b.name))) out.push({ dir: false, ...f, depth });
  };
  walk(root, "", 0);
  return out;
}
