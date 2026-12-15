// Raven's Rest: herdr-core's agents as adventurers in a guild hall, one hall per machine.
import { View, div, image, svg } from "gpui-kit";
import { h_flex, v_flex, Input, InputState, Popup, Textarea, TextareaState } from "gpui-base";
import { agents, appHome, checking, closeOverlay, exec, hc, home, knownAgents, machines, nextCommand, openOverlay, panes, props, readTextFile, run, setBadge, settings, shared, spaces, terminals, window } from "herdr";
import { CLASS_NAME, FILTERS, MOOD_WORD, STEP, accountOf, adventurerSteps, away, board, candidates, collisions, family, halls, inTime, kilo, least, resting, search, seats, spent, stuck, waiting } from "./model.js";
import { Gate, HEIMDALL_CONFIG, OwnEvents, OwnGit, PREVIEW_MOD, Templates, first, launchHandoff, shepherdEvents, shepherdGit, shepherdHandoff, shepherdQuota, shepherdSession, traveler } from "./sources.js";
import { paragraphs, parseScreen } from "./screen.js";
import { changeRows } from "./changes.js";

const ART = "mods/ravens-rest/art/";
const BODY = "Atkinson Hyperlegible Next", HEAD = "Cinzel";
const C = {
  night: "#0b0907", panel: "#191c2b", edge: "#c9a45c", edgeDim: "#6e5a32", ink: "#f1e6cf", muted: "#b9b09a", gold: "#f3d999",
  amber: "#f2b544", green: "#9ad07a", red: "#ff9a7a", blue: "#8fb4ee", parchment: "#f4e6c2", quill: "#2a1c10", faded: "#6a5030",
  cork: "#a5774a", frame: "#5a3a1c", plank: "#8a5a2e", plate: "#1a120a", raised: "#2a2d40", deep: "#0f1220", line: "#3a3a52",
};
const TONE = { needs: C.amber, hurt: C.red, working: C.green, done: C.blue, idle: C.muted, plain: C.muted };
const KIND_INK = { Writ: "#8a2f1c", Petition: "#7a4a12", Report: "#2f5a8a" };
const FILTER_INK = { wait: C.amber, working: C.green, clash: C.red, hidden: C.muted };
const PR_STATE = { approved: "Approved", changes_requested: "Changes requested", pending: "Waiting for review", draft: "Draft" };
const MARK = { new: "?", added: "A", deleted: "D", renamed: "R", conflict: "U" };
const STAGE_W = 1280, STAGE_H = 760, ASIDE_MIN = 340;

const sprite = (cls, mood) => ART + cls + (mood === "working" ? "-work.gif" : mood === "idle" || mood === "plain" ? ".gif" : "-still.png");
const bubble = mood => ({ needs: "bubble-needs.gif", working: "bubble-work.gif", idle: "bubble-idle.gif", done: "bubble-done.png", hurt: "bubble-error.png" })[mood];
const clock = ms => new Date(ms).toTimeString().slice(0, 5);
const since = ms => {
  if (!Number.isFinite(ms)) return "";
  const m = Math.max(0, Math.floor((Date.now() - ms) / 60000));
  return m < 1 ? "just now" : m < 60 ? m + "m" : Math.floor(m / 60) + "h " + (m % 60) + "m";
};
const heading = (text, size) => div().font_family(HEAD).font_weight(700).text_size(size).text_color(C.gold).child(text);
const win = () => v_flex().bg(C.panel).rounded(6).border_2().border_color(C.edge).shadow_lg().text_color(C.ink);
const button = (id, label, click, { primary = false, ink = C.ink, bg = null } = {}) =>
  div().id(id).min_h(36).px(14).flex().items_center().rounded(4).cursor_pointer().text_size(15).font_weight(700)
    .bg(bg ?? (primary ? C.amber : "#00000000")).text_color(primary ? "#1b1206" : ink)
    .when(!primary && !bg, el => el.border_1().border_color(C.edgeDim)).hover(s => s.opacity(0.85))
    .on_click((e, cx) => { cx.stop_propagation(); click(e, cx); }).child(label);
// A keyboard key drawn as a small cap.
const cap = text => div().h(20).min_w(20).px(5).rounded(4).flex().items_center().justify_center()
  .bg(C.deep).border_1().border_color(C.line).text_size(13).text_color(C.muted).child(text);
const label = text => div().text_size(14).text_color(C.muted).child(text);
const zoom = () => Number(settings().zoom) || 1;
function openURL(url) {
  if (typeof url !== "string" || !/^https:\/\//.test(url)) return;
  const platform = window()?.platform;
  const [command, args] = platform === "macos" ? ["open", [url]] : platform === "windows" ? ["explorer.exe", [url]] : ["xdg-open", [url]];
  exec(command, args).catch(() => {});
}

export default class RavensRest extends View {
  init(_props, cx) {
    this.focus = cx.focus_handle();
    this.focus.focus();
    this.size = { width: 1440, height: 940 };
    this.hall = undefined; // A machine name; undefined picks the busiest hall.
    this.page = 0;
    this.per = 5;
    this.selected = null;
    this.hover = null;
    this.screen = null;
    this.note = null;
    this.later = new Set();
    this.answering = null;
    this.filter = null; // One of FILTERS: dims everyone else.
    this.account = null; // A mead account: lights up only its drinkers.
    this.searching = false;
    this.hit = 0;
    this.help = false;
    this.menu = null; // The right-click menu: an adventurer's, a table's or a hall's.
    this.mode = "one"; // Who the sheet's words go to: one, parent, all, new, forward.
    this.forwardTo = null;
    this.include = true;
    this.ending = null;
    this.showFiles = false;
    this.folded = new Set();
    this.agentsOn = new Map();
    this.opened = Date.now();
    const seen = Number(localStorage.getItem("seen")) || 0;
    this.awayFrom = seen && this.opened - seen > 60000 ? seen : null;
    const typing = state => { state.on("focus", () => { this.typing = true; }); state.on("blur", () => { this.typing = false; }); return state; };
    this.input = typing(TextareaState.new({ placeholder: "Write to this adventurer", rows: 2 }));
    this.input.on("submit", (_e, cx) => this.send(cx));
    this.reply = typing(InputState.new({ placeholder: "Your answer" }));
    this.reply.on("submit", (_e, cx) => this.answer(cx));
    this.find = typing(InputState.new({ placeholder: "Find who gets it: name, space or machine" }));
    this.find.on("change", (_e, cx) => cx.notify());
    this.find.on("submit", (_e, cx) => { const [x] = this.candidates(); if (x) { this.forwardTo = x.id; cx.notify(); } });
    this.search = typing(InputState.new({ placeholder: "Find an adventurer by name, space, machine, program or task" }));
    this.search.on("change", (_e, cx) => { this.hit = 0; cx.notify(); });
    this.search.on("submit", (_e, cx) => this.found(this.matches()[this.hit] ?? null, cx));
    // The right-click menu's one text field: a new space's folder, or a space's or tab's new name.
    this.field = typing(InputState.new({}));
    this.field.on("change", (_e, cx) => cx.notify());
    this.field.on("submit", (_e, cx) => this.saveName(cx));

    // Each fact's sources, first answer wins: Shepherd's when present, else the hall's own or nothing.
    this.ownEvents = new OwnEvents(localStorage);
    this.ownGit = new OwnGit();
    this.templates = new Templates();
    this.gate = new Gate();
    this.src = {
      session: first(shepherdSession),
      quota: first(shepherdQuota(shared)),
      events: first(shepherdEvents(shared), () => this.ownEvents.read()),
      handoff: first(shepherdHandoff, launchHandoff),
      git: first(a => this.ownGit.read(a), a => shepherdGit(shared)(a.space?.id)),
      spaceGit: first(shepherdGit(shared)),
      gate: first(() => this.gate.read()),
    };
    if (checking()) return;

    let tick = 0;
    cx.timer.every(1000, cx => {
      tick++;
      this.ownEvents.observe(this.list ?? [], Date.now());
      // With Herdr's window hidden nobody is looking: no "seen", no templates, screens or git.
      if (!window()?.visible) return;
      localStorage.setItem("seen", String(Date.now()));
      if (tick % 3 === 0) for (const m of machines()) if (m.layout === "ready") this.templates.load(m.name, hc, cx);
      const a = this.byId?.get(this.selected);
      if (a && Date.now() - (this.readAt ?? 0) > 3000) this.read(a.id, cx);
      if (a && this.ownGit.age(a) > 10000) this.ownGit.refresh(a, exec).then(() => cx.notify());
    });
    this.templates.load(null, hc, cx);
    readTextFile(appHome() + "/mods/" + PREVIEW_MOD + "/mod.json").then(raw => { this.preview = Boolean(raw); }).catch(() => {});
    cx.spawn(async cx => {
      for (;;) {
        if (await nextCommand() === "focus") this.focus.focus();
        cx.notify();
      }
    });
    this.watchGate(cx);
  }

  // Heimdall's owner API, long-polled; quietly absent when its owner.json is not on this computer.
  watchGate(cx) {
    cx.spawn(async cx => {
      try {
        const raw = await readTextFile(home() + HEIMDALL_CONFIG);
        if (!raw) return;
        this.gate.cfg = JSON.parse(raw);
      } catch { return; }
      let delay = 1000;
      for (;;) {
        try {
          this.gate.state = await this.gate.api("GET", "/state");
          this.gate.error = null;
          delay = 1000;
          cx.notify();
          await this.gate.api("GET", "/wait?since=" + this.gate.state.seq + "&timeout=25");
        } catch (e) {
          this.gate.error = String(e.message ?? e);
          cx.notify();
          await new Promise(r => cx.timer.after(delay, () => r()));
          delay = Math.min(delay * 2, 30000);
        }
      }
    });
  }

  select(a, cx) {
    if ((a?.id ?? null) !== this.selected) { this.screen = null; this.showFiles = false; }
    this.selected = a?.id ?? null;
    this.note = null;
    this.mode = "one";
    this.forwardTo = null;
    this.ending = null;
    this.menu = null;
    this.find.set_value("");
    this.input.set_value("");
    if (a) {
      // Its hall, on the page its table is on.
      this.hall = a.machine;
      const at = this.halls?.find(h => h.machine === a.machine)?.tables.findIndex(t => t.adventurers.includes(a)) ?? -1;
      if (at >= 0) this.page = Math.floor(at / this.per);
      this.read(a.id, cx);
      this.ownGit.refresh(a, exec).then(() => cx.notify());
    }
    cx.notify();
  }

  async read(id, cx) {
    if (this.reading) return;
    this.reading = true;
    this.readAt = Date.now();
    try {
      const r = await hc(["read", id, "--json"]);
      const a = this.byId?.get(id);
      if (r.code === 0 && this.selected === id) { this.screen = { id, ...parseScreen(JSON.parse(r.stdout).text, a && waiting(a)) }; cx.notify(); }
    } catch { /* Gone or unreachable: keep what was shown. */ }
    this.reading = false;
  }

  // Adventurers waiting on you, longest wait first.
  queue() { return (this.list ?? []).filter(waiting).sort((x, y) => (x.since ?? 0) - (y.since ?? 0)); }

  // N, J and K: the longest waiting, then on through the queue.
  step(by, cx) {
    const q = this.queue();
    if (!q.length) return;
    const i = q.findIndex(a => a.id === this.selected);
    this.select(q[i < 0 ? 0 : (i + by + q.length) % q.length], cx);
  }

  // Up and down walk the current hall's adventurers, table by table.
  walk(by, cx) {
    const flat = (this.shownTables ?? []).flatMap(t => t.adventurers);
    if (!flat.length) return;
    const at = flat.findIndex(a => a.id === this.selected);
    this.select(flat[at < 0 ? 0 : (at + by + flat.length) % flat.length], cx);
  }

  candidates() {
    const a = this.byId?.get(this.selected);
    return a ? candidates(this.list, a, this.find.value()) : [];
  }

  matches() { return search(this.list ?? [], this.search.value()); }

  openFind(cx) {
    this.searching = true;
    this.hit = 0;
    this.search.focus();
    cx.notify();
  }

  // Closes the search, opening the adventurer picked in it, if any.
  found(a, cx) {
    this.searching = false;
    this.search.set_value("");
    this.search.blur();
    this.focus.focus();
    if (a) this.select(a, cx); else cx.notify();
  }

  async choose(a, n, cx) {
    const keys = this.screen?.id === a.id && this.screen.options.find(o => o.n === n)?.keys;
    const r = await hc(["keys", a.id, ...(keys ?? [n])]).catch(() => ({ code: 1 }));
    this.note = r.code === 0 ? { text: "Pressed " + n } : { text: "Could not press " + n, ink: C.red };
    cx.timer.after(800, cx => this.read(a.id, cx));
    cx.notify();
  }

  // Sends the draft: to this adventurer, its parent, each of its sub-agents, a new sub-agent's task, or forwarded.
  async send(cx) {
    const a = this.byId?.get(this.selected), note = this.input.value().trim();
    if (!a || this.sending) return;
    const target = this.mode === "forward" && this.byId.get(this.forwardTo);
    const said = this.screen?.id === a.id ? this.screen.message.map(l => l.trim()).join("\n") : "";
    const text = this.mode !== "forward" ? note
      : [note, this.include && said ? "Forwarded from " + a.name + " (" + a.id + "):\n" + said : ""].filter(Boolean).join("\n\n");
    if (!text || (this.mode === "forward" && !target) || (this.mode === "new" && !this.template)) return;
    // Its question takes your own words through its "Type something" choice: pick it, then type.
    const own = this.mode === "one" && this.screen?.id === a.id && this.screen.extras.find(x => x.kind === "type");
    const local = id => id.slice(id.indexOf("/") + 1);
    const calls = this.mode === "new"
      ? [["run", "--bg", ...(a.machine ? ["--on", a.machine] : []), ...(a.cwd ? ["--cwd", a.cwd] : []), "--parent", local(a.id), this.template, text]]
      : (this.mode === "all" ? family(a, this.list).map(f => f.a) : this.mode === "parent" ? [this.byId.get(a.parent)].filter(Boolean)
        : this.mode === "forward" ? [target] : [a]).map(k => ["send", ...(own ? ["--force"] : []), k.id, text]);
    // On one core, the recipient records the handoff, so its table shows the letter arriving.
    if (target && target.machine === a.machine) calls.push(["label", target.id, "shepherd.handoff=" + JSON.stringify(
      { from: local(a.id), title: (note.split("\n")[0] || "Forwarded from " + a.name).slice(0, 120), at: Date.now() })]);
    this.sending = true;
    this.note = { text: "Sending…" };
    cx.notify();
    const failed = [];
    if (own) await hc(["keys", a.id, own.n]).catch(() => null);
    for (const args of calls) {
      const r = await hc(args).catch(e => ({ code: 1, stderr: String(e.message ?? e) }));
      if (r.code !== 0) failed.push((r.stderr || r.stdout || "failed").trim().split("\n")[0]);
    }
    this.sending = false;
    if (failed.length) { this.note = { text: failed[0], ink: C.red }; return cx.notify(); }
    const sent = calls.filter(c => c[0] === "send").length;
    this.input.set_value("");
    this.note = { text: this.mode === "new" ? "Sent a " + this.template + " sub-agent off" : this.mode === "forward" ? "Forwarded to " + target.name
      : "Sent to " + (sent > 1 ? sent + " adventurers" : this.mode === "parent" ? "its parent" : a.name) };
    // Answered one that waited on you: on to the next.
    const after = this.queue().find(x => x.id !== a.id);
    if (waiting(a) && this.mode === "one" && after) return this.select(after, cx);
    cx.timer.after(800, cx => this.read(a.id, cx));
    cx.notify();
  }

  // Answers a traveler's petition or seals a writ through Heimdall.
  async decide(path, body, cx) {
    try { await this.gate.api("POST", path, body); this.answering = null; this.reply.set_value(""); }
    catch (e) { this.gate.error = String(e.message ?? e); }
    cx.notify();
  }

  answer(cx) {
    const text = this.reply.value().trim();
    if (this.answering && text) this.decide("/questions/" + this.answering + "/answer", { answer: text }, cx);
  }

  close() { closeOverlay(props().overlay); }

  go(a) {
    this.close();
    run(a.pane ? "pane.focus" : "terminal.keep", { terminal: a.id });
  }

  peek(a) {
    this.close();
    run("terminal.peek", { terminal: a.id });
  }

  // A right-click menu where it was pressed. Installed agents load from its machine.
  async openMenu(target, e, cx, from = -1) {
    const local = e.local_position ?? { x: 0, y: 0 };
    this.menu = { ...target, x: local.x / zoom(), y: local.y / zoom(), ending: false, edit: null };
    this.menuAt = from; // The item the keyboard is on: none for a click, the first from the keyboard.
    this.menuItems = [];
    if (target.newSpace) { this.field.set_value(this.folderOn?.get(target.machine) ?? ""); this.field.focus(); }
    cx.notify();
    const m = target.machine ?? null;
    if (this.agentsOn.has(m)) return;
    this.agentsOn.set(m, shared("new-menu.agents")?.[m ?? ""] ?? []);
    try { this.agentsOn.set(m, await knownAgents({ on: m })); cx.notify(); } catch { /* Keeps the remembered list. */ }
  }

  menuFor(key) {
    return this.menu?.key === key
      ? Popup.new("ctx", div().size(1)).absolute().left(this.menu.x).top(this.menu.y).anchor("top_left").content(this.menuView())
      : null;
  }

  // Renames the space or tab the menu is editing; empty goes back to the default name.
  saveName(cx) {
    const m = this.menu;
    if (!m?.edit) return;
    run(m.edit.kind === "space" ? "space.rename" : "tab.rename", { id: m.edit.id, name: this.field.value().trim() });
    this.menu = null;
    cx.notify();
  }

  // Folders a machine's adventurers work in, most recent first, matching what is typed.
  folders(machine, typed) {
    const seen = new Set();
    return (this.list ?? []).filter(a => a.machine === machine && a.cwd).sort((x, y) => (y.since ?? 0) - (x.since ?? 0)).map(a => a.cwd)
      .filter(f => !seen.has(f) && seen.add(f) && f.toLowerCase().includes(typed.toLowerCase())).slice(0, 6);
  }

  // Open, go to or peek at an adventurer; start a terminal or an agent at its table; end it. Or a table's, or a hall's.
  menuView() {
    const m = this.menu, a = m.a, done = cx => { this.menu = null; cx.notify(); }, acts = this.menuItems = [];
    const item = (id, text, act, o = {}) => h_flex().id("menu-" + id).h(34).px(10).gap(10).items_center().rounded(4)
      .cursor_pointer().text_color(o.ink ?? C.ink).when(Boolean(o.fill), el => el.bg(o.fill)).hover(s => s.bg(o.fill ?? C.raised))
      .when(acts.push(act) - 1 === this.menuAt, el => el.bg(o.fill ?? C.raised))
      .on_click((_e, cx) => { cx.stop_propagation(); act(cx); })
      .child(div().w(16).flex().justify_center().child(o.icon ?? "")).child(div().flex_1().truncate().child(text));
    const line = () => div().h(1).mx(4).my(4).bg(C.line);
    const icon = x => x.tint ? svg(x.icon).size(15).text_color(C.ink) : image(x.icon).size(15);
    const installed = (this.agentsOn.get(m.machine ?? null) ?? []).filter(x => x.installed);
    const field = (title, hint) => v_flex().gap(6).p(4)
      .child(label(title))
      .child(Input.new(this.field).w_full().px(8).py(5).rounded(4).bg(C.deep).border_1().border_color(C.edgeDim).text_size(15))
      .child(div().text_size(13).text_color(C.muted).child(hint));
    const box = w => v_flex().id("ctx-menu").w(w).p(6).rounded(6).bg(C.panel).border_2().border_color(C.edge).shadow_lg()
      .text_size(15).text_color(C.ink).font_family(BODY).on_mouse_down_out((_e, cx) => done(cx));
    if (m.edit) return box(320).child(field(m.edit.kind === "space" ? "Rename table" : "Rename tab", "Enter saves · empty uses the default name"));
    const rename = (kind, id, name) => cx => { m.edit = { kind, id }; this.field.set_value(name ?? ""); this.field.focus(); cx.notify(); };
    const start = args => cx => { done(cx); run("tab.new", { space: m.space.id, ...(m.cwd ? { folder: m.cwd } : {}), focus: false, ...args }); };
    const list = box(m.newSpace ? 360 : 280);
    if (a) list
      .child(item("open", "Open sheet", cx => { this.menu = null; this.select(a, cx); }))
      .child(item("go", a.pane ? "Go to terminal" : "Open in tab", () => { this.menu = null; this.go(a); }))
      .child(item("peek", "Peek", () => { this.menu = null; this.peek(a); }));
    const typed = this.field.value().trim(), folder = typed && typed !== "~" ? { folder: typed } : {};
    const open = argv => cx => {
      done(cx);
      (this.folderOn ??= new Map()).set(m.machine, typed);
      run("space.new", { machine: m.machine ?? "", ...folder, ...(argv ? { argv } : {}), focus: false });
    };
    const loading = el => el.child(div().px(10).py(5).text_size(13).text_color(C.muted).child("Checking installed agents…"));
    if (m.newSpace) list
      .child(field("New table in " + m.name + " · folder", "Blank or ~ uses the focused folder on that machine, otherwise home."))
      .children(this.folders(m.machine ?? null, typed === "~" ? "" : typed).filter(f => f !== typed).map(f => h_flex().id("dir-" + f).h(28).px(10)
        .items_center().rounded(4).cursor_pointer().hover(s => s.bg(C.raised)).text_size(13).text_color(C.muted)
        .on_click((_e, cx) => { cx.stop_propagation(); this.field.set_value(f); this.field.focus(); cx.notify(); })
        .child(div().truncate().child(f))))
      .child(line()).child(div().px(10).pb(2).text_size(13).text_color(C.muted).child("Start with"))
      .child(item("space-term", "Terminal", open(null), { icon: svg("icons/shell.svg").size(15).text_color(C.ink) }))
      .children(installed.map(x => item("space-" + x.key, x.name, open(x.run), { icon: icon(x) })))
      .when(!installed.length, loading);
    if (m.space?.id) list
      .when(Boolean(a), el => el.child(line()))
      .child(div().px(10).pt(2).pb(2).truncate().text_size(13).text_color(C.muted).child("New at " + m.space.name))
      .child(item("term", "Terminal", start({}), { icon: svg("icons/shell.svg").size(15).text_color(C.ink) }))
      .children(installed.map(x => item("agent-" + x.key, x.name, start({ argv: x.run }), { icon: icon(x) })))
      .when(!installed.length, loading);
    if (m.space?.id && !a) list
      .child(line())
      .child(item("space-rename", "Rename table…", rename("space", m.space.id, m.space.name)))
      .child(m.ending
        ? item("space-kill", "Confirm: clear the table", cx => { done(cx); run("space.close", { id: m.space.id, confirmed: true }); }, { ink: C.quill, fill: C.red })
        : item("space-close", "Clear the table", cx => { m.ending = true; cx.notify(); }, { ink: C.red }));
    if (a) {
      const kids = this.list.some(x => x.parent === a.id);
      list.child(line())
        .when(Boolean(a.tab?.id), el => el.child(item("tab-rename", "Rename tab…", rename("tab", a.tab.id, a.tab.name))))
        .when(Boolean(a.program?.agent) && a.mood === "working", el => el.child(item("int", "Interrupt", cx => { done(cx); hc(["interrupt", a.id]); })))
        .child(m.ending
          ? item("kill", "Confirm: " + (kids ? "end it and its party" : "end it"), cx => { done(cx); run("terminal.kill", { terminal: a.id }); }, { ink: C.quill, fill: C.red })
          : item("end", kids ? "End it and its party" : "End", cx => { m.ending = true; cx.notify(); }, { ink: C.red }));
    }
    return list;
  }

  keys(e, cx) {
    if (e.key === "escape") {
      cx.stop_propagation();
      if (this.help) this.help = false;
      else if (this.searching) return this.found(null, cx);
      else if (this.menu) this.menu = null;
      else if (this.answering) this.answering = null;
      else if (this.selected) return this.select(null, cx);
      else if (this.account || this.filter) { this.account = null; this.filter = null; }
      else return this.close();
      return cx.notify();
    }
    if (this.searching && (e.key === "down" || e.key === "up")) {
      const n = this.matches().length;
      if (n) this.hit = (this.hit + (e.key === "down" ? 1 : n - 1)) % n;
      cx.stop_propagation();
      return cx.notify();
    }
    // The open menu: up and down pick an item, Enter does it.
    if (this.menu && !this.typing && ["up", "down", "enter"].includes(e.key)) {
      const n = this.menuItems?.length ?? 0;
      if (e.key === "enter") this.menuItems?.[this.menuAt]?.(cx);
      else if (n) this.menuAt = ((this.menuAt ?? -1) + (e.key === "down" ? 1 : n - (this.menuAt < 0 ? 0 : 1))) % n;
      cx.stop_propagation();
      return cx.notify();
    }
    if (this.typing) return;
    const a = this.byId?.get(this.selected);
    const list = this.halls ?? [], at = list.findIndex(h => h.machine === this.current?.machine);
    if (e.key_char === "/") this.openFind(cx);
    else if (e.key_char === "?") { this.help = !this.help; cx.notify(); }
    else if (e.key === "n") this.step(0, cx);
    else if (e.key === "j") this.step(1, cx);
    else if (e.key === "k") this.step(-1, cx);
    else if (e.key === "down" || e.key === "up") this.walk(e.key === "down" ? 1 : -1, cx);
    else if ((e.key === "left" || e.key === "right") && list.length) {
      this.hall = list[(at + (e.key === "right" ? 1 : list.length - 1)) % list.length].machine;
      this.page = 0;
      cx.notify();
    } else if (a && (e.key === "m" || (e.key === "f10" && e.modifiers?.shift)) && this.shownTables?.some(t => t.adventurers.includes(a)))
      this.openMenu({ key: "adv-" + a.id, a, space: a.space, machine: a.machine, cwd: a.cwd }, { local_position: { x: 40 * zoom(), y: 40 * zoom() } }, cx, 0);
    else if (e.key === "enter" && a?.program?.agent) this.input.focus();
    else if (/^[1-9]$/.test(e.key) && a && this.screen?.id === a.id && [...this.screen.options, ...this.screen.extras].some(o => o.n === e.key)) this.choose(a, e.key, cx);
    else return;
    cx.stop_propagation();
  }

  // The adventurers: built at once for a small fleet; a large one is built a slice per frame
  // and then kept for 3 s, so the hall never stalls the window.
  snapshot(cx) {
    if (this.building || Date.now() < (this.refreshAfter ?? 0)) return this.list;
    const live = { spaces: spaces(), panes: panes(), terminals: terminals(), agents: agents() };
    const steps = adventurerSteps(live);
    if (live.terminals.length < STEP) return steps.next().value;
    this.building = true;
    const advance = cx => {
      const r = steps.next();
      if (!r.done) return cx.timer.after(8, advance);
      this.list = r.value;
      this.building = false;
      this.refreshAfter = Date.now() + 3000;
      cx.timer.after(3010, cx => cx.notify());
      cx.notify();
    };
    cx.timer.after(1, advance);
    return this.list;
  }

  render(cx) {
    const list = this.snapshot(cx);
    if (!list) return v_flex().size_full().bg(C.night).font_family(BODY).text_color(C.muted).p(16).child("Gathering the adventurers…");
    const now = Date.now();
    this.list = list;
    this.byId = new Map(list.map(a => [a.id, a]));
    this.halls = halls(list, machines());
    this.clash = collisions(list);
    this.accounts = this.src.quota() ?? [];
    if (this.account && !this.accounts.some(x => x.key === this.account)) this.account = null;
    this.dry = a => spent(accountOf(this.accounts, a.id), now);
    const test = FILTERS.find(f => f.id === this.filter)?.test, users = this.account ? new Set(this.accounts.find(x => x.key === this.account).users ?? []) : null;
    this.lit = a => (!test || test(a, this.clash)) && (!users || users.has(a.id));
    // Open on the hall where someone needs you, else the fullest one.
    const busiest = [...this.halls].sort((x, y) => y.needs - x.needs || y.adventurers.length - x.adventurers.length)[0];
    if (this.hall === undefined) this.hall = busiest?.machine ?? null;
    const hall = this.halls.find(h => h.machine === this.hall) ?? this.halls[0];
    this.current = hall;
    if (this.selected && !this.byId.has(this.selected)) this.selected = null;
    const needs = this.queue().length;
    if (!checking()) setBadge(needs ? String(needs) : null);

    const width = this.size.width - 32, height = this.size.height - 32;
    const stageW = Math.max(640, Math.min(STAGE_W, width - ASIDE_MIN - 16));
    const stageH = Math.max(560, Math.min(STAGE_H, height - 56 - 196 - 32));
    const hudH = Math.max(196, height - 56 - stageH - 32); // The panels below take what the stage leaves.
    const root = v_flex().id("root").relative().size_full().p(16).gap(16).bg(C.night).font_family(BODY).text_color(C.ink)
      .track_focus(this.focus).on_key_down((e, cx) => this.keys(e, cx))
      .on_size_change((size, cx) => { this.size = size; cx.notify(); });
    root.child(this.header(needs));
    const selected = this.byId.get(this.selected);
    root.child(h_flex().flex_1().min_h(0).gap(16).items_start()
      .child(v_flex().w(stageW).flex_none().gap(16)
        .child(this.stage(hall, stageW, stageH, now))
        .child(this.hud(stageW, hudH)))
      .child(v_flex().flex_1().min_w(0).h_full()
        .child(selected ? this.sheet(selected, now) : this.questBoard(list))));
    return this.help ? root.child(this.helpCard()) : root;
  }

  header(needs) {
    const low = this.accounts.filter(x => (least(x) ?? 101) < 20).sort((x, y) => least(x) - least(y))[0];
    return win().h(56).flex_none().flex_row().items_center().gap(16).px(18)
      .child(heading("Raven's Rest", 24))
      .child(h_flex().flex_1().min_w(0).gap(6).overflow_hidden().children(this.halls.map((h, i) => {
        const on = h === this.current, key = "hall-" + i;
        return h_flex().id(key).relative().h(40).px(12).gap(8).items_center().rounded(4).cursor_pointer().flex_none()
          .border_1().border_color(on ? C.edge : C.line).bg(on ? "#c9a45c38" : "#00000000").when(!h.open, el => el.opacity(0.5))
          .on_click((_e, cx) => { this.hall = h.machine; this.page = 0; this.hover = null; cx.notify(); })
          .on_mouse_down("right", (e, cx) => { cx.stop_propagation(); this.openMenu({ key, newSpace: true, machine: h.machine, name: h.title }, e, cx); })
          .tooltip(h.where + (h.open ? "" : " (offline)") + " · right-click for a new table")
          .child(div().text_size(15).font_weight(700).whitespace_nowrap().child(h.title))
          .when(on, el => el.child(div().text_size(14).text_color(C.muted).whitespace_nowrap().child(h.where)))
          .child(div().min_w(22).px(7).rounded(10).text_size(13).font_weight(700).flex().justify_center()
            .bg(h.needs ? C.amber : C.line).text_color(h.needs ? "#1b1206" : C.muted).child(String(h.needs || h.adventurers.length)))
          .when(Boolean(this.menuFor(key)), el => el.child(this.menuFor(key)));
      })))
      .when(Boolean(low), el => el.child(h_flex().id("low-mead").h(36).px(10).gap(8).items_center().rounded(4).cursor_pointer()
        .bg("#5a1a1455").border_1().border_color(C.red).text_size(14)
        .tooltip("The cask lowest on mead\nClick to light up who drinks from it")
        .on_click((_e, cx) => { cx.stop_propagation(); this.account = this.account === low.key ? null : low.key; cx.notify(); })
        .child(image(ART + "cask.png").w(24).h(20))
        .child(div().child(low.name)).child(div().font_weight(700).text_color(C.red).child(least(low) + "%"))
        .when(Boolean(spent(low, Date.now())?.resets), el => el.child(div().text_color(C.muted).child("refills in " + spent(low, Date.now()).resets)))))
      .when(needs > 0, el => el.child(button("next", needs + " need" + (needs > 1 ? "" : "s") + " you · N", (_e, cx) => this.step(0, cx), { primary: true })))
      .child(button("close", "Close", () => this.close()));
  }

  // The hall: its baked room, the hearth and Huginn, then up to five tables and their adventurers.
  stage(hall, w, h, now) {
    const box = div().id("stage").relative().w(w).h(h).flex_none().overflow_hidden().rounded(6).border_2().border_color(C.edge).bg("#0d0a08")
      .child(image(ART + "hall.png").absolute().left((w - STAGE_W) / 2).top(0).w(STAGE_W).h(STAGE_H))
      .child(image(ART + "glow.png").absolute().left(w / 2 - 210).top(100).w(420).h(300).loop("opacity", { from: 0.55, to: 1, period: 1700 }))
      .child(image(ART + "hearth.gif").absolute().left(w / 2 - 72).top(160).w(144).h(128))
      .child(div().id("huginn").absolute().left(w / 2 + 64).top(122).w(80).h(80).tooltip("Huginn, the innkeeper")
        .child(image(ART + "raven.gif").size_full()))
      .children([[-30, 140, 1300], [-8, 120, 2100], [14, 132, 1700], [30, 112, 2500]].map(([dx, y, p]) =>
        div().absolute().left(w / 2 + dx).top(y).size(3).bg("#ffc060").loop("opacity", { from: 0, to: 1, period: p })));
    this.shownTables = [];
    if (!hall) return box.child(this.tools(w));
    const places = seats(w, h), per = places.length;
    // A filter or a lit cask keeps only the tables it touches.
    const tables = this.filter || this.account ? hall.tables.filter(t => t.adventurers.some(this.lit)) : hall.tables;
    this.per = per;
    this.shownTables = tables;
    const pages = Math.max(1, Math.ceil(tables.length / per));
    const page = Math.min(this.page, pages - 1), shown = tables.slice(page * per, page * per + per);
    // Back row first, so the front row's adventurers stand in front of it.
    const order = shown.map((t, i) => [t, places[i]]).sort((x, y) => x[1].y - y[1].y);
    for (const [t, seat] of order) box.child(this.table(t, seat, now));
    if (this.hover && this.byId.has(this.hover.id)) box.child(this.card(this.byId.get(this.hover.id), this.hover, w, h, now));
    box.child(v_flex().absolute().left(16).top(12).gap(2)
      .child(heading(hall.title, 24))
      .child(div().text_size(14).text_color("#d8cdb4").child(hall.where + " · " + hall.adventurers.length + " adventurers · " + hall.tables.length + " tables")));
    box.child(this.tools(w));
    if (!hall.open) box.child(this.sign("This hall is closed: " + hall.where + " is offline.", w, h));
    else if (!hall.tables.length) box.child(this.sign("The hall is quiet. Nobody is at the tables.", w, h));
    else if (!tables.length) box.child(this.sign("Nobody here fits " + (this.filter ? "this filter" : "that cask") + ". Esc clears it.", w, h));
    if (pages > 1) box.child(div().absolute().right(14).bottom(12)
      .child(button("page", "Tables " + (page + 1) + " of " + pages + " ›", (_e, cx) => { this.page = (page + 1) % pages; cx.notify(); }, { bg: "#1a120ae6" })));
    return box;
  }

  // The stage's top right: the filters, then Find and the keys; while finding, the search box and what it finds.
  tools(w) {
    const bar = h_flex().absolute().right(14).top(14).gap(6).items_center();
    if (this.searching) {
      const found = this.matches(), typed = this.search.value().trim();
      if (this.hit >= found.length) this.hit = 0;
      const list = v_flex().id("find-list").w(Math.min(520, w - 40)).p(6).gap(2).rounded(6).bg(C.panel).border_2().border_color(C.edge).shadow_lg()
        .children(found.length ? found.map((x, i) => h_flex().id("find-" + x.id).h(40).px(8).gap(10).items_center().rounded(4)
          .cursor_pointer().text_size(15).bg(i === this.hit ? C.raised : "#00000000").hover(s => s.bg(C.raised))
          .on_click((_e, cx) => { cx.stop_propagation(); this.found(x, cx); })
          .child(image(sprite(x.cls, x.mood)).w(26).h(32).flex_none())
          .child(div().flex_none().max_w(180).truncate().font_weight(700).child(x.name))
          .child(div().flex_1().min_w(0).truncate().text_size(13).text_color(C.muted)
            .child([[x.machine ?? "This computer", x.space?.name].filter(Boolean).join(" › "), x.activity].filter(Boolean).join(" · ")))
          .child(div().flex_none().text_size(13).text_color(TONE[x.mood]).child(MOOD_WORD[x.mood])))
          : [div().px(8).py(6).text_size(14).text_color(C.muted).child("Nobody fits")]);
      return bar.child(h_flex().relative().w(Math.min(520, w - 40))
        .child(Input.new(this.search).w_full().px(10).py(6).rounded(4).bg(C.deep).border_1().border_color(C.edge).text_size(15))
        .when(Boolean(typed), el => el.child(Popup.new("find", div().size(1)).absolute().left(0).top(40).anchor("top_left").content(list))));
    }
    const counts = Object.fromEntries(FILTERS.map(f => [f.id, (this.current?.adventurers ?? []).filter(a => f.test(a, this.clash)).length]));
    return bar
      .children(FILTERS.map(f => {
        const on = this.filter === f.id, n = counts[f.id], ink = FILTER_INK[f.id];
        return div().id("filter-" + f.id).h(32).px(12).rounded(16).flex().items_center().cursor_pointer().text_size(14).font_weight(700)
          .bg(on ? ink : "#1a120ae6").text_color(on ? "#1b1206" : ink).border_1().border_color(on ? ink : C.edgeDim)
          .when(!n && !on, el => el.opacity(0.5))
          .tooltip(f.id === "clash" ? "Working in the same checkout as another adventurer" : f.id === "hidden" ? "In no space, so Herdr's sidebar does not show them" : f.label)
          .on_click((_e, cx) => { cx.stop_propagation(); this.filter = on ? null : f.id; this.page = 0; cx.notify(); })
          .child(f.label + " · " + n);
      }))
      .child(h_flex().id("find").h(32).px(10).gap(6).rounded(16).items_center().cursor_pointer().bg("#1a120ae6").border_1().border_color(C.edgeDim)
        .text_size(14).tooltip("Find an adventurer").on_click((_e, cx) => { cx.stop_propagation(); this.openFind(cx); }).child("Find").child(cap("/")))
      .child(div().id("keys-help").cursor_pointer().tooltip("Keyboard (?)").on_click((_e, cx) => { cx.stop_propagation(); this.help = !this.help; cx.notify(); }).child(cap("?")));
  }

  sign(text, w, h) {
    return div().absolute().left(w / 2 - 220).top(h - 120).w(440).py(10).px(16).rounded(4).bg("#1a120ae6")
      .border_1().border_color(C.edgeDim).text_size(15).text_color(C.ink).flex().justify_center().child(text);
  }

  table(t, seat, now) {
    const list = t.adventurers.slice(0, 4), extra = t.adventurers.length - list.length, n = list.length;
    const step = n > 1 ? Math.min(52, 150 / (n - 1)) : 0, start = 140 - 32 - (step * (n - 1)) / 2;
    const box = div().absolute().left(seat.x).top(seat.y).w(280).h(240).when(seat.back, el => el.opacity(0.9))
      .child(div().absolute().left(30).top(150).w(220).h(34).rounded_full().bg("#0000008c"));
    list.forEach((a, i) => {
      const x = Math.round(start + step * i), tone = TONE[a.mood], key = "adv-" + a.id, on = a.id === this.selected;
      // Resting a long while, or outside the filter: faint.
      const faint = !this.lit(a) ? 0.3 : resting(a, now) ? 0.6 : 1;
      if (waiting(a) && faint === 1)
        box.child(div().absolute().left(x + 2).top(110).w(60).h(18).rounded_full().bg(tone + "aa").loop("opacity", { from: 0.35, to: 1, period: 1100 }));
      if (on) box.child(div().absolute().left(x).top(112).w(64).h(14).rounded_full().border_2().border_color(C.gold));
      box.child(div().id(key).absolute().left(x).top(42).w(64).h(80).cursor_pointer().opacity(faint)
        .on_hover((on, cx) => { this.hover = on ? { id: a.id, x: seat.x + x + 70, y: seat.y + 30 } : this.hover?.id === a.id ? null : this.hover; cx.notify(); })
        .on_click((_e, cx) => { cx.stop_propagation(); this.select(a, cx); })
        .on_mouse_down("right", (e, cx) => { cx.stop_propagation(); this.openMenu({ key, a, space: a.space, machine: a.machine, cwd: a.cwd }, e, cx); })
        .child(image(sprite(a.cls, a.mood)).size_full())
        .when(Boolean(this.menuFor(key)), el => el.child(this.menuFor(key))));
      const b = bubble(a.mood);
      if (b) box.child(image(ART + b).absolute().left(x + 26).top(4 + (i % 2) * 8).w(40).h(40).opacity(faint));
    });
    box.child(image(ART + "table.png").absolute().left(44).top(100).w(192).h(102));
    if (t.working) box.child(image(ART + "candle.gif").absolute().left(130).top(92).w(20).h(36));
    const letter = t.adventurers.map(a => this.src.handoff(a, this.byId)).find(d => d && now - d.at < 60000);
    if (letter) box.child(image(ART + "letter.png").absolute().left(70).top(30).w(42).h(33).loop("left", { from: 40, to: 150, period: 2600 }));
    const summary = t.needs ? t.needs + " need" + (t.needs > 1 ? "" : "s") + " you" : t.working ? t.working + " working" : "resting";
    // The space's checkout as Shepherd's sidebar shows it, and a warning when two work in one checkout.
    const g = this.src.spaceGit(t.id === "back-room" ? null : t.id);
    const note = g ? [g.ahead > 0 && "↑" + g.ahead, g.behind > 0 && "↓" + g.behind, g.dirty > 0 && "±" + g.dirty].filter(Boolean).join(" ") : "";
    const clash = t.adventurers.some(a => this.clash.has(a.id)), key = "table-" + t.id, space = t.adventurers[0]?.space;
    return box.child(div().absolute().left(-20).top(206).w(320).flex().justify_center()
      .child(h_flex().id(key).relative().px(12).py(5).gap(8).items_center().rounded(4).bg("#1a120ae6").border_1()
        .border_color(clash ? C.red : t.needs ? C.amber : C.edgeDim).text_size(seat.back ? 16 : 15).whitespace_nowrap()
        .when(Boolean(space?.id), el => el.on_mouse_down("right", (e, cx) => { cx.stop_propagation();
          this.openMenu({ key, space: { id: space.id, name: space.name }, machine: t.adventurers[0].machine, cwd: t.adventurers[0].cwd }, e, cx); }))
        .when(clash, el => el.tooltip("Two adventurers here work in the same checkout and can overwrite each other"))
        .child(div().font_weight(700).max_w(150).truncate().child(t.space))
        .child(div().text_color(t.needs ? C.amber : t.working ? C.green : C.muted).child(summary + (extra > 0 ? " · +" + extra : "")))
        .when(Boolean(note), el => el.child(div().text_color(C.muted).child(note)))
        .when(clash, el => el.child(div().text_color(C.red).font_weight(700).child("clash")))
        .when(Boolean(this.menuFor(key)), el => el.child(this.menuFor(key)))));
  }

  // The card that follows the pointer: who this is and what it wants, in a line or two.
  card(a, at, w, h, now) {
    const x = Math.min(at.x, w - 236), y = Math.min(at.y, h - 140), dry = waiting(a) && this.dry(a);
    return win().absolute().left(Math.max(8, x)).top(Math.max(8, y)).w(224).p(12).gap(2).text_size(14)
      .child(h_flex().gap(6).child(div().text_size(15).font_weight(700).truncate().child(a.name))
        .child(div().text_color(C.muted).whitespace_nowrap().child(CLASS_NAME[a.cls])))
      .child(div().font_weight(700).text_color(dry ? C.red : TONE[a.mood]).child(dry ? "Out of mead" + (dry.resets ? " · refills in " + dry.resets : "")
        : MOOD_WORD[a.mood] + (since(a.since) ? " · " + since(a.since) : "")))
      .when(stuck(a, now), el => el.child(div().text_color(C.amber).child("No change for " + since(a.since))))
      .when(this.clash.has(a.id), el => el.child(div().text_color(C.red).child("Shares a checkout with another worker")))
      .when(Boolean(a.activity), el => el.child(div().max_h(62).overflow_hidden().child(a.activity)))
      .child(div().mt(4).text_color(C.muted).child("Click to open · right-click for more"));
  }

  hud(w, h) {
    const gate = this.src.gate();
    return h_flex().w(w).h(h).flex_none().gap(16)
      .child(this.awayPanel())
      .when(this.accounts.length > 0, el => el.child(this.meadPanel(this.accounts)))
      .when(Boolean(gate), el => el.child(this.gatePanel(gate)));
  }

  awayPanel() {
    const box = win().flex_1().min_w(0).h_full().p(14).gap(8)
      .child(h_flex().gap(8).items_center().child(heading("While you were away", 17))
        .when(Boolean(this.awayFrom), el => el.child(div().text_size(13).text_color(C.muted).child(since(this.awayFrom)))
          .child(div().flex_1())
          .child(div().id("away-x").px(6).rounded(4).cursor_pointer().text_size(15).text_color(C.muted).hover(s => s.bg(C.raised))
            .tooltip("Put the chronicle away").on_click((_e, cx) => { cx.stop_propagation(); this.awayFrom = null; cx.notify(); }).child("×"))));
    const log = this.src.events() ?? this.list.map(a => ({ id: a.id, s: a.mood === "needs" ? "blocked" : a.mood === "hurt" ? "error" : a.mood, at: a.since }));
    const rows = this.awayFrom ? away(log, this.byId, this.awayFrom, this.opened, a => Boolean(this.dry(a))) : [];
    if (!rows.length) return box.child(div().text_size(15).text_color(C.muted).child(this.awayFrom ? "Nothing changed while you were away." : "Muninn starts the chronicle from now."));
    return box.child(v_flex().id("away").flex_1().min_h(0).gap(6).overflow_y_scrollbar().children(rows.slice(-12).reverse().map((r, i) =>
      h_flex().id("away-" + i).gap(10).text_size(15).cursor_pointer().hover(s => s.opacity(0.8))
        .on_click((_e, cx) => this.select(this.byId.get(r.id), cx))
        .child(div().w(44).flex_none().text_color(C.muted).child(clock(r.at)))
        .child(div().size(8).mt(7).flex_none().rounded_full().bg(r.s === "blocked" ? C.amber : r.s === "error" ? C.red : r.s === "working" ? C.green : C.blue))
        .child(div().flex_1().min_w(0).truncate().child(r.text)))));
  }

  // Kvasir's mead: every account's casks, the one that runs dry first on top. Click one to light up its drinkers.
  meadPanel(list) {
    const sorted = [...list].sort((x, y) => (least(x) ?? 101) - (least(y) ?? 101)), now = Date.now();
    const cask = acct => {
      const on = this.account === acct.key, drinkers = (acct.users ?? []).map(id => this.byId.get(id)).filter(Boolean);
      const stale = now - (acct.at ?? now) > 30 * 60000;
      return v_flex().id("cask-" + acct.key).p(8).gap(6).rounded(4).cursor_pointer().when(stale, el => el.opacity(0.6))
        .bg(on ? "#c9a45c26" : "#00000000").border_1().border_color(on ? C.edge : "#00000000").hover(s => s.border_color(C.edgeDim))
        .tooltip((on ? "Click to show everyone" : "Click to light up who drinks from it") + (stale ? "\nRead " + since(acct.at) + " ago" : ""))
        .on_click((_e, cx) => { cx.stop_propagation(); this.account = on ? null : acct.key; this.page = 0; cx.notify(); })
        .child(h_flex().gap(10).items_center()
          .child(image(ART + "cask.png").w(36).h(30).flex_none())
          .child(v_flex().flex_1().min_w(0)
            .child(div().text_size(15).font_weight(700).truncate().child(acct.plan || acct.name))
            .when(Boolean(acct.who), el => el.child(div().text_size(13).text_color(C.muted).truncate().child(acct.who))))
          .child(h_flex().flex_none().children(drinkers.slice(0, 4).map((a, i) => image(sprite(a.cls, a.mood)).w(20).h(25).ml(i ? -6 : 0))))
          .child(div().flex_none().text_size(13).text_color(C.muted).child(drinkers.length ? String(drinkers.length) : "idle")))
        .children(acct.windows.map(w => {
          const time = w.resets && w.span ? Math.max(0, Math.min(1, (w.resets - now) / w.span)) : null;
          const dry = w.out && w.out > now, color = w.left === null ? C.muted : w.left < 20 ? "#e0714a" : w.left < 50 ? C.amber : C.green;
          return h_flex().id("w-" + acct.key + "-" + w.label).gap(8).items_center().text_size(13)
            .tooltip(w.left === null ? w.label + ": no reading" : w.label + ": " + w.left + "% left" + (w.resets ? " · refills in " + inTime(w.resets, now) : "")
              + (dry ? " · at this pace it runs dry in " + inTime(w.out, now) : ""))
            .child(div().w(56).flex_none().truncate().text_color(C.muted).child(w.label))
            .child(div().relative().flex_1().min_w(0).h(8).rounded(4).bg(C.deep).border_1().border_color(C.line)
              .child(div().h_full().w((w.left ?? 0) + "%").rounded(4).bg(color))
              .when(time !== null, el => el.child(div().absolute().top(-3).h(14).w(2).bg(C.ink).left(time * 100 + "%"))))
            .child(div().w(40).flex_none().text_right().font_weight(700).text_color(color).child(w.left === null ? "–" : w.left + "%"))
            .child(div().w(84).flex_none().text_right().whitespace_nowrap().text_color(dry ? C.red : C.muted)
              .child(dry ? "dry in " + inTime(w.out, now) : w.resets ? "refills " + clock(w.resets) : ""));
        }));
    };
    return win().flex_1().min_w(0).h_full().p(14).gap(8).child(heading("Mead · Quota", 17))
      .child(v_flex().id("casks").flex_1().min_h(0).gap(4).overflow_y_scrollbar().children(sorted.map(cask)));
  }

  // Heimdall's gate: the travelers he wakes, and whether they can get in.
  gatePanel(state) {
    const now = Date.now(), coat = { chatgpt: "traveler-teal", claude: "traveler-orange" };
    const box = win().flex_1().min_w(0).h_full().p(14).gap(6).child(heading("At the gate", 17));
    if (this.gate.error) box.child(div().text_size(14).text_color(C.red).truncate().child(this.gate.error));
    return box.child(h_flex().gap(6).justify_between().children((state.residents ?? []).filter(r => r.active !== false).slice(0, 4).map(r => {
      const s = traveler(r, now), color = s.tone === "hurt" ? C.red : s.tone === "warn" ? C.amber : C.green;
      const look = coat[r.kind] ?? "traveler-blue";
      return v_flex().id("guest-" + r.id).w(96).items_center()
        .tooltip(s.vendor + " · wakes by " + (r.wake?.type ?? "none") + (r.lastWake?.detail ? " · " + r.lastWake.detail : ""))
        .child(image(ART + look + (s.tone === "hurt" ? "-still.png" : ".gif")).w(64).h(80).when(s.tone === "hurt", el => el.opacity(0.6)))
        .child(div().text_size(15).font_weight(700).truncate().child(r.name))
        .child(div().text_size(13).text_color(color).text_center().child(s.state));
    })));
  }

  questBoard(list) {
    const cards = board(list, this.src.gate(), this.dry).filter(c => !this.later.has(c.key));
    const cork = v_flex().id("board").flex_1().min_h(0).p(16).gap(18).rounded(4).bg(C.cork).overflow_y_scrollbar();
    if (!cards.length) cork.child(div().p(16).bg(C.parchment).text_color(C.quill).text_size(16).child("No quests pinned. Every adventurer is busy or resting."));
    cards.forEach((c, i) => cork.child(this.notice(c, i)));
    return v_flex().size_full().p(14).gap(12).rounded(6).bg(C.frame).border_2().border_color(C.plank)
      .child(div().self_center().px(22).py(6).rounded(4).bg(C.plank).border_2().border_color("#2a1a0c").child(heading("Quest Board", 20)))
      .child(cork);
  }

  notice(c, i) {
    const a = c.adventurer && this.byId.get(c.adventurer), need = c.need;
    const actions = h_flex().gap(8).items_center().flex_wrap();
    const ink = { bg: "#3a2410", ink: "#fbe9c4" };
    if (a) actions.child(button("open-" + c.key, a.mood === "done" ? "Review" : c.plain === "Out of mead" ? "Open" : "Answer", (_e, cx) => this.select(a, cx), ink));
    else if (need?.kind === "approval") {
      actions.child(button("seal-" + c.key, "Seal", (_e, cx) => this.decide("/approvals/" + need.id + "/decide", { decision: "approve" }, cx), ink));
      actions.child(button("deny-" + c.key, "Refuse", (_e, cx) => this.decide("/approvals/" + need.id + "/decide", { decision: "deny" }, cx), { ink: C.quill }));
    } else if (need?.kind === "question") {
      for (const [k, o] of (need.options ?? []).entries())
        actions.child(button("opt-" + c.key + "-" + k, o, (_e, cx) => this.decide("/questions/" + need.id + "/answer", { answer: o }, cx), ink));
      if (this.answering !== need.id) actions.child(button("ans-" + c.key, "Answer", (_e, cx) => { this.answering = need.id; this.reply.set_value(""); this.reply.focus(); cx.notify(); }, ink));
    } else if (need?.kind === "connect") {
      actions.child(button("refuse-" + c.key, "Refuse", (_e, cx) => this.decide("/connections/requests/" + need.id + "/deny", {}, cx), ink));
    } else if (need?.kind === "notice") {
      actions.child(button("dismiss-" + c.key, "Dismiss", (_e, cx) => this.decide("/notices/" + need.id + "/dismiss", {}, cx), ink));
    }
    actions.child(button("later-" + c.key, "Later", (_e, cx) => { this.later.add(c.key); cx.notify(); }, { ink: C.quill }));
    return v_flex().id("card-" + c.key).relative().ml(i % 2 ? 6 : 0).mr(i % 2 ? 0 : 6).p(16).gap(8).bg(C.parchment).text_color(C.quill).shadow_lg()
      .child(div().absolute().top(-7).left("50%").size(14).rounded_full().bg("#b8382a").border_1().border_color("#6a1a10"))
      .when(Boolean(c.sealed), el => el.child(image(ART + "seal.png").absolute().right(12).top(14).w(40).h(40)))
      .child(h_flex().gap(10).items_center()
        .child(div().font_family(HEAD).font_weight(700).text_size(15).text_color(KIND_INK[c.kind]).child(c.kind))
        .child(div().text_size(14).text_color(c.plain === "Out of mead" ? "#8a2f1c" : C.faded).child("· " + c.plain)))
      .child(div().pr(36).text_size(17).font_weight(600).max_h(100).overflow_hidden().child(c.text))
      .child(div().text_size(14).text_color(C.faded).child(c.from + (c.at ? " · " + since(c.at) + " ago" : "")))
      .when(need?.kind === "connect", el => el.child(div().text_size(14).text_color(C.faded).child("Approve it in a terminal: heimdall connect approve " + need.id)))
      .when(this.answering === need?.id, el => el.child(h_flex().gap(8)
        .child(Input.new(this.reply).flex_1().px(8).py(6).rounded(4).bg("#fffaea").border_1().border_color("#8a6a45").text_size(15))
        .child(button("send-" + c.key, "Send", (_e, cx) => this.answer(cx), ink))))
      .child(actions);
  }

  // The adventurer's sheet: who and where, how it runs, its checkout, what it said and asks, its party, and a reply.
  sheet(a, now) {
    const session = this.src.session(a), git = this.src.git(a), account = accountOf(this.accounts, a.id);
    const scr = this.screen?.id === a.id ? this.screen : null, q = this.queue(), at = q.findIndex(x => x.id === a.id);
    const parent = this.byId.get(a.parent), kids = family(a, this.list), mono = settings().font_family;
    const dry = waiting(a) && this.dry(a), failed = scr?.limit || dry || a.mood === "hurt";
    const mood = failed ? C.red : TONE[a.mood];
    const tag = text => div().px(8).py(2).rounded(4).bg(C.raised).text_size(14).text_color(C.ink).whitespace_nowrap().child(text);
    const box = win().size_full().p(16).gap(12);
    box.child(h_flex().gap(14).items_start()
      .child(image(sprite(a.cls, a.mood)).w(96).h(120).flex_none())
      .child(v_flex().flex_1().min_w(0).gap(6)
        .child(div().font_family(HEAD).font_weight(700).text_size(22).text_color(C.gold).truncate().child(a.name))
        .child(div().text_size(15).text_color(C.muted).child(CLASS_NAME[a.cls] + (a.program?.name ? " · " + a.program.name : "")))
        .child(h_flex().gap(6).flex_wrap().items_center().child(tag(a.machine ?? "This computer")).child(tag(a.space?.name ?? "Back room"))
          .child(div().id("copy-id").px(8).py(2).rounded(4).bg(C.raised).text_size(14).font_family(mono).text_color(C.muted).cursor_pointer()
            .hover(s => s.text_color(C.ink)).tooltip("Copy " + a.id + ", its address for hc")
            .on_click((_e, cx) => { cx.stop_propagation(); cx.write_to_clipboard(a.id); this.note = { text: "Copied " + a.id }; cx.notify(); })
            .child(a.id.split("/").pop()))
          .when(Boolean(parent), el => el.child(div().id("parent").text_size(14).cursor_pointer().text_color(C.muted)
            .hover(s => s.text_color(C.ink)).tooltip("Open its parent")
            .on_click((_e, cx) => { cx.stop_propagation(); this.select(parent, cx); }).child("↖ " + parent.name)))))
      .child(button("back", "Board", (_e, cx) => this.select(null, cx))));
    // Its state, then its place in the waiting queue.
    const state = scr?.limit || dry ? "Out of mead" : a.mood === "hurt" ? "Hurt" : waiting(a) ? "Waiting on you" : MOOD_WORD[a.mood];
    const nav = (id, text, tip, act) => div().id(id).h(30).min_w(30).px(8).rounded(4).flex().items_center().justify_center().cursor_pointer()
      .border_1().border_color(C.edgeDim).text_size(15).hover(s => s.opacity(0.85)).tooltip(tip).on_click((_e, cx) => { cx.stop_propagation(); act(cx); }).child(text);
    box.child(h_flex().gap(10).items_center().px(10).py(6).rounded(4).bg(mood + "22").border_l_4().border_color(mood)
      .child(div().font_weight(700).text_size(16).text_color(mood).child(state))
      .child(div().text_size(15).text_color(stuck(a, now) ? C.amber : C.muted).child((stuck(a, now) ? "no change for " : "") + since(a.since)))
      .when(this.clash.has(a.id), el => el.child(div().id("clash").text_size(14).font_weight(700).text_color(C.red)
        .tooltip("Another adventurer works in the same checkout; they can overwrite each other").child("shared checkout")))
      .child(div().flex_1())
      .when(at >= 0 && q.length > 1, el => el.child(h_flex().gap(6).items_center()
        .child(nav("prev", "‹", "Previous waiting (K)", cx => this.step(-1, cx)))
        .child(div().text_size(14).text_color(C.muted).child((at + 1) + " of " + q.length))
        .child(nav("next-w", "›", "Next waiting (J)", cx => this.step(1, cx)))))
      .when(at < 0 && q.length > 0, el => el.child(nav("first-w", "Next waiting ›", "The one that has waited longest (N)", cx => this.step(0, cx)))));
    const scroll = v_flex().id("sheet-body").flex_1().min_h(0).gap(12).overflow_y_scrollbar();
    if (session) scroll.child(h_flex().gap(12).items_center().flex_wrap().text_size(15)
      .when(Boolean(session.model), el => el.child(div().text_color(C.muted).child([session.model, [session.fast && "⚡", session.effort].filter(Boolean).join(" ")].filter(Boolean).join(" · "))))
      .when(session.left !== null, el => el.child(h_flex().id("ctx").gap(8).items_center()
        .tooltip(session.left + "% of its context left" + (session.tokens && session.size ? " · " + kilo(session.tokens) + " of " + kilo(session.size) + " tokens" : ""))
        .child(div().w(120).h(8).rounded(4).bg(C.deep)
          .child(div().h_full().rounded(4).w(Math.max(0, Math.min(100, session.left)) + "%").bg(session.left < 20 ? C.red : C.green)))
        .child(div().text_color(C.muted).child(session.left + "% of its context left"
          + (session.tokens && session.size ? " · " + kilo(session.size - session.tokens) + " free" : "")))))
      .when(Boolean(session.pr), el => {
        const pr = session.pr, ink = pr.state === "changes_requested" ? C.amber : pr.state === "draft" ? C.muted : C.ink;
        return el.child(div().id("pr").cursor_pointer().text_color(ink).hover(s => s.opacity(0.8))
          .tooltip((pr.kind === "mr" ? "Merge request" : "Pull request") + " #" + pr.n + (PR_STATE[pr.state] ? " · " + PR_STATE[pr.state] : ""))
          .on_click((_e, cx) => { cx.stop_propagation(); openURL(pr.url); }).child((pr.kind === "mr" ? "!" : "#") + pr.n + " ↗"));
      }));
    if (git) scroll.child(h_flex().gap(12).items_center().flex_wrap().text_size(15).text_color(C.muted)
      .child(div().id("branch").font_family(mono).text_color(C.ink).tooltip([a.cwd, git.upstream ? "Tracks " + git.upstream : git.files ? "Not pushed yet" : ""].filter(Boolean).join("\n"))
        .child("⎇ " + (git.branch ?? "?")))
      .when(git.ahead > 0, el => el.child(div().child("↑" + git.ahead)))
      .when(git.behind > 0, el => el.child(div().child("↓" + git.behind)))
      .when(Boolean(git.files) && !git.upstream, el => el.child(div().child("not pushed")))
      .child(div().id("files").text_color(git.dirty ? C.ink : C.muted)
        .when(git.dirty > 0 && Boolean(git.files), el => el.cursor_pointer().hover(s => s.underline()).tooltip(this.showFiles ? "Hide the files" : "Show the files")
          .on_click((_e, cx) => { cx.stop_propagation(); this.showFiles = !this.showFiles; cx.notify(); }))
        .child(git.dirty ? git.dirty + " changed" + (git.files ? this.showFiles ? " ▴" : " ▾" : "") : "clean")));
    if (this.showFiles && git?.files?.length) scroll.child(this.files(a, git, mono));
    if (account) scroll.child(h_flex().gap(10).items_center().flex_wrap().text_size(15)
      .child(image(ART + "cask.png").w(24).h(20)).child(div().font_weight(700).child(account.name))
      .children(account.windows.map(w => h_flex().gap(4).child(div().text_color(C.muted).child(w.label))
        .child(div().font_weight(700).text_color(w.left !== null && w.left < 20 ? C.red : C.ink).child(w.left === null ? "–" : w.left + "%"))
        .when(Boolean(w.resets), el => el.child(div().text_color(C.muted).child("refills in " + inTime(w.resets, now)))))));
    // Out of mead: when it can go on, and a way to hand its work to someone drinking from another cask.
    if (scr?.limit || dry) scroll.child(v_flex().p(12).gap(8).rounded(4).bg("#5a1a1433").border_1().border_color(C.red)
      .child(div().text_size(16).font_weight(700).text_color(C.red).child("It ran out of mead"))
      .child(div().text_size(15).child(scr?.limit?.until ? "It can work again at " + scr.limit.until + "."
        : dry?.resets ? "Its " + dry.label + " cask refills in " + dry.resets + "." : scr?.limit?.text ?? ""))
      .child(h_flex().gap(8).items_center()
        .child(div().flex_1().text_size(14).text_color(C.muted).child("Wait for it, or hand its work to an adventurer on another cask."))
        .child(button("dry-fwd", "Forward…", (_e, cx) => { this.mode = "forward"; this.note = null; cx.notify(); }))));
    const words = scr ? paragraphs(scr.message ?? []) : [];
    scroll.child(v_flex().gap(6).child(label("Last words"))
      .child(v_flex().gap(8).text_size(15).children(words.length ? words.slice(-8).map(p => div().child(p))
        : [div().text_color(C.muted).child(scr ? "Nothing said yet." : "Reading…")])));
    if (scr?.options?.length) scroll.child(this.asks(a, scr));
    if (kids.length) scroll.child(this.party(kids, now));
    box.child(scroll);
    if (a.program?.agent) box.child(this.composer(a, scr, q));
    const end = this.ending === a.id
      ? button("kill", "Confirm: end" + (kids.length ? " the party" : ""), () => { this.ending = null; run("terminal.kill", { terminal: a.id }); }, { bg: C.red, ink: C.quill })
      : button("end", kids.length ? "End party" : "End", (_e, cx) => { this.ending = a.id; cx.notify(); }, { ink: C.red });
    return box.child(h_flex().gap(8)
      .child(button("goto", a.pane ? "Go to terminal" : "Open in tab", () => this.go(a)))
      .child(button("peek", "Peek", () => this.peek(a)))
      .when(Boolean(a.program?.agent) && a.mood === "working", el => el.child(button("interrupt", "Interrupt", () => hc(["interrupt", a.id]))))
      .child(div().flex_1())
      .child(end));
  }

  // Its changed files as a tree: folders with how much changed under them (click folds them), files with their lines.
  files(a, git, mono) {
    const rows = changeRows(git.files, this.folded);
    const lines = (add, del) => h_flex().flex_none().gap(6).text_color(C.muted).when(add > 0, el => el.child("+" + add)).when(del > 0, el => el.child("−" + del));
    return v_flex().gap(6).child(label("Changed files"))
      .child(v_flex().py(4).rounded(4).bg(C.deep).border_1().border_color(C.line).text_size(14).font_family(mono)
        .children(rows.slice(0, 200).map(f => h_flex().id("file-" + f.path).px(10).pl(10 + f.depth * 14).h(26).gap(8).items_center()
          .cursor_pointer().hover(s => s.bg(C.raised))
          .when(f.dir, el => el.tooltip(f.count + " changed under " + f.path).on_click((_e, cx) => { cx.stop_propagation();
            if (!this.folded.delete(f.path)) this.folded.add(f.path); cx.notify(); })
            .child(div().w(12).flex_none().text_color(C.muted).child(f.open ? "▾" : "▸"))
            .child(div().flex_1().min_w(0).truncate().text_color(C.muted).child(f.name + "/"))
            .child(div().flex_none().text_color(C.muted).child(String(f.count)))
            .child(lines(f.add, f.del)))
          .when(!f.dir, el => {
            const opens = this.preview && f.mark !== "deleted" && !f.path.endsWith("/");
            return el.tooltip(f.path + " · " + f.mark + (opens ? "\nClick to preview" : ""))
              .on_click((_e, cx) => { cx.stop_propagation(); if (opens) openOverlay({ mod: PREVIEW_MOD, kind: "dialog", width: 1100, height: 760,
                props: { path: git.top + "/" + f.path, on: a.machine } }); })
              .child(div().w(12).flex_none().text_color(f.mark === "deleted" || f.mark === "conflict" ? C.red : C.muted).child(MARK[f.mark] ?? "M"))
              .child(div().flex_1().min_w(0).truncate().text_color(f.mark === "deleted" ? C.muted : C.ink).when(f.mark === "deleted", el => el.line_through()).child(f.name))
              .child(lines(f.add, f.del));
          })))
        .when(rows.length > 200, el => el.child(div().px(10).h(26).text_color(C.muted).child("and " + (rows.length - 200) + " more"))));
  }

  // Its question and choices as rows that read on their own; "Chat about this" is a link.
  asks(a, scr) {
    const chat = scr.extras.find(x => x.kind === "chat"), own = scr.extras.find(x => x.kind === "type");
    return v_flex().gap(8).p(12).rounded(4).bg("#f2b54414").border_1().border_color(C.amber + "88")
      .child(h_flex().gap(8).items_center()
        .child(div().flex_1().text_size(16).font_weight(700).text_color(C.amber).child(scr.question ?? "It asks"))
        .when(scr.tabs.length > 1, el => el.child(h_flex().gap(4).text_size(13).children(scr.tabs.flatMap((x, i) => [...(i ? [div().text_color(C.muted).child("›")] : []),
          div().text_color(x.done ? C.ink : i === scr.tabs.findIndex(y => !y.done) ? C.amber : C.muted).child((x.done ? "✓ " : "") + x.name)])))))
      .children(scr.options.map(o => h_flex().id("choice-" + o.n).gap(10).items_start().px(10).py(8).rounded(4).cursor_pointer()
        .bg(C.raised).border_1().border_color(o.recommended ? C.amber : C.raised).hover(s => s.opacity(0.85))
        .on_click((_e, cx) => this.choose(a, o.n, cx))
        .child(div().w(24).h(24).flex_none().rounded(4).bg(C.amber).text_color("#1b1206").font_weight(700).flex().items_center().justify_center().child(o.n))
        .child(v_flex().flex_1().min_w(0).gap(2)
          .child(h_flex().gap(8).items_center().child(div().min_w(0).text_size(15).font_weight(700).child(o.label))
            .when(Boolean(o.recommended), el => el.child(div().flex_none().px(6).rounded(8).bg(C.amber).text_color("#1b1206").text_size(13).font_weight(700).child("Recommended"))))
          .when(Boolean(o.about), el => el.child(div().text_size(14).text_color(C.muted).child(o.about))))))
      .when(Boolean(chat), el => el.child(h_flex().gap(6).items_center().text_size(14).text_color(C.muted)
        .child(div().child(own ? "None fits? Write your own below, or" : "Rather talk it over?"))
        .child(div().id("chat").cursor_pointer().text_color(C.ink).hover(s => s.underline())
          .on_click((_e, cx) => { cx.stop_propagation(); this.choose(a, chat.n, cx); this.input.focus(); }).child("chat about this"))
        .child(cap(chat.n))));
  }

  // Its party: sub-agents on any depth, indented; a letter shows while a handoff lands.
  party(kids, now) {
    return v_flex().gap(4).child(label("Its party"))
      .children(kids.map(({ a: k, depth }) => {
        const letter = this.src.handoff(k, this.byId), fresh = letter && now - letter.at < 60000;
        return h_flex().id("kid-" + k.id).h(36).pl(4 + (depth - 1) * 22).gap(10).items_center().rounded(4).cursor_pointer().text_size(15)
          .hover(s => s.bg(C.raised)).on_click((_e, cx) => { cx.stop_propagation(); this.select(k, cx); })
          .child(div().text_color(C.edgeDim).child(depth > 1 ? "└" : "·"))
          .child(image(sprite(k.cls, k.mood)).w(24).h(30).flex_none())
          .child(div().flex_none().font_weight(700).child(k.name))
          .when(Boolean(fresh), el => el.child(image(ART + "letter.png").w(21).h(16).loop("opacity", { from: 0.3, to: 1, period: 700 })))
          .child(div().flex_1().min_w(0).truncate().text_color(fresh ? C.gold : TONE[k.mood])
            .child(fresh ? letter.title : k.activity || MOOD_WORD[k.mood] + (since(k.since) ? " · " + since(k.since) : "")));
      }));
  }

  // The reply box and who gets it: this one, its parent, its party, a new sub-agent from a template, or forwarded.
  composer(a, scr, q) {
    const parent = this.byId.get(a.parent), kids = family(a, this.list), templates = this.templates.get(a.machine);
    if (!templates.some(x => x.name === this.template)) this.template = templates[0]?.name;
    const modes = [["one", "This one"], ...(parent ? [["parent", "Parent"]] : []), ...(kids.length ? [["all", "Party (" + kids.length + ")"]] : []),
      ...(templates.length ? [["new", "New sub-agent"]] : []), ["forward", "Forward…"]];
    if (!modes.some(([id]) => id === this.mode)) this.mode = "one";
    const own = scr?.extras.find(x => x.kind === "type"), next = waiting(a) && this.mode === "one" && q.some(x => x.id !== a.id);
    const fwd = this.mode === "forward" && this.byId.get(this.forwardTo);
    const pick = ([id, text]) => div().id("mode-" + id).flex_1().h(30).px(6).rounded(4).flex().items_center().justify_center()
      .text_size(14).font_weight(700).cursor_pointer().truncate()
      .bg(this.mode === id ? C.edge : "#00000000").text_color(this.mode === id ? "#1b1206" : C.muted)
      .on_click((_e, cx) => { cx.stop_propagation(); this.mode = id; this.note = null; cx.notify(); }).child(text);
    const box = v_flex().gap(8).pt(10).border_t_1().border_color(C.edgeDim)
      .child(h_flex().p(2).gap(2).rounded(4).bg(C.deep).children(modes.map(pick)));
    if (this.mode === "new") box.child(v_flex().id("templates").max_h(140).gap(2).overflow_y_scrollbar().children(templates.map(x =>
      h_flex().id("tpl-" + x.name).px(8).py(5).gap(8).items_center().rounded(4).cursor_pointer()
        .bg(x.name === this.template ? C.raised : "#00000000").hover(s => s.bg(C.raised))
        .on_click((_e, cx) => { cx.stop_propagation(); this.template = x.name; cx.notify(); })
        .child(div().w(14).text_color(C.gold).child(x.name === this.template ? "✓" : ""))
        .child(div().flex_none().text_size(15).font_weight(700).child(x.name))
        .child(div().flex_1().min_w(0).truncate().text_size(13).text_color(C.muted).child(x.about)))));
    if (this.mode === "forward") {
      const list = this.candidates();
      box.child(Input.new(this.find).w_full().px(8).py(5).rounded(4).bg(C.deep).border_1().border_color(C.edgeDim).text_size(15))
        .child(v_flex().gap(2).children(list.length ? list.map(x => {
          const on = this.forwardTo === x.id;
          return h_flex().id("fwd-" + x.id).h(34).px(8).gap(10).items_center().rounded(4).cursor_pointer().text_size(15)
            .bg(on ? C.raised : "#00000000").hover(s => s.bg(C.raised))
            .on_click((_e, cx) => { cx.stop_propagation(); this.forwardTo = on ? null : x.id; cx.notify(); })
            .child(image(sprite(x.cls, x.mood)).w(20).h(25).flex_none())
            .child(div().flex_none().max_w(180).truncate().font_weight(700).child(x.name))
            .child(div().flex_1().min_w(0).truncate().text_size(13).text_color(C.muted).child([x.machine ?? "This computer", x.space?.name].filter(Boolean).join(" › ")))
            .when(on, el => el.child(div().text_color(C.gold).child("✓")));
        }) : [div().px(8).text_size(14).text_color(C.muted).child("Nobody fits")]))
        .child(h_flex().id("include").gap(8).items_center().cursor_pointer().text_size(14).text_color(C.muted)
          .on_click((_e, cx) => { cx.stop_propagation(); this.include = !this.include; cx.notify(); })
          .child(div().size(16).rounded(3).border_1().border_color(this.include ? C.edge : C.edgeDim).bg(this.include ? C.edge : "#00000000")
            .flex().items_center().justify_center().text_size(12).text_color("#1b1206").child(this.include ? "✓" : ""))
          .child("Include its last words (" + (scr?.message.length ?? 0) + " lines)"));
    }
    const hint = this.mode === "new" ? "Runs in " + (a.cwd || "its home folder") : this.mode === "forward" ? (fwd ? "Your note goes first; Enter forwards" : "Pick who gets it")
      : "Enter sends · Esc goes back";
    const go = this.mode === "new" ? "Send off" : this.mode === "forward" ? "Forward" : (own && this.mode === "one" ? "Answer" : "Send") + (next ? " & next" : "");
    return box.child(Textarea.new(this.input).w_full().px(10).py(8).rounded(4).bg(C.deep).border_1().border_color(C.edgeDim).text_size(15))
      .child(h_flex().gap(8).items_center()
        .child(div().flex_1().min_w(0).truncate().text_size(14).text_color(this.note?.ink ?? C.muted).child(this.note?.text ?? hint))
        .child(button("send", go, (_e, cx) => this.send(cx), { primary: true })));
  }

  // Every key on one card over the hall; a click anywhere or Esc puts it away.
  helpCard() {
    const keys = [["/", "Find an adventurer"], ["↑ ↓", "Walk this hall's adventurers"], ["← →", "Go to another hall"],
      ["Enter", "Write to the open one"], ["1–9", "Press one of its choices"], ["M", "Its menu (also Shift+F10)"],
      ["N", "The one waiting longest"], ["J  K", "Next or previous waiting"], ["Esc", "Close search, menu, sheet, filter, then the hall"], ["?", "This card"]];
    return div().id("help").absolute().inset_0().flex().items_center().justify_center().bg("#00000088")
      .on_click((_e, cx) => { cx.stop_propagation(); this.help = false; cx.notify(); })
      .child(win().w(460).p(20).gap(10).child(heading("Keys of the hall", 20))
        .children(keys.map(([k, what]) => h_flex().gap(14).items_center().text_size(15)
          .child(div().w(80).flex_none().flex().justify_end().child(cap(k)))
          .child(div().child(what)))));
  }
}
