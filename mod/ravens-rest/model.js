// The guild hall's world model: herdr-core terminals become adventurers at tables in halls.
// Pure functions of the live data handed in, without "herdr" imports, so `node --test` runs them.

export const CLASSES = ["mage", "ranger", "bard", "apprentice"];
const CLASS_OF_PROGRAM = { claude: "mage", codex: "ranger", baton: "bard" };
export const CLASS_NAME = { mage: "Mage", ranger: "Ranger", bard: "Bard", apprentice: "Apprentice" };
export const CLASS_LABEL = "ravens.class";

// What a terminal's agent is doing, in the setting's words: blocked needs you, error is hurt.
export const MOOD = { blocked: "needs", error: "hurt", working: "working", done: "done", idle: "idle" };
export const MOOD_WORD = { needs: "Needs you", hurt: "Hurt", working: "Working", done: "Done", idle: "Resting", plain: "Running" };
const URGENCY = { needs: 0, hurt: 1, done: 2, working: 3, idle: 4, plain: 5 };

// The ravens.class label wins; without it the program decides, and a plain terminal is an apprentice.
export function classOf(labels, program) {
  const want = labels?.[CLASS_LABEL];
  if (CLASSES.includes(want)) return want;
  if (!program?.agent) return "apprentice";
  return CLASS_OF_PROGRAM[program.key] ?? "mage";
}

export const machineOf = id => (id.includes("/") ? id.slice(0, id.indexOf("/")) : null);
export const waiting = a => a.mood === "needs" || a.mood === "hurt";

// Every live terminal as an adventurer, placed in the space its pane or labels (or its parent's) put it in.
export function adventurers(live) {
  const steps = adventurerSteps(live);
  for (;;) { const r = steps.next(); if (r.done) return r.value; }
}

// The same, pausing every STEP terminals, so a large fleet can be built across frames.
export const STEP = 128;
export function* adventurerSteps({ spaces, panes, terminals, agents }) {
  const tabs = new Map(spaces.flatMap(space => (space.tabs ?? []).map(tab => [tab.id, { tab, space }])));
  const bySpace = new Map(spaces.map(space => [space.id, space]));
  const byPane = new Map(panes.filter(p => p.terminal).map(p => [p.terminal, p]));
  const byAddress = new Map(terminals.map(t => [t.address, t]));
  const byAgent = new Map(agents.map(a => [a.address, a]));
  const places = new Map();
  function place(t) {
    const trail = [];
    let found;
    while (t && !trail.includes(t.address)) {
      if (places.has(t.address)) { found = places.get(t.address); break; }
      trail.push(t.address);
      const prefix = t.address.slice(0, t.address.lastIndexOf("/") + 1);
      const qualify = id => id && (id.includes("/") ? id : prefix + id);
      const tab = t.labels?.["herdr.tab"], group = t.labels?.["herdr.space"];
      found = tabs.get(byPane.get(t.address)?.tab) ?? tabs.get(qualify(tab));
      if (found) break;
      if (group || tab) { found = { space: bySpace.get(qualify(group)) }; break; }
      t = byAddress.get(t.parent);
    }
    for (const id of trail) places.set(id, found);
    return found ?? {};
  }
  const out = [];
  let count = 0;
  for (const t of terminals) {
    if (++count % STEP === 0) yield;
    if (t.state === "finished") continue;
    const { tab, space } = place(t);
    const pane = byPane.get(t.address), agent = byAgent.get(t.address);
    const raw = agent?.status ?? pane?.status ?? t.status;
    const status = typeof raw === "string" ? raw : raw?.state;
    const program = agent?.program ?? pane?.program ?? t.program ?? null;
    const report = t.report ?? {};
    const name = pane?.name || t.labels?.["shepherd.pane-name"] || t.name || tab?.name || program?.name || t.address;
    out.push({
      id: t.address, name, machine: machineOf(t.address), space: space ?? null, tab: tab ?? null, pane: pane?.pane ?? null,
      parent: t.parent ?? null, program, cls: classOf(t.labels, program),
      mood: (program?.agent && MOOD[status]) || (program?.agent ? "idle" : "plain"),
      since: agent?.since ?? t.status_ms ?? null, created: t.created_ms ?? null, launched: t.first_message?.sent === true,
      activity: [report.msg, report.title, pane?.title, t.title].find(v => typeof v === "string" && v.trim()) || "",
      cwd: pane?.cwd ?? t.cwd ?? t.foreground?.cwd ?? "", labels: t.labels ?? {},
    });
  }
  return out;
}

const HALL_NAMES = ["Great Hall", "Upper Gallery", "Attic", "Cellar", "Library", "Armory", "Chapel", "Stables"];

// One hall per machine, this computer first, in herdr's machine order; offline machines stay as closed doors.
export function halls(list, machines) {
  const names = [null, ...machines.map(m => m.name).filter(n => n !== null)];
  for (const a of list) if (!names.includes(a.machine)) names.push(a.machine);
  return names.map((machine, i) => {
    const here = list.filter(a => a.machine === machine);
    const info = machines.find(m => m.name === machine);
    return {
      machine, title: HALL_NAMES[i] ?? "Hall " + (i + 1), where: machine ?? "This computer",
      open: machine === null || !info || info.layout !== "unavailable",
      adventurers: here, needs: here.filter(waiting).length, tables: tables(here),
    };
  });
}

// One table per space, the most urgent first; terminals in no space share the back room's table.
export function tables(list) {
  const by = new Map();
  for (const a of list) {
    const key = a.space?.id ?? "";
    if (!by.has(key)) by.set(key, { id: key || "back-room", space: a.space?.name ?? "Back room", adventurers: [] });
    by.get(key).adventurers.push(a);
  }
  const rank = a => URGENCY[a.mood] ?? 9;
  const out = [...by.values()];
  for (const t of out) {
    t.adventurers.sort((x, y) => rank(x) - rank(y) || String(x.name).localeCompare(String(y.name)));
    t.needs = t.adventurers.filter(waiting).length;
    t.working = t.adventurers.filter(a => a.mood === "working").length;
    t.top = Math.min(...t.adventurers.map(rank));
  }
  return out.sort((x, y) => x.top - y.top || (x.id === "back-room") - (y.id === "back-room") || x.space.localeCompare(y.space));
}

// Where the tables stand on the stage: two beside the hearth at the back, two or three in front.
// A table's box is 280 wide; what shows (its shadow and plate) spans 30..250 of it.
export const FOOT = [30, 250];
export function seats(width, height) {
  // The front row's bubbles start 4 below its top; they stay under the back row's plate (236 down).
  const w = 280, front = Math.min(420, height - 240), back = Math.max(40, Math.min(170, front - 250));
  const side = Math.max(-FOOT[0], Math.min(Math.round(width * 0.01), Math.round(width / 2 - 76 - FOOT[1])));
  const fronts = (width >= 900 ? [0.2, 0.5, 0.8] : [0.25, 0.75]).map(f => {
    const x = Math.round(width * f - w / 2);
    return { x: Math.max(-FOOT[0], Math.min(width - FOOT[1], x)), y: front };
  });
  return [{ x: side, y: back, back: true }, { x: width - w - side, y: back, back: true }, ...fronts];
}

// The quest board: the guild's writs and petitions first, then what adventurers ask, then their reports.
// `dry` gives an adventurer's empty account, if that is why it stopped.
export function board(list, gate, dry = () => null) {
  const cards = [];
  for (const n of gate?.needsYou ?? []) {
    const from = gate.residentNames?.[n.from] ?? n.from;
    const at = Date.parse(n.at) || null;
    if (n.kind === "approval") cards.push({ key: "w-" + n.id, kind: "Writ", plain: "Approval needed", text: n.text, from: "From " + from + ", a traveler", at, need: n, sealed: true });
    else if (n.kind === "connect") cards.push({ key: "c-" + n.id, kind: "Writ", plain: "Wants to join", text: n.text, from: "At the gate", at, need: n });
    else if (n.kind === "question") cards.push({ key: "q-" + n.id, kind: "Petition", plain: "Question", text: n.text, from: "From " + from + ", a traveler", at, need: n });
    else cards.push({ key: "n-" + n.id, kind: "Report", plain: n.kind === "notice" ? "Notice" : "Task update", text: n.text, from: "From " + from, at, need: n });
  }
  for (const a of list) {
    const where = a.space?.name ? " · " + a.space.name : "";
    const out = waiting(a) && dry(a);
    if (out) cards.push({ key: "a-" + a.id, kind: "Petition", plain: "Out of mead", text: "Its " + out.label + " cask is empty" + (out.resets ? "; it refills in " + out.resets : "") + ".", from: "From " + a.name + where, at: a.since, adventurer: a.id });
    else if (a.mood === "needs") cards.push({ key: "a-" + a.id, kind: "Petition", plain: "Question", text: a.activity || "Waiting for your answer.", from: "From " + a.name + where, at: a.since, adventurer: a.id });
    else if (a.mood === "hurt") cards.push({ key: "a-" + a.id, kind: "Petition", plain: "Hurt, needs a look", text: a.activity || "Stopped with an error.", from: "From " + a.name + where, at: a.since, adventurer: a.id });
    else if (a.mood === "done") cards.push({ key: "a-" + a.id, kind: "Report", plain: "Waiting for your review", text: a.activity || "Finished.", from: "From " + a.name + where, at: a.since, adventurer: a.id });
  }
  const order = { Writ: 0, Petition: 1, Report: 2 };
  return cards.sort((x, y) => order[x.kind] - order[y.kind] || (order[x.kind] < 2 ? (x.at ?? 0) - (y.at ?? 0) : (y.at ?? 0) - (x.at ?? 0)));
}

// While you were away: each change since the last look, oldest first; working and done back and forth is one row.
// An empty account (`dry`) explains only an adventurer's latest stop.
export function away(log, byId, from, to, dry = () => false) {
  const what = s => s === "working" ? "started working" : s === "done" ? "finished" : s === "blocked" ? "asks you" : s === "error" ? "is hurt" : null;
  const rows = [], open = new Map();
  const seen = log.filter(e => e.at > from && e.at <= to && byId.has(e.id) && what(e.s)).sort((a, b) => a.at - b.at);
  const last = new Map(seen.map(e => [e.id, e]));
  const say = e => (e.s === "blocked" || e.s === "error") && last.get(e.id) === e && dry(byId.get(e.id)) ? "ran out of mead" : what(e.s);
  for (const e of seen) {
    const busy = e.s === "working" || e.s === "done", row = open.get(e.id);
    if (busy && row) { row.end = e; row.runs += e.s === "working" ? 1 : 0; continue; }
    const next = { id: e.id, end: e, runs: e.s === "working" ? 1 : 0 };
    rows.push(next);
    open.set(e.id, busy ? next : null);
  }
  return rows.sort((a, b) => a.end.at - b.end.at).slice(-30).map(r => ({
    id: r.id, at: r.end.at, s: r.end.s,
    text: byId.get(r.id).name + " " + (r.runs < 2 ? say(r.end) : "worked " + r.runs + " times and " + (r.end.s === "done" ? "finished" : "is working")) + ".",
  }));
}

// Working this long without a change is worth a look; idle this long, alone, it only needs to show it is there.
export const STUCK_MS = 45 * 60000, REST_MS = 30 * 60000;
export const stuck = (a, now) => a.mood === "working" && Number.isFinite(a.since) && now - a.since > STUCK_MS;
export const resting = (a, now) => a.mood === "idle" && Number.isFinite(a.since) && now - a.since > REST_MS;

// Agents in the same folder share one checkout; two working there can overwrite each other.
export function checkoutOf(a) {
  const tree = a.cwd.match(/^(.*?\/\.worktrees\/[^/]+)/) ?? a.cwd.match(/^(.*?\/\.herdr\/worktrees\/[^/]+\/[^/]+)/);
  return a.cwd ? (a.machine ?? "") + ":" + (tree ? tree[1] : a.cwd) : null;
}
export function collisions(list) {
  const working = new Map();
  for (const a of list) if (a.mood === "working" && checkoutOf(a)) {
    const key = checkoutOf(a);
    working.set(key, [...(working.get(key) ?? []), a.id]);
  }
  return new Set([...working.values()].filter(ids => ids.length > 1).flat());
}

// Its sub-agents on any depth, depth first, with how deep each sits.
export function family(a, list, depth = 1, seen = new Set([a.id])) {
  const out = [];
  for (const k of list) if (k.parent === a.id && !seen.has(k.id)) {
    seen.add(k.id);
    out.push({ a: k, depth }, ...family(k, list, depth + 1, seen));
  }
  return out;
}

// The header's filters; a filter dims everyone else and keeps only the tables it touches.
export const FILTERS = [
  { id: "wait", label: "Needs you", test: a => waiting(a) },
  { id: "working", label: "Working", test: a => a.mood === "working" },
  { id: "clash", label: "Clash", test: (a, clash) => clash.has(a.id) },
  { id: "hidden", label: "Hidden", test: a => !a.space },
];

// Whether every typed word is in its name, space or machine (with `all`, its program and activity too).
const fits = (a, words, all) => {
  const hay = [a.name, a.space?.name, a.machine ?? "This computer", all && a.program?.name, all && a.activity].join(" ").toLowerCase();
  return words.every(w => hay.includes(w));
};
const wordsOf = text => String(text).trim().toLowerCase().split(/\s+/).filter(Boolean);

// What `/` finds: names starting with the first word first, then the most recently changed.
export function search(list, text) {
  const words = wordsOf(text);
  if (!words.length) return [];
  const first = a => String(a.name).toLowerCase().startsWith(words[0]) ? 0 : 1;
  return list.filter(a => fits(a, words, true)).sort((x, y) => first(x) - first(y) || (y.since ?? 0) - (x.since ?? 0)).slice(0, 8);
}

// Who the open adventurer's words can go to: agents matching the search, its space first, then its machine.
export function candidates(list, a, text) {
  const words = wordsOf(text);
  const near = x => x.space?.id && x.space.id === a.space?.id ? 0 : x.machine === a.machine ? 1 : 2;
  return list.filter(x => x.id !== a.id && x.program?.agent && fits(x, words))
    .sort((x, y) => near(x) - near(y) || (y.since ?? 0) - (x.since ?? 0)).slice(0, 6);
}

// Mead: what an account has least of, its dry window, and time until a moment, the way the hall says them.
export const least = acct => acct.windows.reduce((m, w) => (w.left === null ? m : Math.min(m ?? 101, w.left)), null);
export function inTime(ms, now) {
  if (!ms) return "";
  const m = Math.max(0, Math.round((ms - now) / 60000));
  return m < 60 ? m + "m" : m < 48 * 60 ? Math.floor(m / 60) + "h " + (m % 60) + "m" : Math.round(m / 1440) + "d";
}
export function spent(acct, now) {
  const w = acct?.windows.filter(w => w.left === 0).sort((x, y) => (y.resets ?? 0) - (x.resets ?? 0))[0];
  return w ? { label: w.label, resets: inTime(w.resets, now) } : null;
}
export const accountOf = (accounts, id) => accounts?.find(acct => Array.isArray(acct?.users) && acct.users.includes(id)) ?? null;

// Token counts the way the agents print them: 412k, 1M.
export const kilo = n => n >= 1e6 ? +(n / 1e6).toFixed(n % 1e6 ? 1 : 0) + "M" : n >= 1000 ? Math.round(n / 1000) + "k" : String(Math.max(0, n));
