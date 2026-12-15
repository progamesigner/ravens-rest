// Where the hall's extra facts come from. Each fact is a chain of providers, tried in order: the first
// non-null answer wins, and null means the hall leaves that part out. Shepherd's shared data comes first
// when it is there; Raven's Rest needs none of it. To add or swap a source, change a chain below.

export const first = (...providers) => (...args) => {
  for (const p of providers) {
    const v = p(...args);
    if (v !== undefined && v !== null) return v;
  }
  return null;
};

const json = raw => {
  if (typeof raw !== "string" || !raw) return null;
  try { return JSON.parse(raw); } catch { return null; }
};

// Model, effort and context: Shepherd's status line reporter labels each terminal with them.
export const shepherdSession = a => {
  const s = json(a.labels?.["shepherd.session"]);
  return s && { model: s.model ?? null, effort: s.effort ?? null, fast: s.fast === true,
    left: Number.isFinite(s.ctx) ? 100 - s.ctx : null, tokens: s.tokens ?? null, size: s.size ?? null, pr: s.pr?.n ? s.pr : null };
};

// Quota accounts (shepherd-quota): what each window has left, and which terminals draw on it.
export const shepherdQuota = shared => () => {
  const list = shared("shepherd.quota.accounts");
  return Array.isArray(list) && list.length ? list : null;
};

// State changes over the last days, logged by Shepherd's sidebar while the window is open.
export const shepherdEvents = shared => () => {
  const log = shared("shepherd.events");
  return Array.isArray(log) && log.length ? log : null;
};

// The hall's own log: changes seen while Raven's Rest is open, plus each adventurer's last change.
export class OwnEvents {
  constructor(store) {
    this.store = store;
    try { this.log = JSON.parse(store.getItem("events") ?? "[]"); } catch { this.log = []; }
    this.last = new Map(this.log.map(e => [e.id, e.s]));
  }

  observe(list, now) {
    let changed = false;
    for (const a of list) {
      const s = a.mood === "needs" ? "blocked" : a.mood === "hurt" ? "error" : a.mood;
      if (s === "plain" || this.last.get(a.id) === s) continue;
      this.last.set(a.id, s);
      this.log.push({ id: a.id, s, at: Number.isFinite(a.since) ? a.since : now });
      changed = true;
    }
    if (!changed) return;
    this.log = this.log.filter(e => now - e.at < 3 * 86400000).slice(-400);
    this.store.setItem("events", JSON.stringify(this.log));
  }

  read() { return this.log.length ? this.log : null; }
}

// A handoff letter on its way: Shepherd's receipt label, else the parent that launched this adventurer.
export const shepherdHandoff = (a, byId) => {
  const r = json(a.labels?.["shepherd.handoff"]);
  if (!r || typeof r.from !== "string" || !Number.isFinite(r.at)) return null;
  const from = a.id.slice(0, a.id.lastIndexOf("/") + 1) + r.from;
  return from !== a.id && byId.has(from) ? { from, to: a.id, title: String(r.title ?? ""), at: r.at } : null;
};
export const launchHandoff = (a, byId) =>
  a.launched && byId.has(a.parent) && Number.isFinite(a.created) ? { from: a.parent, to: a.id, title: "Launch task", at: a.created } : null;

// A space's checkout in short (ahead, behind, changed), for its table's plate: only Shepherd's sidebar shares it.
export const shepherdGit = shared => spaceId => (spaceId ? shared("shepherd.spaces.git")?.[spaceId] ?? null : null);

// The open adventurer's checkout, asked of git on its machine: branch, upstream, and each changed file with its lines.
export class OwnGit {
  constructor() { this.cache = new Map(); this.busy = false; }
  read(a) { return a ? this.cache.get(a.id) ?? null : null; }
  age(a) { return Date.now() - (this.cache.get(a.id)?.at ?? 0); }
  async refresh(a, exec) {
    if (!a?.cwd || this.busy) return;
    this.busy = true;
    const where = { cwd: a.cwd, on: a.machine ?? undefined, timeout: 8000 };
    const git = args => exec("git", ["--no-optional-locks", "-c", "core.fsmonitor=false", ...args], where).catch(() => null);
    try {
      const r = await git(["status", "--porcelain=v2", "--branch"]);
      if (!r || r.code !== 0) return;
      const info = { ...parseStatus(r.stdout), at: Date.now() };
      info.top = (await git(["rev-parse", "--show-toplevel"]))?.stdout.trim() ?? "";
      // Lines added and removed against the last commit; untracked files have none.
      const n = info.dirty ? await git(["diff", "--numstat", "HEAD"]) : null;
      const counts = new Map((n?.code === 0 ? n.stdout : "").split("\n").map(l => l.split("\t")).filter(x => x.length >= 3)
        .map(([add, del, ...p]) => [p.join("\t"), { add: Number(add), del: Number(del) }]));
      for (const f of info.files) Object.assign(f, counts.get(f.path) ?? {});
      this.cache.set(a.id, info);
    } finally { this.busy = false; }
  }
}
export function parseStatus(text) {
  const info = { branch: null, upstream: null, ahead: 0, behind: 0, dirty: 0, files: [] };
  for (const line of String(text).split("\n")) {
    if (line.startsWith("# branch.head ")) info.branch = line.slice(14);
    else if (line.startsWith("# branch.upstream ")) info.upstream = line.slice(18);
    else if (line.startsWith("# branch.ab ")) {
      const [a, b] = line.slice(12).split(" ");
      info.ahead = Math.abs(parseInt(a, 10)) || 0;
      info.behind = Math.abs(parseInt(b, 10)) || 0;
    } else if (line && !line.startsWith("#")) {
      info.dirty++;
      const f = changedFile(line);
      if (f) info.files.push(f);
    }
  }
  return info;
}
// One `git status --porcelain=v2` entry: its path and what happened to it.
export function changedFile(line) {
  const f = line.split(" "), kind = f[0];
  const path = kind === "?" ? line.slice(2) : kind === "1" ? f.slice(8).join(" ")
    : kind === "2" ? f.slice(9).join(" ").split("\t")[0] : kind === "u" ? f.slice(10).join(" ") : null;
  if (!path) return null;
  const xy = f[1] ?? "";
  return { path, mark: kind === "?" ? "new" : kind === "u" ? "conflict" : kind === "2" ? "renamed"
    : xy.includes("D") ? "deleted" : xy.includes("A") ? "added" : "modified" };
}

// herdr-core templates on each machine; a new sub-agent starts from one on its parent's machine.
export class Templates {
  constructor() { this.byMachine = new Map(); }
  get(machine) { return this.byMachine.get(machine ?? null) ?? []; }
  async load(machine, hc, cx) {
    const key = machine ?? null;
    if (this.byMachine.has(key)) return;
    this.byMachine.set(key, []);
    try {
      const r = await hc([...(key ? ["exec", "--on", key, "hc"] : []), "templates", "--json"]);
      this.byMachine.set(key, JSON.parse(r.stdout).templates.map(x => ({ name: x.name, about: x.description ?? "" })));
      cx.notify();
    } catch { cx.timer.after(60000, () => this.byMachine.delete(key)); } // Not reachable now: try again later.
  }
}

// A changed file opens in Shepherd's preview when that mod is installed; otherwise the list only shows.
export const PREVIEW_MOD = "shepherd-preview";

// Heimdall's owner API: the travelers at the gate and what they ask of you. Without its owner.json, no gate.
export const HEIMDALL_CONFIG = "/.config/heimdall/owner.json";
export class Gate {
  constructor() { this.state = null; this.error = null; this.cfg = null; }
  async api(method, path, body) {
    const res = await fetch(this.cfg.url.replace(/\/$/, "") + "/api" + path, {
      method, headers: { authorization: "Bearer " + this.cfg.token, "content-type": "application/json" },
      body: body === undefined ? undefined : JSON.stringify(body),
    });
    const out = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(out.message ?? out.error ?? "HTTP " + res.status);
    return out;
  }
  read() { return this.state; }
}

// A traveler at the gate, in plain words: can Heimdall reach it, and when it comes next.
export function traveler(r, now) {
  const vendor = { chatgpt: "ChatGPT", claude: "Claude", meta: "Meta", grok_bot: "Grok", gemini: "Gemini" }[r.kind] ?? r.kind;
  if (r.lastWake && !r.lastWake.ok) return { tone: "hurt", state: "Can't get in", vendor };
  if (r.wake?.type === "mcp_events") return r.subscribed ? { tone: "ok", state: "On call", vendor } : { tone: "warn", state: "Not listening", vendor };
  if (r.unacked > 0) return { tone: "warn", state: r.unacked + " letter" + (r.unacked > 1 ? "s" : "") + " waiting", vendor };
  const seen = Date.parse(r.lastSeenAt ?? "");
  return { tone: "ok", state: seen ? "Seen " + ago(now - seen) : "Not seen yet", vendor };
}
const ago = ms => {
  const m = Math.max(0, Math.round(ms / 60000));
  return m < 1 ? "just now" : m < 60 ? m + "m ago" : m < 1440 ? Math.floor(m / 60) + "h ago" : Math.round(m / 1440) + "d ago";
};
