// Run: node --test mod/ravens-rest/test/ (the fakes load through test/fake/hooks.mjs)
import { register } from "node:module";
import { test } from "node:test";
import assert from "node:assert/strict";

register("./fake/hooks.mjs", import.meta.url);
const { live } = await import("herdr");
const { text } = await import("gpui-kit");
const { default: RavensRest } = await import("../main.js");

const claude = { key: "claude", name: "Claude Code", agent: true }, codex = { key: "codex", name: "Codex", agent: true };
const store = new Map();
globalThis.localStorage = { getItem: k => store.get(k) ?? null, setItem: (k, v) => store.set(k, v), removeItem: k => store.delete(k) };

function hall() {
  Object.assign(live, {
    spaces: [{ id: "s1", name: "hq", tabs: [{ id: "tab1", name: "lead" }] }, { id: "s2", name: "mneme", tabs: [] }],
    panes: [{ pane: "p1", tab: "tab1", terminal: "t1", name: "lead", program: claude, cwd: "/hq" }],
    agents: [{ address: "t1", status: "blocked", since: Date.now() - 120000, program: claude }],
    terminals: [
      { address: "t1", state: "live", labels: { "shepherd.session": JSON.stringify({ model: "Opus", ctx: 40 }) }, program: claude, report: { msg: "Run the full suite?" } },
      { address: "t2", state: "live", parent: "t1", status: "working", labels: { "herdr.space": "s2" }, program: codex, name: "rev", first_message: { sent: true }, created_ms: Date.now() },
      { address: "t3", state: "live", labels: { "herdr.space": "s2" }, status: "done", program: claude, name: "docs" },
      { address: "vps/t4", state: "live", labels: { "ravens.class": "bard" }, status: "error", program: claude },
    ],
    machines: [{ name: null, layout: "ready" }, { name: "vps", layout: "ready" }],
    shared: {
      "shepherd.quota.accounts": [{ key: "c", name: "Claude", users: ["t1"], windows: [{ label: "5h", left: 14, resets: Date.now() + 3600000, span: 18000000, out: Date.now() + 600000 }] }],
      "shepherd.events": [{ id: "t1", s: "blocked", at: Date.now() - 100000 }],
      "shepherd.spaces.git": { s1: { branch: "main", ahead: 1, behind: 0, dirty: 2 } },
    },
  });
}

function view() {
  const v = new RavensRest();
  store.set("seen", String(Date.now() - 3600000));
  v.init({}, { focus_handle: () => ({ focus() {} }) });
  return v;
}

test("the hall renders tables, the board, the away list, mead and the gate", () => {
  hall();
  const v = view();
  v.gate.state = { seq: 1, residentNames: { r1: "Dots" }, needsYou: [{ kind: "approval", id: "a1", from: "r1", text: "Send the email?", at: new Date().toISOString() }],
    residents: [{ id: "r1", name: "Dots", kind: "chatgpt", wake: { type: "mcp_events" }, subscribed: true }, { id: "r2", name: "Duet", kind: "claude", lastWake: { ok: false, detail: "timeout" } }] };
  const words = text(v.render({ notify() {} })).join("\n");
  for (const want of ["The Great Hall".slice(4), "hq", "mneme", "1 needs you", "Quest Board", "Writ", "Send the email?", "Petition", "Run the full suite?",
    "Report", "While you were away", "lead asks you.", "Mead · Quota", "Claude", "At the gate", "On call", "Can't get in", "[mods/ravens-rest/art/mage-still.png]",
    "[mods/ravens-rest/art/ranger-work.gif]", "[mods/ravens-rest/art/hall.png]"])
    assert.ok(words.includes(want), "missing " + want);
});

test("an open adventurer shows the sheet with its session, git and mead", () => {
  hall();
  const v = view();
  v.render({ notify() {} });
  v.selected = "t1";
  v.screen = { id: "t1", message: ["● Tests pass.", "", "Run the full suite?"], question: "Run it?", tabs: [],
    options: [{ n: "1", label: "Yes", recommended: true, about: "Takes ten minutes" }], extras: [{ n: "2", label: "Chat about this", kind: "chat" }], limit: null };
  v.hover = { id: "t2", x: 300, y: 200 };
  const words = text(v.render({ notify() {} })).join("\n");
  for (const want of ["lead", "Mage · Claude Code", "Waiting on you", "Opus", "60% of its context left", "⎇ main", "↑1", "2 changed", "Claude", "5h", "14%",
    "Run it?", "Yes", "Recommended", "Takes ten minutes", "chat about this", "Its party", "rev", "Party (1)", "Forward…", "Send",
    "Go to terminal", "Peek", "End party", "Click to open · right-click for more"])
    assert.ok(words.includes(want), "missing " + want);
});

test("without Shepherd or Heimdall the hall still renders and leaves those parts out", () => {
  hall();
  live.shared = {};
  const words = text(view().render({ notify() {} })).join("\n");
  assert.ok(words.includes("While you were away"));
  assert.ok(!words.includes("Mead · Quota"));
  assert.ok(!words.includes("At the gate"));
  live.terminals = []; live.agents = []; live.panes = [];
  assert.ok(text(view().render({ notify() {} })).join("\n").includes("The hall is quiet."));
});

test("filters dim and count; the mead pill lights a cask's drinkers; the help card lists the keys", () => {
  hall();
  const v = view();
  v.render({ notify() {} });
  let words = text(v.render({ notify() {} })).join("\n");
  for (const want of ["Needs you · 1", "Working · 1", "Clash · 0", "Hidden · 0", "Find", "Claude", "14%"]) assert.ok(words.includes(want), "missing " + want);
  v.hall = null;
  v.filter = "working";
  v.render({ notify() {} });
  assert.deepEqual(v.shownTables.map(t => t.space), ["mneme"], "a filter keeps only the tables it touches");
  v.filter = null;
  v.account = "c";
  v.render({ notify() {} });
  assert.deepEqual(v.shownTables.map(t => t.space), ["hq"], "a lit cask keeps its drinkers' tables");
  v.account = null;
  v.filter = "clash";
  assert.ok(text(v.render({ notify() {} })).join("\n").includes("Nobody here fits this filter."));
  v.filter = null;
  v.help = true;
  words = text(v.render({ notify() {} })).join("\n");
  for (const want of ["Keys of the hall", "Find an adventurer", "Next or previous waiting"]) assert.ok(words.includes(want), "missing " + want);
});

test("search finds by name or task; the menu offers what to start at a table", () => {
  hall();
  const v = view();
  v.render({ notify() {} });
  v.search = { value: () => "rev", set_value() {}, focus() {}, blur() {} };
  v.searching = true;
  assert.deepEqual(v.matches().map(a => a.id), ["t2"]);
  v.hall = null;
  assert.ok(text(v.render({ notify() {} })).join("\n").includes("rev"));
  v.searching = false;
  const a = v.byId.get("t1");
  v.agentsOn.set(null, [{ key: "claude", name: "Claude Code", installed: true, icon: "c.svg", tint: true, run: ["claude"] }]);
  v.menu = { key: "adv-t1", a, space: a.space, machine: null, cwd: a.cwd, x: 0, y: 0 };
  const words = text(v.menuView()).join("\n");
  for (const want of ["Open sheet", "Go to terminal", "Peek", "New at hq", "Terminal", "Claude Code", "Rename tab…", "End it and its party"])
    assert.ok(words.includes(want), "missing " + want);
});

test("the sheet shows changed files as a tree, forward picks, and an empty cask", () => {
  hall();
  const v = view();
  v.render({ notify() {} });
  v.selected = "t1";
  v.ownGit.cache.set("t1", { branch: "feat", upstream: null, ahead: 0, behind: 0, dirty: 2, top: "/hq", at: Date.now(),
    files: [{ path: "src/a.js", mark: "modified", add: 3, del: 1 }, { path: "src/b.js", mark: "deleted" }] });
  v.showFiles = true;
  v.mode = "forward";
  live.shared["shepherd.quota.accounts"][0].windows[0].left = 0;
  v.screen = { id: "t1", message: ["● Done."], question: null, tabs: [], options: [], extras: [], limit: null };
  const words = text(v.render({ notify() {} })).join("\n");
  for (const want of ["⎇ feat", "not pushed", "2 changed ▴", "Changed files", "src/", "a.js", "+3", "−1", "b.js",
    "Out of mead", "It ran out of mead", "Its 5h cask refills in", "rev", "docs", "Include its last words (1 lines)", "Pick who gets it"])
    assert.ok(words.includes(want), "missing " + want);
});

test("a large fleet: the first frame says so, the hall arrives a slice at a time, then holds for 3 s", () => {
  hall();
  live.terminals = Array.from({ length: 200 }, (_, i) => ({ address: "t" + i, state: "live", status: "idle", program: claude }));
  live.agents = []; live.panes = [];
  const queue = [], cx = { notify() {}, timer: { after: (ms, f) => queue.push([ms, f]) } };
  const v = view();
  assert.ok(text(v.render(cx)).join("\n").includes("Gathering the adventurers…"));
  while (queue.length && queue[0][0] < 1000) queue.shift()[1](cx);
  assert.equal(v.list.length, 200);
  live.terminals = live.terminals.slice(0, 150);
  v.render(cx);
  assert.equal(v.list.length, 200, "kept for 3 s instead of rebuilt every frame");
});

test("with Herdr's window hidden the hall stops marking seen and stops reading screens and git", async () => {
  hall();
  live.checking = false;
  live.calls = [];
  let tick;
  const v = new RavensRest();
  v.init({}, { focus_handle: () => ({ focus() {} }), timer: { every: (ms, f) => { tick = f; }, after() {} }, spawn() {}, notify() {} });
  v.render({ notify() {} });
  v.selected = "t1";
  v.readAt = 0;
  live.calls = [];
  store.set("seen", "1");
  live.visible = false;
  for (let i = 0; i < 4; i++) tick({ notify() {} });
  assert.equal(store.get("seen"), "1");
  assert.deepEqual(live.calls, []);
  live.visible = true;
  tick({ notify() {} });
  assert.notEqual(store.get("seen"), "1");
  assert.ok(live.calls.some(c => c[0] === "read"), "reads the open adventurer's screen again");
  live.checking = true;
});
