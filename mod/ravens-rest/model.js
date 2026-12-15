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
export function adventurers({ spaces, panes, terminals, agents }) {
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
  for (const t of terminals) {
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
export function board(list, gate) {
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
    if (a.mood === "needs") cards.push({ key: "a-" + a.id, kind: "Petition", plain: "Question", text: a.activity || "Waiting for your answer.", from: "From " + a.name + where, at: a.since, adventurer: a.id });
    else if (a.mood === "hurt") cards.push({ key: "a-" + a.id, kind: "Petition", plain: "Hurt, needs a look", text: a.activity || "Stopped with an error.", from: "From " + a.name + where, at: a.since, adventurer: a.id });
    else if (a.mood === "done") cards.push({ key: "a-" + a.id, kind: "Report", plain: "Waiting for your review", text: a.activity || "Finished.", from: "From " + a.name + where, at: a.since, adventurer: a.id });
  }
  const order = { Writ: 0, Petition: 1, Report: 2 };
  return cards.sort((x, y) => order[x.kind] - order[y.kind] || (order[x.kind] < 2 ? (x.at ?? 0) - (y.at ?? 0) : (y.at ?? 0) - (x.at ?? 0)));
}

// While you were away: each change since the last look, oldest first; working and done back and forth is one row.
export function away(log, byId, from, to) {
  const what = s => s === "working" ? "started working" : s === "done" ? "finished" : s === "blocked" ? "asks you" : s === "error" ? "is hurt" : null;
  const rows = [], open = new Map();
  for (const e of log.filter(e => e.at > from && e.at <= to && byId.has(e.id) && what(e.s)).sort((a, b) => a.at - b.at)) {
    const busy = e.s === "working" || e.s === "done", row = open.get(e.id);
    if (busy && row) { row.end = e; row.runs += e.s === "working" ? 1 : 0; continue; }
    const next = { id: e.id, end: e, runs: e.s === "working" ? 1 : 0 };
    rows.push(next);
    open.set(e.id, busy ? next : null);
  }
  return rows.sort((a, b) => a.end.at - b.end.at).slice(-30).map(r => ({
    id: r.id, at: r.end.at, s: r.end.s,
    text: byId.get(r.id).name + " " + (r.runs < 2 ? what(r.end.s) : "worked " + r.runs + " times and " + (r.end.s === "done" ? "finished" : "is working")) + ".",
  }));
}
