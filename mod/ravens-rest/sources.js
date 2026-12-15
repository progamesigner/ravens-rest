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
    left: Number.isFinite(s.ctx) ? 100 - s.ctx : null, tokens: s.tokens ?? null, size: s.size ?? null };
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

// A space's checkout: Shepherd's sidebar shares it; the hall can ask git itself for the one you open.
export const shepherdGit = shared => spaceId => (spaceId ? shared("shepherd.spaces.git")?.[spaceId] ?? null : null);
export class OwnGit {
  constructor() { this.cache = new Map(); }
  read(a) { return this.cache.get(a.machine + ":" + a.cwd) ?? null; }
  async refresh(a, exec) {
    if (!a.cwd) return;
    const r = await exec("git", ["status", "--porcelain=v2", "--branch"], { cwd: a.cwd, on: a.machine ?? undefined, timeout: 10000 }).catch(() => null);
    if (!r || r.code !== 0) return;
    this.cache.set(a.machine + ":" + a.cwd, parseStatus(r.stdout));
  }
}
export function parseStatus(text) {
  const info = { branch: null, ahead: 0, behind: 0, dirty: 0 };
  for (const line of String(text).split("\n")) {
    if (line.startsWith("# branch.head ")) info.branch = line.slice(14);
    else if (line.startsWith("# branch.ab ")) {
      const [a, b] = line.slice(12).split(" ");
      info.ahead = Math.abs(parseInt(a, 10)) || 0;
      info.behind = Math.abs(parseInt(b, 10)) || 0;
    } else if (line && !line.startsWith("#")) info.dirty++;
  }
  return info;
}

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
