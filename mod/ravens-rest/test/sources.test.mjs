// Run: node --test mod/ravens-rest/test/
import { test } from "node:test";
import assert from "node:assert/strict";
import { OwnEvents, Templates, first, launchHandoff, parseStatus, shepherdEvents, shepherdGit, shepherdHandoff, shepherdQuota, shepherdSession, traveler } from "../sources.js";

test("the first source with an answer wins; none means leave it out", () => {
  const f = first(() => null, () => undefined, x => x * 2, () => 9);
  assert.equal(f(4), 8);
  assert.equal(first(() => null)(), null);
});

test("Shepherd's shared data counts only when it is there", () => {
  const shared = data => key => data[key];
  assert.equal(shepherdQuota(shared({}))(), null);
  assert.equal(shepherdQuota(shared({ "shepherd.quota.accounts": [] }))(), null);
  assert.deepEqual(shepherdQuota(shared({ "shepherd.quota.accounts": [{ name: "Claude" }] }))(), [{ name: "Claude" }]);
  assert.equal(shepherdEvents(shared({}))(), null);
  assert.deepEqual(shepherdGit(shared({ "shepherd.spaces.git": { s1: { branch: "main" } } }))("s1"), { branch: "main" });
  assert.equal(shepherdGit(shared({}))("s1"), null);
  assert.equal(shepherdGit(shared({}))(undefined), null);
});

test("session labels: context used becomes context left; bad JSON is no session", () => {
  assert.deepEqual(shepherdSession({ labels: { "shepherd.session": JSON.stringify({ model: "Opus", ctx: 30, fast: true }) } }),
    { model: "Opus", effort: null, fast: true, left: 70, tokens: null, size: null, pr: null });
  assert.equal(shepherdSession({ labels: { "shepherd.session": "{oops" } }), null);
  assert.equal(shepherdSession({ labels: {} }), null);
});

test("handoffs: Shepherd's receipt on the same machine, else the launching parent", () => {
  const byId = new Map([["vps/t1", {}], ["vps/t2", {}], ["t3", {}]]);
  const kid = { id: "vps/t2", parent: "vps/t1", launched: true, created: 7, labels: { "shepherd.handoff": JSON.stringify({ from: "t1", title: "Review", at: 9 }) } };
  assert.deepEqual(shepherdHandoff(kid, byId), { from: "vps/t1", to: "vps/t2", title: "Review", at: 9 });
  assert.deepEqual(launchHandoff(kid, byId), { from: "vps/t1", to: "vps/t2", title: "Launch task", at: 7 });
  assert.equal(shepherdHandoff({ ...kid, labels: {} }, byId), null);
  assert.equal(launchHandoff({ ...kid, launched: false }, byId), null);
});

test("the hall's own log records each change once and keeps three days", () => {
  const store = new Map();
  const ls = { getItem: k => store.get(k) ?? null, setItem: (k, v) => store.set(k, v) };
  const log = new OwnEvents(ls);
  assert.equal(log.read(), null);
  log.observe([{ id: "t1", mood: "working", since: 10 }, { id: "t2", mood: "plain" }], 100);
  log.observe([{ id: "t1", mood: "working", since: 10 }], 200);
  log.observe([{ id: "t1", mood: "needs", since: null }], 300);
  assert.deepEqual(log.read(), [{ id: "t1", s: "working", at: 10 }, { id: "t1", s: "blocked", at: 300 }]);
  assert.deepEqual(new OwnEvents(ls).read(), log.read(), "it survives a reopen");
  log.observe([{ id: "t1", mood: "done", since: 4 * 86400000 }], 4 * 86400000);
  assert.deepEqual(log.read(), [{ id: "t1", s: "done", at: 4 * 86400000 }]);
});

test("git status v2: branch, ahead, behind and changed files", () => {
  const s = "# branch.oid abc\n# branch.head main\n# branch.upstream origin/main\n# branch.ab +2 -1\n"
    + "1 .M N... 100644 100644 100644 h1 h2 src/my file.js\n1 D. N... 100644 000000 000000 h1 h2 old.js\n"
    + "2 R. N... 100644 100644 100644 h1 h2 R100 new.js\tmoved.js\nu UU N... 1 2 3 4 h1 h2 h3 both.js\n? notes.txt\n";
  assert.deepEqual(parseStatus(s), { branch: "main", upstream: "origin/main", ahead: 2, behind: 1, dirty: 5, files: [
    { path: "src/my file.js", mark: "modified" }, { path: "old.js", mark: "deleted" }, { path: "new.js", mark: "renamed" },
    { path: "both.js", mark: "conflict" }, { path: "notes.txt", mark: "new" }] });
  assert.equal(parseStatus("# branch.head dev\n").upstream, null, "never pushed");
});

test("travelers: a failed wake keeps them out, events need a subscription", () => {
  const now = Date.parse("2026-12-15T10:00:00Z");
  assert.equal(traveler({ kind: "claude", lastWake: { ok: false } }, now).state, "Can't get in");
  assert.equal(traveler({ kind: "chatgpt", wake: { type: "mcp_events" }, subscribed: true }, now).state, "On call");
  assert.equal(traveler({ kind: "chatgpt", wake: { type: "mcp_events" }, subscribed: false }, now).tone, "warn");
  assert.equal(traveler({ kind: "meta", unacked: 2 }, now).state, "2 letters waiting");
  assert.equal(traveler({ kind: "meta", lastSeenAt: "2026-12-15T08:00:00Z" }, now).state, "Seen 2h ago");
  assert.equal(traveler({ kind: "x" }, now).vendor, "x");
});

test("templates load once per machine, through hc exec on another machine", async () => {
  const calls = [], t = new Templates(), cx = { notify() {}, timer: { after() {} } };
  const hc = async args => { calls.push(args); return { code: 0, stdout: JSON.stringify({ templates: [{ name: "review", description: "Reviews a PR" }] }) }; };
  await t.load(null, hc, cx); await t.load(null, hc, cx); await t.load("vps", hc, cx);
  assert.deepEqual(calls, [["templates", "--json"], ["exec", "--on", "vps", "hc", "templates", "--json"]]);
  assert.deepEqual(t.get("vps"), [{ name: "review", about: "Reviews a PR" }]);
  const bad = new Templates();
  let retry = null;
  await bad.load("gone", async () => { throw new Error("unreachable"); }, { notify() {}, timer: { after: (ms, f) => { retry = ms; f(); } } });
  assert.equal(retry, 60000);
  assert.deepEqual(bad.get("gone"), [], "an unreachable machine has no templates and is asked again later");
});
