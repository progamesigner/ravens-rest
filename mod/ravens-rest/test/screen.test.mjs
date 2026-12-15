// Run: node --test mod/ravens-rest/test/
// Each screen is a made-up copy of a real one a past parser bug came from.
import { test } from "node:test";
import assert from "node:assert/strict";
import { parseScreen, paragraphs } from "../screen.js";

const RULE = "─".repeat(80);

// Claude Code: a form question with tabs, descriptions under options, and the two extras
// split from the rest by a rule line.
const FORM = `
● I read the repo. Before I write the plan, a few questions:

› Message from @general-purpose (ctrl+o to expand)

${RULE}
←  ☐ Role  ☐ Market  ✔ Submit  →

│ Which role is this résumé for? Each one changes what goes first.

❯ 1. One core and switchable summaries (Recommended)
     A shared core, with a summary per role
  2. Staff engineer
     Architecture and migrations first
  3. Engineering manager
  4. Type something.
${RULE}
  5. Chat about this

Enter to select · Tab/Arrow keys to navigate · Esc to cancel`;

test("a form question: options with descriptions, extras apart, tabs and its question", () => {
  const r = parseScreen(FORM, true);
  assert.equal(r.question, "Which role is this résumé for? Each one changes what goes first.");
  assert.deepEqual(r.options.map(o => [o.n, o.label]), [["1", "One core and switchable summaries"], ["2", "Staff engineer"], ["3", "Engineering manager"]]);
  assert.equal(r.options[0].recommended, true);
  assert.equal(r.options[0].about, "A shared core, with a summary per role");
  assert.equal(r.options[2].about, undefined);
  assert.deepEqual(r.extras.map(x => [x.n, x.kind]), [["4", "type"], ["5", "chat"]]);
  assert.deepEqual(r.tabs, [{ done: false, name: "Role" }, { done: false, name: "Market" }]);
  assert.deepEqual(r.message, ["● I read the repo. Before I write the plan, a few questions:"]);
});

test("a numbered list in a reply is not a choice while the agent is not waiting", () => {
  const r = parseScreen("● Done. Next steps:\n  1. Merge\n  2. Deploy\n\n› ", false);
  assert.deepEqual(r.options, []);
  assert.deepEqual(r.message, ["● Done. Next steps:", "  1. Merge", "  2. Deploy"]);
});

// Claude Code's folder trust: no numbers, a ❯ cursor, and a question wrapped over two lines.
const TRUST = `${RULE}
 Accessing workspace:

 /home/me/project

 Quick safety check: Is this a project you created or one you trust? (Like your own code, a well-known
 folder first.

 Security guide

 ❯ No, exit
   Yes, I trust this folder

 Enter to confirm · Esc to cancel`;

test("a menu without numbers is picked by moving its cursor", () => {
  const r = parseScreen(TRUST, true);
  assert.match(r.question, /^Quick safety check: .* folder first\.$/);
  assert.deepEqual(r.options, [
    { n: "1", label: "No, exit", keys: ["enter"] },
    { n: "2", label: "Yes, I trust this folder", keys: ["down", "enter"] },
  ]);
});

test("an input prompt alone is not a menu", () => {
  assert.deepEqual(parseScreen("● Hi\n\n❯ \n  ? for shortcuts", true).options, []);
});

// Codex out of quota: the notice wraps, and the same notice may repeat.
const NOTICE = "■ You’ve hit your usage limit. Upgrade to Pro, visit the usage page to purchase more credits or try again at Dec 6th, 2026 2:45\nAM.";
const LIMIT = `• Tests pass. I moved the trigger into its own provider and am waiting for the
  full run.
    ▸ Ran 2 commands

${NOTICE}


› <hc>t170 tests exited (exit 0).</hc>


${NOTICE}


› Ask Codex to do anything

  repo · main · 5h 0% left · weekly 2% left`;

test("out of quota: the notice, when it can go on, and its words before it", () => {
  const r = parseScreen(LIMIT, true);
  assert.equal(r.limit.until, "Dec 6th, 2026 2:45 AM");
  assert.match(r.limit.text, /^You’ve hit your usage limit\./);
  assert.deepEqual(paragraphs(r.message), ["Tests pass. I moved the trigger into its own provider and am waiting for the full run.", "▸ Ran 2 commands"]);
});

test("a quota notice the agent has since moved past is old", () => {
  const r = parseScreen(NOTICE + "\n\n› go on\n\n• Picked it up again.\n\n› ", false);
  assert.equal(r.limit, null);
  assert.deepEqual(r.message, ["• Picked it up again."]);
});

test("OpenCode and Copilot word running out differently", () => {
  for (const line of ["Free usage limit reached. Connect a provider to keep going.", "Workspace is out of credits",
    "You have exceeded your premium request allowance. Enable additional paid premium requests to continue using premium models.",
    "✗ Request failed (402): quota_exceeded"])
    assert.ok(parseScreen("┃  " + line, false).limit, line);
});

// OpenCode's question tool: a ┃ border, each label repeated as its description, and its own extra.
const OPENCODE = `  ┃
     → Asked 1 question
  ┃
  ┃  Questions
  ┃
  ┃  Which color do you like best?
  ┃
  ┃  1. Red
  ┃     Red
  ┃  2. Green
  ┃     Green
  ┃  3. Type your own answer
  ┃
  ┃  ↑↓ select  enter submit  esc dismiss`;

test("an OpenCode question", () => {
  const r = parseScreen(OPENCODE, true);
  assert.equal(r.question, "Which color do you like best?");
  assert.deepEqual(r.options, [{ n: "1", label: "Red" }, { n: "2", label: "Green" }]);
  assert.deepEqual(r.extras, [{ n: "3", label: "Type your own answer", kind: "type" }]);
  assert.deepEqual(r.message, []);
});

// Copilot's folder trust: numbered, inside a box.
const COPILOT = `╭${"─".repeat(60)}╮
│ Do you trust the files in this folder?                     │
│                                                            │
│ ❯ 1. Yes                                                   │
│   2. Yes, and remember this folder for future sessions     │
│   3. No (Esc)                                              │
│                                                            │
│ ↑/↓ to navigate · enter to select · esc to cancel          │
╰${"─".repeat(60)}╯`;

test("a Copilot question in a box", () => {
  const r = parseScreen(COPILOT, true);
  assert.equal(r.question, "Do you trust the files in this folder?");
  assert.deepEqual(r.options.map(o => o.label), ["Yes", "Yes, and remember this folder for future sessions", "No"]);
});

// The failure class behind the description bug: any mix of options with and without wrapped
// descriptions, under any cursor, reads back as every option in order.
test("every option survives descriptions and the cursor, whatever the mix", () => {
  let seed = 7;
  const rand = n => (seed = (seed * 1103515245 + 12345) % 2 ** 31) % n;
  for (let run = 0; run < 300; run++) {
    const n = 2 + rand(8), at = rand(n), lines = ["│ Pick one?", ""];
    for (let i = 0; i < n; i++) {
      lines.push((i === at ? "❯ " : "  ") + (i + 1) + ". Option " + i);
      for (let k = rand(3); k > 0; k--) lines.push("     about option " + i + " line " + k);
      if (rand(5) === 0) lines.push("");
    }
    const r = parseScreen(lines.join("\n") + "\n\nEnter to select", true);
    assert.deepEqual(r.options.map(o => o.label), Array.from({ length: n }, (_, i) => "Option " + i), lines.join("\n"));
    assert.equal(r.question, "Pick one?");
  }
});

test("Claude Code's spinner and tips are not its words", () => {
  const r = parseScreen("● Running the tests now.\n\n· Transmuting… (6m 52s · ↓ 30.7k tokens)\n  ⎿  Tip: Use /btw to ask a side question\n\n› ", false);
  assert.deepEqual(r.message, ["● Running the tests now."]);
});

test("wrapped lines join into paragraphs, without spaces between CJK", () => {
  assert.deepEqual(paragraphs(["● 前一段終端機紀錄只剩", "  最後一屏。", "", "Then I", "  went on.", "  - a list item"]),
    ["前一段終端機紀錄只剩最後一屏。", "Then I went on.", "- a list item"]);
});
