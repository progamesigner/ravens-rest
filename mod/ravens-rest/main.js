// Raven's Rest: a projection of the ravens hub. All state lives in the daemon; this view only shows it and sends commands.
import { View, div } from "gpui-kit";
import { h_flex, v_flex, Input, InputState, ScrollHandle } from "gpui-base";
import { theme, home, checking, readTextFile, notify, setBadge, nextCommand } from "herdr";

const CONFIG = "/.config/ravens/owner.json"; // {"url": "http://host:7842", "token": "ro_..."}
const ICON = { question: "?", approval: "!", notice: "✉", "task.failed": "✗", "task.waiting": "…", connect: "⚿" };
const STATUS = { queued: "○", received: "◔", running: "◑", waiting: "…", completed: "●", failed: "✗", cancelled: "–" };

export default class RavensRest extends View {
  init(_props, cx) {
    this.h = cx.focus_handle();
    this.input = InputState.new({ placeholder: "d: dispatch a task to the selected resident" });
    this.input.on("submit", (_e, cx) => this.submit(cx));
    this.input.on("blur", (_e, cx) => { this.mode = null; cx.notify(); });
    this.needsScroll = ScrollHandle.new();
    this.state = null;
    this.error = null;
    this.resident = 0; // selected resident index
    this.item = 0; // selected needs-you index
    this.mode = null; // null | "dispatch" | "answer" | "message"
    this.seenNeeds = new Set();
    if (checking()) { this.state = SAMPLE; return; }
    cx.spawn(async (cx) => {
      try {
        const raw = await readTextFile(home() + CONFIG);
        if (!raw) throw new Error(`write ~${CONFIG} with {"url","token"} (ravens owner-token)`);
        this.cfg = JSON.parse(raw);
      } catch (e) { this.error = String(e.message ?? e); cx.notify(); return; }
      this.loop(cx);
    });
    cx.spawn(async (cx) => {
      for (;;) {
        const c = await nextCommand();
        if (c === "focus") this.h.focus();
        else if (c === "dispatch") { this.h.focus(); this.edit("dispatch"); }
        cx.notify();
      }
    });
  }

  async api(method, path, body) {
    const res = await fetch(this.cfg.url.replace(/\/$/, "") + "/api" + path, {
      method, headers: { authorization: `Bearer ${this.cfg.token}`, "content-type": "application/json" },
      body: body === undefined ? undefined : JSON.stringify(body),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(json.message ?? json.error ?? `HTTP ${res.status}`);
    return json;
  }

  // Long-poll /wait, then reload the snapshot. Backs off while the hub is unreachable.
  loop(cx) {
    cx.spawn(async (cx) => {
      let delay = 1000;
      for (;;) {
        try {
          this.state = await this.api("GET", "/state");
          this.error = null; delay = 1000;
          this.announce();
          cx.notify();
          await this.api("GET", `/wait?since=${this.state.seq}&timeout=25`);
        } catch (e) {
          this.error = `hub unreachable: ${e.message ?? e}`;
          cx.notify();
          await new Promise((r) => cx.timer.after(delay, () => r()));
          delay = Math.min(delay * 2, 30000);
        }
      }
    });
  }

  announce() {
    const needs = this.state.needsYou;
    setBadge(needs.length ? String(needs.length) : null);
    for (const n of needs) {
      const key = `${n.kind}:${n.id}`;
      if (this.seenNeeds.has(key)) continue;
      if (this.seenNeeds.size) notify({ title: `${this.name(n.from)}: ${n.kind.replace("task.", "task ")}`, body: n.text.slice(0, 200), level: n.kind === "approval" ? "warning" : "info" });
      this.seenNeeds.add(key);
    }
    if (!this.seenNeeds.size) this.seenNeeds.add("primed");
    this.item = Math.min(this.item, Math.max(needs.length - 1, 0));
    this.resident = Math.min(this.resident, Math.max(this.state.residents.length - 1, 0));
  }

  name(id) { return this.state?.residents.find((r) => r.id === id)?.name ?? this.state?.residentNames?.[id] ?? id; }
  selectedResident() { return this.state?.residents[this.resident]; }
  selectedItem() { return this.state?.needsYou[this.item]; }

  act(cx, method, path, body, done) {
    cx.spawn(async (cx) => {
      try { await this.api(method, path, body); if (done) notify({ title: done, level: "success", timeout: 2000 }); }
      catch (e) { notify({ title: "Raven's Rest", body: String(e.message ?? e), level: "error" }); }
      cx.notify();
    });
  }

  edit(mode) {
    this.mode = mode;
    const r = this.selectedResident(), n = this.selectedItem();
    this.editResident = r && { id: r.id, name: r.name };
    this.editQuestion = n?.kind === "question" ? n.id : null;
    this.input.set_value("");
    this.inputHint = mode === "dispatch" ? `task for ${r?.name ?? "?"}: first line is the title` : mode === "answer" ? `answer ${n?.id}: ${n?.text ?? ""}` : `message to ${r?.name ?? "?"}`;
    this.input.focus();
  }

  submit(cx) {
    const text = this.input.value().trim();
    const r = this.editResident;
    if (text && this.mode === "dispatch" && r) {
      const [title, ...rest] = text.split(/\n|  \| /);
      this.act(cx, "POST", "/tasks", { to: r.id, title: title.slice(0, 200), body: [text.length > 200 ? text : "", ...rest].filter(Boolean).join("\n") || undefined }, `Dispatched to ${r.name}`);
    } else if (text && this.mode === "answer" && this.editQuestion) {
      this.act(cx, "POST", `/questions/${this.editQuestion}/answer`, { answer: text }, "Answered");
    } else if (text && this.mode === "message" && r) {
      this.act(cx, "POST", `/residents/${r.id}/message`, { text }, `Sent to ${r.name}`);
    }
    this.input.set_value("");
    this.mode = null;
    this.input.blur();
    this.h.focus();
    cx.notify();
  }

  // Primary action on a needs-you item: option index for questions, approve/deny for approvals.
  // A connect request (OAuth) is approved as a new resident, or with "as" as the selected one.
  resolve(cx, n, choice) {
    if (!n) return;
    if (n.kind === "question") {
      if (n.options?.length && typeof choice === "number" && n.options[choice] !== undefined) this.act(cx, "POST", `/questions/${n.id}/answer`, { answer: n.options[choice] }, `Answered: ${n.options[choice]}`);
      else if (!n.options?.length) this.edit("answer");
    } else if (n.kind === "approval" && (choice === "approve" || choice === "deny")) {
      this.act(cx, "POST", `/approvals/${n.id}/decide`, { decision: choice }, choice === "approve" ? "Approved" : "Denied");
    } else if (n.kind === "connect" && (choice === "approve" || choice === "as")) {
      const r = this.selectedResident();
      if (choice === "as" && !r) return;
      this.act(cx, "POST", `/connections/requests/${n.id}/approve`, choice === "as" ? { resident: r.id } : {}, choice === "as" ? `Connected as ${r.name}` : "Connected");
    } else if (n.kind === "connect" && choice === "deny") {
      this.act(cx, "POST", `/connections/requests/${n.id}/deny`, undefined, "Refused");
    } else if (n.kind === "notice" && choice === "dismiss") {
      this.act(cx, "POST", `/notices/${n.id}/dismiss`);
    } else if (n.kind.startsWith("task.") && (choice === "retry" && n.kind === "task.failed" || choice === "cancel")) {
      this.act(cx, "POST", `/tasks/${n.id}/status`, { status: choice === "retry" ? "queued" : "cancelled" });
    }
  }

  onKey(e, cx) {
    if (this.mode) { if (e.keystroke === "escape") { this.mode = null; this.input.blur(); this.h.focus(); cx.notify(); } return; }
    if (!this.state) return;
    const needs = this.state.needsYou, n = this.selectedItem(), k = e.keystroke;
    const move = (d) => { this.item = Math.max(0, Math.min(needs.length - 1, this.item + d)); this.needsScroll.scroll_to_item(this.item); };
    if (k === "j" || k === "down") move(1);
    else if (k === "k" || k === "up") move(-1);
    else if (k === "h" || k === "left" || k === "[") this.resident = Math.max(0, this.resident - 1);
    else if (k === "l" || k === "right" || k === "]") this.resident = Math.min(this.state.residents.length - 1, this.resident + 1);
    else if (k === "d") this.edit("dispatch");
    else if (k === "m") this.edit("message");
    else if (k === "enter") this.resolve(cx, n, n?.kind === "approval" ? null : undefined);
    else if (k === "a" || k === "y") this.resolve(cx, n, "approve");
    else if (k === "x" || k === "n") this.resolve(cx, n, n?.kind === "notice" ? "dismiss" : "deny");
    else if (k === "r") this.resolve(cx, n, "retry");
    else if (k === "c") this.resolve(cx, n, "cancel");
    else if (k === "s") this.resolve(cx, n, "as");
    else if (/^[1-8]$/.test(k)) this.resolve(cx, n, Number(k) - 1);
    else return;
    cx.notify();
  }

  render(cx) {
    const t = theme();
    const root = v_flex().id("root").size_full().bg(t.surface).text_color(t.foreground).text_size(13)
      .track_focus(this.h).on_key_down((e, cx) => this.onKey(e, cx))
      .on_click((_e, cx) => { if (!this.mode) this.h.focus(); });
    if (!this.state) return root.p(12).child(div().text_color(this.error ? t.blocked : t.muted).child(this.error ?? "Connecting to the hub…"));
    const s = this.state;
    const btn = (id, label, color, onClick) => div().id(id).px(8).py(2).rounded(4).border(1).border_color(color).text_color(color).text_size(12)
      .hover((st) => st.bg(t.hover)).on_click((_e, cx) => { onClick(cx); cx.notify(); }).child(label);

    const header = h_flex().px(12).py(8).gap(8).items_center().justify_between().bg(t.chrome).border_b(1).border_color(t.border)
      .child(h_flex().gap(8).items_center()
        .child(div().font_semibold().text_size(15).child("Raven's Rest"))
        .child(div().text_color(t.dim).child(`${s.needsYou.length} need you · ${s.tasks.filter((x) => !["completed", "failed", "cancelled"].includes(x.status)).length} open tasks`)))
      .child(div().text_color(this.error ? t.blocked : t.done).text_size(11).child(this.error ? "● offline" : "● live"));

    const residents = h_flex().px(12).py(8).gap(6).flex_wrap().border_b(1).border_color(t.border).children(s.residents.map((r, i) => {
      const sel = i === this.resident;
      const wakeOk = r.lastWake ? (r.lastWake.ok ? t.done : t.blocked) : t.dim;
      return v_flex().id(`res-${r.id}`).px(10).py(6).rounded(6).border(1).border_color(sel ? t.accent : t.border).bg(sel ? t.selected : t.background)
        .hover((st) => st.bg(t.hover)).on_click((_e, cx) => { this.resident = i; this.h.focus(); cx.notify(); })
        .child(h_flex().gap(6).items_center()
          .child(div().font_semibold().child(r.name))
          .when(r.unacked > 0, (el) => el.child(div().px(5).rounded(8).bg(t.accent).text_color(t.accent_foreground).text_size(11).child(String(r.unacked)))))
        .child(h_flex().gap(4).text_size(11).text_color(t.dim)
          .child(div().text_color(wakeOk).child("●"))
          .child(div().child(`${r.kind} · ${r.wake.type}${r.subscribed ? " ✓" : ""}`)));
    }));

    const needs = v_flex().id("needs").flex_1().overflow_y_scrollbar().track_scroll(this.needsScroll).px(12).py(8).gap(6)
      .children(s.needsYou.length ? s.needsYou.map((n, i) => {
        const sel = i === this.item;
        const actions = h_flex().gap(6).pt(4);
        if (n.kind === "question" && n.options?.length) n.options.forEach((o, j) => actions.child(btn(`opt-${n.id}-${j}`, `${j + 1} ${o}`, t.accent, (cx) => this.resolve(cx, n, j))));
        if (n.kind === "question" && !n.options?.length) actions.child(btn(`ans-${n.id}`, "⏎ answer", t.accent, () => { this.item = i; this.edit("answer"); }));
        if (n.kind === "approval") actions.child(btn(`ok-${n.id}`, "a approve", t.done, (cx) => this.resolve(cx, n, "approve"))).child(btn(`no-${n.id}`, "x deny", t.blocked, (cx) => this.resolve(cx, n, "deny")));
        if (n.kind === "connect") actions.child(btn(`cn-${n.id}`, "a as new resident", t.done, (cx) => this.resolve(cx, n, "approve")))
          .child(btn(`cs-${n.id}`, `s as ${this.selectedResident()?.name ?? "selected"}`, t.accent, (cx) => this.resolve(cx, n, "as")))
          .child(btn(`cx-${n.id}`, "x refuse", t.blocked, (cx) => this.resolve(cx, n, "deny")));
        if (n.kind === "notice") actions.child(btn(`dis-${n.id}`, "x dismiss", t.muted, (cx) => this.resolve(cx, n, "dismiss")));
        if (n.kind === "task.failed") actions.child(btn(`re-${n.id}`, "r retry", t.accent, (cx) => this.resolve(cx, n, "retry")));
        if (n.kind.startsWith("task.")) actions.child(btn(`ca-${n.id}`, "c cancel", t.muted, (cx) => this.resolve(cx, n, "cancel")));
        return v_flex().id(`need-${n.kind}-${n.id}`).p(8).rounded(6).border(1).border_color(sel ? t.accent : t.border).bg(sel ? t.selected : t.background)
          .on_click((_e, cx) => { this.item = i; this.h.focus(); cx.notify(); })
          .child(h_flex().gap(6).items_center()
            .child(div().w(16).text_color(n.kind === "approval" || n.kind === "connect" ? t.blocked : t.accent).child(ICON[n.kind] ?? "·"))
            .child(div().font_semibold().child(this.name(n.from)))
            .child(div().text_color(t.dim).text_size(11).child(`${n.id}${n.taskId ? ` · ${n.taskId}` : ""} · ${n.at.slice(11, 16)}`)))
          .child(div().pl(22).text_color(t.foreground).child(n.text))
          .when(sel, (el) => el.child(actions.pl(22)));
      }) : [div().text_color(t.muted).child("Nothing needs you. d dispatches a task to the selected resident.")]);

    const tasks = v_flex().id("tasks").h(150).overflow_y_scrollbar().px(12).py(6).gap(2).border_t(1).border_color(t.border)
      .child(div().text_size(11).text_color(t.dim).child("TASKS"))
      .children(s.tasks.slice(0, 40).map((x) => h_flex().id(`task-${x.id}`).gap(8).text_size(12)
        .child(div().w(14).text_color(x.status === "failed" ? t.blocked : x.status === "completed" ? t.done : t.working).child(STATUS[x.status] ?? "?"))
        .child(div().w(40).text_color(t.dim).child(x.id))
        .child(div().w(90).truncate().text_color(t.muted).child(this.name(x.to)))
        .child(div().flex_1().truncate().child(x.result ? `${x.title} → ${x.result.split("\n")[0]}` : x.title))));

    const footer = v_flex().px(12).py(8).gap(4).bg(t.chrome).border_t(1).border_color(t.border)
      .when(!!this.mode, (el) => el.child(div().text_size(11).text_color(t.accent).child(this.inputHint ?? "")))
      .child(h_flex().gap(6).items_center()
        .child(Input.new(this.input).flex_1())
        .child(btn("dispatch", "Dispatch", t.accent, () => this.edit("dispatch"))))
      .child(div().text_size(11).text_color(t.dim).child("j/k item · h/l resident · d dispatch · m message · 1-8 answer · a approve · s connect as selected · x deny/dismiss · r retry · esc cancel"));

    return root.child(header).child(residents).child(needs).child(tasks).child(footer);
  }
}

// Shown by `herdr-app check`, which runs init for real without a hub.
const SAMPLE = {
  seq: 3,
  residents: [
    { id: "grok", name: "Grok", kind: "grok_bot", wake: { type: "webhook" }, unacked: 1, subscribed: false, lastWake: { ok: true } },
    { id: "dots", name: "dots", kind: "chatgpt", wake: { type: "mcp_events" }, unacked: 0, subscribed: true },
  ],
  needsYou: [
    { kind: "question", id: "Q-1", from: "grok", text: "Formal tone?", at: "2026-01-01T10:00:00Z", options: ["formal", "casual"] },
    { kind: "approval", id: "A-1", from: "dots", text: "send reply to Alice", at: "2026-01-01T10:01:00Z" },
    { kind: "connect", id: "req_1", from: "ChatGPT", text: "ChatGPT wants to connect, returning to chatgpt.com · code ABC-DEF", at: "2026-01-01T10:02:00Z" },
  ],
  tasks: [{ id: "T-1", to: "grok", title: "Draft a reply", status: "running" }],
};
