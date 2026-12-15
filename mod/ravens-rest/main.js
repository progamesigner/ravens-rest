// Raven's Rest: herdr-core's agents as adventurers in a guild hall, one hall per machine.
import { View, div, image } from "gpui-kit";
import { h_flex, v_flex, Input, InputState, Textarea, TextareaState } from "gpui-base";
import { agents, checking, closeOverlay, exec, hc, home, machines, nextCommand, panes, props, readTextFile, run, setBadge, shared, spaces, terminals } from "herdr";
import { CLASS_NAME, MOOD_WORD, adventurers, away, board, halls, seats, waiting } from "./model.js";
import { Gate, HEIMDALL_CONFIG, OwnEvents, OwnGit, first, launchHandoff, shepherdEvents, shepherdGit, shepherdHandoff, shepherdQuota, shepherdSession, traveler } from "./sources.js";
import { paragraphs, parseScreen } from "./screen.js";

const ART = "mods/ravens-rest/art/";
const BODY = "Atkinson Hyperlegible Next", HEAD = "Cinzel";
const C = {
  night: "#0b0907", panel: "#191c2b", edge: "#c9a45c", edgeDim: "#6e5a32", ink: "#f1e6cf", muted: "#b9b09a", gold: "#f3d999",
  amber: "#f2b544", green: "#9ad07a", red: "#ff9a7a", blue: "#8fb4ee", parchment: "#f4e6c2", quill: "#2a1c10", faded: "#6a5030",
  cork: "#a5774a", frame: "#5a3a1c", plank: "#8a5a2e", plate: "#1a120a",
};
const TONE = { needs: C.amber, hurt: C.red, working: C.green, done: C.blue, idle: C.muted, plain: C.muted };
const KIND_INK = { Writ: "#8a2f1c", Petition: "#7a4a12", Report: "#2f5a8a" };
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

export default class RavensRest extends View {
  init(_props, cx) {
    this.focus = cx.focus_handle();
    this.focus.focus();
    this.size = { width: 1440, height: 940 };
    this.hall = undefined; // A machine name; undefined picks the busiest hall.
    this.page = 0;
    this.selected = null;
    this.hover = null;
    this.screen = null;
    this.note = null;
    this.later = new Set();
    this.answering = null;
    this.opened = Date.now();
    const seen = Number(localStorage.getItem("seen")) || 0;
    this.awayFrom = seen && this.opened - seen > 60000 ? seen : null;
    this.input = TextareaState.new({ placeholder: "Write to this adventurer", rows: 2 });
    this.input.on("submit", (_e, cx) => this.send(cx));
    this.input.on("focus", () => { this.typing = true; });
    this.input.on("blur", () => { this.typing = false; });
    this.reply = InputState.new({ placeholder: "Your answer" });
    this.reply.on("submit", (_e, cx) => this.answer(cx));
    this.reply.on("focus", () => { this.typing = true; });
    this.reply.on("blur", () => { this.typing = false; });

    // Each fact's sources, first answer wins: Shepherd's when present, else the hall's own or nothing.
    this.ownEvents = new OwnEvents(localStorage);
    this.ownGit = new OwnGit();
    this.gate = new Gate();
    this.src = {
      session: first(shepherdSession),
      quota: first(shepherdQuota(shared)),
      events: first(shepherdEvents(shared), () => this.ownEvents.read()),
      handoff: first(shepherdHandoff, launchHandoff),
      git: first(a => shepherdGit(shared)(a.space?.id), a => this.ownGit.read(a)),
      gate: first(() => this.gate.read()),
    };
    if (checking()) return;

    cx.timer.every(1000, cx => {
      localStorage.setItem("seen", String(Date.now()));
      this.ownEvents.observe(this.list ?? [], Date.now());
      if (this.selected && Date.now() - (this.readAt ?? 0) > 3000) this.read(this.selected, cx);
    });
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
    this.selected = a?.id ?? null;
    this.screen = null;
    this.note = null;
    this.input.set_value("");
    if (a) {
      this.hall = a.machine;
      this.read(a.id, cx);
      if (!this.src.git(a)) this.ownGit.refresh(a, exec).then(() => cx.notify());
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

  queue() { return (this.list ?? []).filter(waiting).sort((x, y) => (x.since ?? 0) - (y.since ?? 0)); }

  next(cx) {
    const q = this.queue(), at = q.findIndex(a => a.id === this.selected);
    this.select(q[(at + 1) % Math.max(1, q.length)] ?? null, cx);
  }

  async choose(a, n, cx) {
    const keys = this.screen?.id === a.id && this.screen.options.find(o => o.n === n)?.keys;
    const r = await hc(["keys", a.id, ...(keys ?? [n])]).catch(() => ({ code: 1 }));
    this.note = r.code === 0 ? { text: "Pressed " + n } : { text: "Could not press " + n, ink: C.red };
    cx.timer.after(800, cx => this.read(a.id, cx));
    cx.notify();
  }

  async send(cx) {
    const a = this.byId?.get(this.selected), text = this.input.value().trim();
    if (!a || !text || this.sending) return;
    const own = this.screen?.id === a.id && this.screen.extras.find(x => x.kind === "type");
    this.sending = true;
    if (own) await hc(["keys", a.id, own.n]).catch(() => null);
    const r = await hc(["send", ...(own ? ["--force"] : []), a.id, text]).catch(e => ({ code: 1, stderr: String(e.message ?? e) }));
    this.sending = false;
    if (r.code !== 0) { this.note = { text: (r.stderr || "Could not send").trim().split("\n")[0], ink: C.red }; return cx.notify(); }
    this.input.set_value("");
    this.note = { text: "Sent to " + a.name };
    const after = this.queue().find(x => x.id !== a.id);
    if (waiting(a) && after) return this.select(after, cx);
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

  go(a) {
    closeOverlay(props().overlay);
    run(a.pane ? "pane.focus" : "agent.focus", { terminal: a.id });
  }

  keys(e, cx) {
    if (e.key === "escape") {
      cx.stop_propagation();
      if (this.answering) { this.answering = null; cx.notify(); } else if (this.selected) this.select(null, cx);
      else closeOverlay(props().overlay);
      return;
    }
    if (this.typing) return;
    const a = this.byId?.get(this.selected);
    const list = this.halls ?? [], at = list.findIndex(h => h.machine === this.current?.machine);
    if (e.key === "n") this.next(cx);
    else if ((e.key === "left" || e.key === "right") && list.length) {
      this.hall = list[(at + (e.key === "right" ? 1 : list.length - 1)) % list.length].machine;
      this.page = 0;
      cx.notify();
    } else if (e.key === "enter" && a) this.input.focus();
    else if (/^[1-9]$/.test(e.key) && a && this.screen?.id === a.id && [...this.screen.options, ...this.screen.extras].some(o => o.n === e.key)) this.choose(a, e.key, cx);
    else return;
    cx.stop_propagation();
  }

  render(cx) {
    const list = adventurers({ spaces: spaces(), panes: panes(), terminals: terminals(), agents: agents() });
    this.list = list;
    this.byId = new Map(list.map(a => [a.id, a]));
    this.halls = halls(list, machines());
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
    const root = v_flex().id("root").size_full().p(16).gap(16).bg(C.night).font_family(BODY).text_color(C.ink)
      .track_focus(this.focus).on_key_down((e, cx) => this.keys(e, cx))
      .on_size_change((size, cx) => { this.size = size; cx.notify(); });
    root.child(this.header(needs));
    const selected = this.byId.get(this.selected);
    return root.child(h_flex().flex_1().min_h(0).gap(16).items_start()
      .child(v_flex().w(stageW).flex_none().gap(16)
        .child(this.stage(hall, stageW, stageH))
        .child(this.hud(stageW, hudH)))
      .child(v_flex().flex_1().min_w(0).h_full()
        .child(selected ? this.sheet(selected) : this.questBoard(list))));
  }

  header(needs) {
    const close = () => closeOverlay(props().overlay);
    return win().h(56).flex_none().flex_row().items_center().gap(16).px(18)
      .child(heading("Raven's Rest", 24))
      .child(h_flex().flex_1().min_w(0).gap(6).overflow_hidden().children(this.halls.map((h, i) => {
        const on = h === this.current;
        return h_flex().id("hall-" + i).h(40).px(12).gap(8).items_center().rounded(4).cursor_pointer().flex_none()
          .border_1().border_color(on ? C.edge : "#3a3a52").bg(on ? "#c9a45c38" : "#00000000").when(!h.open, el => el.opacity(0.5))
          .on_click((_e, cx) => { this.hall = h.machine; this.page = 0; this.hover = null; cx.notify(); })
          .tooltip(h.where + (h.open ? "" : " (offline)"))
          .child(div().text_size(15).font_weight(700).whitespace_nowrap().child(h.title))
          .when(on, el => el.child(div().text_size(14).text_color(C.muted).whitespace_nowrap().child(h.where)))
          .child(div().min_w(22).px(7).rounded(10).text_size(13).font_weight(700).flex().justify_center()
            .bg(h.needs ? C.amber : "#3a3a52").text_color(h.needs ? "#1b1206" : C.muted).child(String(h.needs || h.adventurers.length)));
      })))
      .when(needs > 0, el => el.child(button("next", needs + " need" + (needs > 1 ? "" : "s") + " you · N", (_e, cx) => this.next(cx), { primary: true })))
      .child(button("close", "Close", close));
  }

  // The hall: its baked room, the hearth and Huginn, then up to five tables and their adventurers.
  stage(hall, w, h) {
    const box = div().id("stage").relative().w(w).h(h).flex_none().overflow_hidden().rounded(6).border_2().border_color(C.edge).bg("#0d0a08")
      .child(image(ART + "hall.png").absolute().left((w - STAGE_W) / 2).top(0).w(STAGE_W).h(STAGE_H))
      .child(image(ART + "glow.png").absolute().left(w / 2 - 210).top(100).w(420).h(300).loop("opacity", { from: 0.55, to: 1, period: 1700 }))
      .child(image(ART + "hearth.gif").absolute().left(w / 2 - 72).top(160).w(144).h(128))
      .child(div().id("huginn").absolute().left(w / 2 + 64).top(122).w(80).h(80).tooltip("Huginn, the innkeeper")
        .child(image(ART + "raven.gif").size_full()))
      .children([[-30, 140, 1300], [-8, 120, 2100], [14, 132, 1700], [30, 112, 2500]].map(([dx, y, p]) =>
        div().absolute().left(w / 2 + dx).top(y).size(3).bg("#ffc060").loop("opacity", { from: 0, to: 1, period: p })));
    if (!hall) return box;
    const places = seats(w, h), per = places.length, pages = Math.max(1, Math.ceil(hall.tables.length / per));
    const page = Math.min(this.page, pages - 1), shown = hall.tables.slice(page * per, page * per + per);
    // Back row first, so the front row's adventurers stand in front of it.
    const order = shown.map((t, i) => [t, places[i]]).sort((x, y) => x[1].y - y[1].y);
    for (const [t, seat] of order) box.child(this.table(t, seat));
    if (this.hover && this.byId.has(this.hover.id)) box.child(this.card(this.byId.get(this.hover.id), this.hover, w, h));
    box.child(v_flex().absolute().left(16).top(12).gap(2)
      .child(heading(hall.title, 24))
      .child(div().text_size(14).text_color("#d8cdb4").child(hall.where + " · " + hall.adventurers.length + " adventurers · " + hall.tables.length + " tables")));
    if (!hall.open) box.child(this.sign("This hall is closed: " + hall.where + " is offline.", w, h));
    else if (!hall.tables.length) box.child(this.sign("The hall is quiet. Nobody is at the tables.", w, h));
    if (pages > 1) box.child(div().absolute().right(14).bottom(12)
      .child(button("page", "Tables " + (page + 1) + " of " + pages + " ›", (_e, cx) => { this.page = (page + 1) % pages; cx.notify(); }, { bg: "#1a120ae6" })));
    return box;
  }

  sign(text, w, h) {
    return div().absolute().left(w / 2 - 220).top(h - 120).w(440).py(10).px(16).rounded(4).bg("#1a120ae6")
      .border_1().border_color(C.edgeDim).text_size(15).text_color(C.ink).flex().justify_center().child(text);
  }

  table(t, seat) {
    const list = t.adventurers.slice(0, 4), extra = t.adventurers.length - list.length, n = list.length;
    const step = n > 1 ? Math.min(52, 150 / (n - 1)) : 0, start = 140 - 32 - (step * (n - 1)) / 2;
    const now = Date.now();
    const box = div().absolute().left(seat.x).top(seat.y).w(280).h(240).when(seat.back, el => el.opacity(0.9))
      .child(div().absolute().left(30).top(150).w(220).h(34).rounded_full().bg("#0000008c"));
    list.forEach((a, i) => {
      const x = Math.round(start + step * i), tone = TONE[a.mood];
      if (a.mood === "needs" || a.mood === "hurt")
        box.child(div().absolute().left(x + 2).top(110).w(60).h(18).rounded_full().bg(tone + "aa").loop("opacity", { from: 0.35, to: 1, period: 1100 }));
      box.child(div().id("adv-" + a.id).absolute().left(x).top(42).w(64).h(80).cursor_pointer()
        .on_hover((on, cx) => { this.hover = on ? { id: a.id, x: seat.x + x + 70, y: seat.y + 30 } : this.hover?.id === a.id ? null : this.hover; cx.notify(); })
        .on_click((_e, cx) => { cx.stop_propagation(); this.select(a, cx); })
        .child(image(sprite(a.cls, a.mood)).size_full()));
      const b = bubble(a.mood);
      if (b) box.child(image(ART + b).absolute().left(x + 26).top(4 + (i % 2) * 8).w(40).h(40));
    });
    box.child(image(ART + "table.png").absolute().left(44).top(100).w(192).h(102));
    if (t.working) box.child(image(ART + "candle.gif").absolute().left(130).top(92).w(20).h(36));
    const letter = t.adventurers.map(a => this.src.handoff(a, this.byId)).find(d => d && now - d.at < 60000);
    if (letter) box.child(image(ART + "letter.png").absolute().left(70).top(30).w(42).h(33).loop("left", { from: 40, to: 150, period: 2600 }));
    const summary = t.needs ? t.needs + " need" + (t.needs > 1 ? "" : "s") + " you" : t.working ? t.working + " working" : "resting";
    return box.child(div().absolute().left(0).top(206).w(280).flex().justify_center()
      .child(h_flex().px(12).py(5).gap(8).items_center().rounded(4).bg("#1a120ae6").border_1()
        .border_color(t.needs ? C.amber : C.edgeDim).text_size(seat.back ? 16 : 15).whitespace_nowrap()
        .child(div().font_weight(700).max_w(150).truncate().child(t.space))
        .child(div().text_color(t.needs ? C.amber : t.working ? C.green : C.muted).child(summary + (extra > 0 ? " · +" + extra : "")))));
  }

  // The card that follows the pointer: who this is and what it wants, in a line or two.
  card(a, at, w, h) {
    const x = Math.min(at.x, w - 236), y = Math.min(at.y, h - 140);
    return win().absolute().left(Math.max(8, x)).top(Math.max(8, y)).w(224).p(12).gap(2).text_size(14)
      .child(h_flex().gap(6).child(div().text_size(15).font_weight(700).truncate().child(a.name))
        .child(div().text_color(C.muted).whitespace_nowrap().child(CLASS_NAME[a.cls])))
      .child(div().font_weight(700).text_color(TONE[a.mood]).child(MOOD_WORD[a.mood] + (since(a.since) ? " · " + since(a.since) : "")))
      .when(Boolean(a.activity), el => el.child(div().max_h(62).overflow_hidden().child(a.activity)))
      .child(div().mt(4).text_color(C.muted).child("Click to open"));
  }

  hud(w, h) {
    const quota = this.src.quota(), gate = this.src.gate();
    return h_flex().w(w).h(h).flex_none().gap(16)
      .child(this.awayPanel())
      .when(Boolean(quota), el => el.child(this.meadPanel(quota)))
      .when(Boolean(gate), el => el.child(this.gatePanel(gate)));
  }

  awayPanel() {
    const box = win().flex_1().min_w(0).h_full().p(14).gap(8).child(heading("While you were away", 17));
    const log = this.src.events() ?? this.list.map(a => ({ id: a.id, s: a.mood === "needs" ? "blocked" : a.mood === "hurt" ? "error" : a.mood, at: a.since }));
    const rows = this.awayFrom ? away(log, this.byId, this.awayFrom, this.opened) : [];
    if (!rows.length) return box.child(div().text_size(15).text_color(C.muted).child(this.awayFrom ? "Nothing changed while you were away." : "Muninn starts the chronicle from now."));
    return box.child(v_flex().id("away").flex_1().min_h(0).gap(6).overflow_y_scrollbar().children(rows.slice(-12).reverse().map((r, i) =>
      h_flex().id("away-" + i).gap(10).text_size(15).cursor_pointer().hover(s => s.opacity(0.8))
        .on_click((_e, cx) => this.select(this.byId.get(r.id), cx))
        .child(div().w(44).flex_none().text_color(C.muted).child(clock(r.at)))
        .child(div().flex_1().min_w(0).truncate().child(r.text)))));
  }

  // Kvasir's mead: each account's casks, the one that runs dry first on top.
  meadPanel(list) {
    const least = a => a.windows.reduce((m, w) => (w.left === null ? m : Math.min(m ?? 101, w.left)), null);
    const sorted = [...list].sort((x, y) => (least(x) ?? 101) - (least(y) ?? 101)).slice(0, 3), now = Date.now();
    return win().flex_1().min_w(0).h_full().p(14).gap(10).child(heading("Mead · Quota", 17)).children(sorted.map(a => {
      const left = least(a), w = a.windows.find(w => w.left === left) ?? a.windows[0] ?? {};
      const time = w.resets && w.span ? Math.max(0, Math.min(1, (w.resets - now) / w.span)) : null;
      const dry = w.out && w.out > now, color = left === null ? C.muted : left < 20 ? "#e0714a" : left < 50 ? C.amber : C.green;
      const note = left === null ? "no reading" : left + "%" + (dry ? " · runs dry " + clock(w.out) : w.resets ? " · refills " + clock(w.resets) : "");
      return h_flex().gap(10).items_center()
        .child(image(ART + "cask.png").w(42).h(36).flex_none())
        .child(v_flex().flex_1().min_w(0).gap(4)
          .child(h_flex().justify_between().gap(8).text_size(15).child(div().truncate().child(a.name))
            .child(div().whitespace_nowrap().text_color(dry ? C.red : C.muted).child(note)))
          .child(div().relative().h(8).rounded(4).bg("#0d0f18").border_1().border_color("#3a3a52")
            .child(div().h_full().w((left ?? 0) + "%").rounded(4).bg(color))
            .when(time !== null, el => el.child(div().absolute().top(-3).h(14).w(2).bg(C.ink).left(time * 100 + "%")))));
    }));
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
    const cards = board(list, this.src.gate()).filter(c => !this.later.has(c.key));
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
    if (a) actions.child(button("open-" + c.key, a.mood === "done" ? "Review" : "Answer", (_e, cx) => this.select(a, cx), ink));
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
        .child(div().text_size(14).text_color(C.faded).child("· " + c.plain)))
      .child(div().pr(36).text_size(17).font_weight(600).max_h(100).overflow_hidden().child(c.text))
      .child(div().text_size(14).text_color(C.faded).child(c.from + (c.at ? " · " + since(c.at) + " ago" : "")))
      .when(need?.kind === "connect", el => el.child(div().text_size(14).text_color(C.faded).child("Approve it in a terminal: heimdall connect approve " + need.id)))
      .when(this.answering === need?.id, el => el.child(h_flex().gap(8)
        .child(Input.new(this.reply).flex_1().px(8).py(6).rounded(4).bg("#fffaea").border_1().border_color("#8a6a45").text_size(15))
        .child(button("send-" + c.key, "Send", (_e, cx) => this.answer(cx), ink))))
      .child(actions);
  }

  // The adventurer's sheet: who, what they said last, their choices, and a reply.
  sheet(a) {
    const session = this.src.session(a), git = this.src.git(a), quota = this.src.quota();
    const account = quota?.find(q => q.users?.includes(a.id)), scr = this.screen?.id === a.id ? this.screen : null;
    const q = this.queue(), mood = TONE[a.mood];
    const tag = text => div().px(8).py(2).rounded(4).bg("#2a2d40").text_size(14).text_color(C.ink).whitespace_nowrap().child(text);
    const box = win().size_full().p(16).gap(12);
    box.child(h_flex().gap(14).items_start()
      .child(image(sprite(a.cls, a.mood)).w(96).h(120).flex_none())
      .child(v_flex().flex_1().min_w(0).gap(6)
        .child(div().font_family(HEAD).font_weight(700).text_size(22).text_color(C.gold).truncate().child(a.name))
        .child(div().text_size(15).text_color(C.muted).child(CLASS_NAME[a.cls] + (a.program?.name ? " · " + a.program.name : "")))
        .child(h_flex().gap(6).flex_wrap().child(tag(a.machine ?? "This computer")).child(tag(a.space?.name ?? "Back room")).child(tag(a.id))))
      .child(button("back", "Board", (_e, cx) => this.select(null, cx))));
    box.child(h_flex().gap(10).items_center().px(10).py(8).rounded(4).bg(mood + "22").border_l_4().border_color(mood)
      .child(div().font_weight(700).text_size(16).text_color(mood).child(MOOD_WORD[a.mood]))
      .child(div().text_size(15).text_color(C.muted).child(since(a.since)))
      .child(div().flex_1())
      .when(q.length > (waiting(a) ? 1 : 0), el => el.child(button("step", "Next waiting ›", (_e, cx) => this.next(cx)))));
    if (session) box.child(h_flex().gap(10).items_center().text_size(15)
      .child(div().text_color(C.muted).child([session.model, [session.fast && "⚡", session.effort].filter(Boolean).join(" ")].filter(Boolean).join(" · ")))
      .when(session.left !== null, el => el.child(div().w(120).h(8).rounded(4).bg("#0d0f18")
        .child(div().h_full().rounded(4).w(Math.max(0, Math.min(100, session.left)) + "%").bg(session.left < 20 ? C.red : C.green)))
        .child(div().text_color(C.muted).child(session.left + "% of its context left"))));
    if (git) box.child(div().text_size(15).text_color(C.muted).child([git.branch && "⎇ " + git.branch, git.ahead > 0 && "↑" + git.ahead,
      git.behind > 0 && "↓" + git.behind, git.dirty > 0 ? "±" + git.dirty + " changed" : "clean"].filter(Boolean).join("  ")));
    if (account) box.child(div().text_size(15).text_color(C.muted).child("Mead · " + account.name + ": " + account.windows
      .map(w => w.label + " " + (w.left === null ? "–" : w.left + "%")).join(" · ")));
    if (scr?.limit) box.child(div().p(10).rounded(4).bg("#5a1a1433").border_1().border_color(C.red).text_size(15).text_color(C.red)
      .child("Out of mead" + (scr.limit.until ? " until " + scr.limit.until : "") + "."));
    const words = scr ? paragraphs(scr.message ?? []) : [];
    box.child(v_flex().id("said").flex_1().min_h(0).gap(8).overflow_y_scrollbar().text_size(15)
      .children(words.length ? words.slice(-8).map(p => div().child(p)) : [div().text_color(C.muted).child(scr ? "Nothing said yet." : "Reading…")]));
    if (scr?.question) box.child(div().text_size(16).font_weight(700).child(scr.question));
    if (scr?.options?.length) box.child(v_flex().gap(6).children(scr.options.map(o => h_flex().id("choice-" + o.n).gap(10).items_center()
      .px(10).py(6).rounded(4).cursor_pointer().bg("#2a2d40").hover(s => s.opacity(0.85))
      .on_click((_e, cx) => this.choose(a, o.n, cx))
      .child(div().w(22).h(22).rounded(4).bg(C.amber).text_color("#1b1206").font_weight(700).flex().items_center().justify_center().child(o.n))
      .child(div().flex_1().min_w(0).text_size(15).child(o.label + (o.recommended ? "  (recommended)" : ""))))));
    if (a.program?.agent) box.child(v_flex().gap(8)
      .child(Textarea.new(this.input).w_full().px(10).py(8).rounded(4).bg("#0f1220").border_1().border_color(C.edgeDim).text_size(15))
      .child(h_flex().gap(8).items_center()
        .child(div().flex_1().min_w(0).truncate().text_size(14).text_color(this.note?.ink ?? C.muted).child(this.note?.text ?? "Enter sends · Esc goes back"))
        .child(button("send", "Send", (_e, cx) => this.send(cx), { primary: true }))));
    return box.child(h_flex().gap(8)
      .child(button("goto", a.pane ? "Go to terminal" : "Open in tab", () => this.go(a)))
      .when(a.mood === "working", el => el.child(button("interrupt", "Interrupt", () => hc(["interrupt", a.id])))));
  }
}
