// Run: node --test mod/ravens-rest/test/
import { test } from "node:test";
import assert from "node:assert/strict";
import { FOOT, adventurers, away, board, classOf, halls, seats, tables } from "../model.js";

const claude = { key: "claude", name: "Claude Code", agent: true };
const codex = { key: "codex", name: "Codex", agent: true };
const shell = { key: "zsh", name: "zsh", agent: false };

test("the ravens.class label picks the class; the program decides without it", () => {
  assert.equal(classOf({ "ravens.class": "bard" }, claude), "bard");
  assert.equal(classOf({ "ravens.class": "dragon" }, claude), "mage");
  assert.equal(classOf({}, codex), "ranger");
  assert.equal(classOf({}, { key: "baton", agent: true }), "bard");
  assert.equal(classOf({}, { key: "gemini", agent: true }), "mage");
  assert.equal(classOf({ "ravens.class": "mage" }, shell), "mage");
  assert.equal(classOf({}, shell), "apprentice");
  assert.equal(classOf(undefined, null), "apprentice");
});

const live = () => ({
  spaces: [{ id: "s1", name: "hq", tabs: [{ id: "tab1", name: "lead" }] }, { id: "vps/s2", name: "api", tabs: [] }],
  panes: [{ pane: "p1", tab: "tab1", terminal: "t1", name: "lead", status: "blocked", program: claude, cwd: "/hq" }],
  agents: [{ address: "t1", status: "blocked", since: 100, program: claude }],
  terminals: [
    { address: "t1", state: "live", labels: {}, program: claude },
    { address: "t2", state: "live", parent: "t1", status: "working", labels: {}, program: codex, name: "rev", first_message: { sent: true }, created_ms: 50 },
    { address: "t3", state: "finished", labels: {}, program: shell },
    { address: "vps/t4", state: "live", labels: { "herdr.space": "s2", "ravens.class": "bard" }, program: claude, status: "done" },
    { address: "t5", state: "live", labels: {}, program: shell, name: "server" },
  ],
});

test("adventurers sit where their pane, label or parent puts them, finished ones leave", () => {
  const list = adventurers(live());
  assert.deepEqual(list.map(a => a.id), ["t1", "t2", "vps/t4", "t5"]);
  const [lead, rev, remote, server] = list;
  assert.equal(lead.space.name, "hq");
  assert.equal(lead.mood, "needs");
  assert.equal(rev.space.name, "hq", "a child without a pane sits with its parent");
  assert.equal(rev.cls, "ranger");
  assert.equal(rev.mood, "working");
  assert.equal(remote.machine, "vps");
  assert.equal(remote.space.name, "api", "remote labels omit the machine prefix");
  assert.equal(remote.cls, "bard");
  assert.equal(server.space, null);
  assert.equal(server.mood, "plain");
});

test("halls: this computer first, then each machine, offline ones closed", () => {
  const list = adventurers(live());
  const h = halls(list, [{ name: null, layout: "ready" }, { name: "vps", layout: "ready" }, { name: "pi", layout: "unavailable" }]);
  assert.deepEqual(h.map(x => [x.title, x.where, x.open, x.adventurers.length, x.needs]),
    [["Great Hall", "This computer", true, 3, 1], ["Upper Gallery", "vps", true, 1, 0], ["Attic", "pi", false, 0, 0]]);
  assert.deepEqual(h[0].tables.map(t => [t.space, t.needs, t.working]), [["hq", 1, 1], ["Back room", 0, 0]]);
});

test("tables put the most urgent first and the back room last among equals", () => {
  const a = (id, space, mood) => ({ id, name: id, space: space && { id: space, name: space }, mood });
  const t = tables([a("x", null, "idle"), a("y", "b", "idle"), a("z", "c", "done"), a("w", "c", "needs")]);
  assert.deepEqual(t.map(x => x.space), ["c", "b", "Back room"]);
  assert.deepEqual(t[0].adventurers.map(x => x.id), ["w", "z"]);
});

test("seats keep the hearth clear and fit the stage", () => {
  for (const [w, h] of [[1280, 760], [1000, 600], [900, 600], [640, 560]]) {
    const s = seats(w, h), foot = p => [p.x + FOOT[0], p.x + FOOT[1]];
    assert.equal(s.length, w >= 900 ? 5 : 4);
    for (const p of s) {
      const [l, r] = foot(p);
      assert.ok(l >= 0 && r <= w, `table at ${l}..${r} fits ${w}`);
      assert.ok(p.y >= 40 && p.y + 240 <= h, `y ${p.y} in ${h}`);
    }
    for (const p of s.filter(p => p.back)) {
      const [l, r] = foot(p);
      assert.ok(r <= w / 2 - 72 || l >= w / 2 + 72, `back table ${l}..${r} leaves the hearth in ${w}`);
    }
    for (const p of s.filter(p => !p.back)) assert.ok(p.y + 4 >= s[0].y + 236, `front row clears the back plates in ${h}`);
    const front = s.filter(p => !p.back).map(foot);
    for (let i = 1; i < front.length; i++) assert.ok(front[i][0] >= front[i - 1][1], `front tables apart in ${w}`);
  }
});

test("the board pins writs, then petitions oldest first, then reports newest first", () => {
  const list = [
    { id: "t1", name: "lead", mood: "done", since: 5, activity: "Review ready" },
    { id: "t2", name: "rev", mood: "needs", since: 9, activity: "Run tests?" },
    { id: "t3", name: "ops", mood: "hurt", since: 3 },
    { id: "t4", name: "idle", mood: "idle", since: 1 },
  ];
  const gate = { residentNames: { r1: "Dots" }, needsYou: [
    { kind: "question", id: "q1", from: "r1", text: "Which date?", at: "1970-01-01T00:00:00.002Z" },
    { kind: "approval", id: "a1", from: "r1", text: "Send the email?", at: "1970-01-01T00:00:00.008Z" },
  ] };
  const b = board(list, gate);
  assert.deepEqual(b.map(c => c.kind + ":" + (c.adventurer ?? c.need.id)), ["Writ:a1", "Petition:q1", "Petition:t3", "Petition:t2", "Report:t1"]);
  assert.equal(b[0].from, "From Dots, a traveler");
  assert.equal(b[2].text, "Stopped with an error.");
  assert.deepEqual(board([], null), []);
});

test("away folds working and done back and forth into one row per adventurer", () => {
  const byId = new Map([["t1", { name: "lead" }], ["t2", { name: "rev" }]]);
  const log = [
    { id: "t1", s: "working", at: 10 }, { id: "t1", s: "done", at: 20 }, { id: "t1", s: "working", at: 30 }, { id: "t1", s: "done", at: 40 },
    { id: "t2", s: "blocked", at: 25 }, { id: "t9", s: "done", at: 26 }, { id: "t2", s: "done", at: 5 },
  ];
  assert.deepEqual(away(log, byId, 8, 50).map(r => r.text), ["rev asks you.", "lead worked 2 times and finished."]);
});
