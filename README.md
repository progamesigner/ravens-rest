# Raven's Rest

A Herdr mod that shows your herdr-core agents as adventurers in a guild hall. Each machine is a hall, each space is a table, and each terminal is an adventurer at it. The quest board on the right holds what needs you.

The daemon that used to live here (MCP, OAuth and waking outside assistants) moved to [Heimdall](https://github.com/progamesigner/heimdall).

## Install

```sh
cp -R mod/ravens-rest ~/.config/herdr-app/mods/
herdr-app check ~/.config/herdr-app/mods/ravens-rest
```

Open it from the command palette: **Raven's Rest**. It fills the window; Esc closes the open sheet, then the hall.

## The hall

- **Halls** are machines, this computer first. ← and → switch halls; the badge counts who needs you there.
- **Tables** are spaces, the most urgent first: two beside the hearth, two or three in front. More tables page with the button at the bottom right. Terminals in no space sit at the back room's table.
- **Adventurers** show their state with a bubble: ! needs you, … working, z resting, ✓ done, a red mark when hurt (an error). Hover one for what it is doing; click it to open its sheet.
- **The sheet** shows its last words and choices (1–9 press one), its model and context, its checkout and its mead, and a reply box (Enter sends). **N** steps through everyone who needs you.
- **The quest board** pins Writs (approvals), Petitions (questions, or someone hurt) and Reports (finished work to review). Writs and travelers' petitions are answered through Heimdall.

## Classes

An adventurer's class is the terminal's `ravens.class` label: `mage`, `ranger`, `bard` or `apprentice`.

```sh
hc label t7 ravens.class=ranger
```

Without the label the program decides: Claude Code is a Mage, Codex a Ranger, baton a Bard, and a plain terminal an Apprentice.

## Where the facts come from

Raven's Rest needs only herdr-core. Everything else comes from a chain of sources in `sources.js`. The first source with an answer wins, and a part with no answer is left out.

| Part | First | Then |
| --- | --- | --- |
| Model and context | Shepherd's `shepherd.session` label | left out |
| Mead (quota) | `shepherd.quota.accounts` from shepherd-quota | left out, except "Out of mead" read from the screen |
| While you were away | `shepherd.events` from Shepherd's sidebar | the hall's own log while it is open, and each adventurer's last change |
| Handoff letters | Shepherd's `shepherd.handoff` label | the parent that launched the adventurer |
| A table's checkout | `shepherd.spaces.git` | `git status` in the open adventurer's folder |
| The gate, Writs from travelers | Heimdall's owner API, from `~/.config/heimdall/owner.json` (`{"url", "token"}`) | left out |

## Art

`tools/art.py` draws every sprite and bakes the hall (back wall out of focus, the floor in perspective, the hearth's light, moonlight and a vignette) with Python's standard library alone:

```sh
python3 -I tools/art.py mod/ravens-rest/art
```

Herdr draws mods with GPUI, which has no blur, blend modes or 3D transforms, so the depth and light are baked into `hall.png`. Animation is GIF frames, plus Herdr's native opacity and position loops.

Text uses Atkinson Hyperlegible Next and Cinzel, both under the SIL Open Font License (in `mod/ravens-rest/fonts/`).

## Tests

```sh
node --test mod/ravens-rest/test/*.test.mjs
```
