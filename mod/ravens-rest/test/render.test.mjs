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
  v.screen = { id: "t1", message: ["● Tests pass.", "", "Run the full suite?"], question: "Run it?", options: [{ n: "1", label: "Yes", recommended: true }], extras: [], limit: null };
  v.hover = { id: "t2", x: 300, y: 200 };
  const words = text(v.render({ notify() {} })).join("\n");
  for (const want of ["lead", "Mage · Claude Code", "Needs you", "Opus", "60% of its context left", "⎇ main", "↑1", "±2 changed", "Mead · Claude: 5h 14%",
    "Run it?", "Yes  (recommended)", "Send", "Go to terminal", "Click to open"])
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
