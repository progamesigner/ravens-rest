# Raven's Rest

A Herdr mod that shows your herdr-core agents as adventurers in a guild hall, and lets you answer, direct and manage them from there. Each machine is a hall, each space is a table, and each terminal is an adventurer at it. The quest board on the right holds what needs you.

The daemon that used to live here (MCP, OAuth and waking outside assistants) moved to [Heimdall](https://github.com/progamesigner/heimdall).

## Install

```sh
cp -R mod/ravens-rest ~/.config/herdr-app/mods/
herdr-app check ~/.config/herdr-app/mods/ravens-rest
```

Open it from the command palette: **Raven's Rest**. It fills the window; Esc closes the open sheet, then the hall.

## The hall

- **Halls** are machines, this computer first. ← and → switch halls; the badge counts who needs you there. Right-click a hall for a new table (space) in a folder, started with a terminal or an installed agent.
- **Tables** are spaces, the most urgent first: two beside the hearth, two or three in front. More tables page with the button at the bottom right. Terminals in no space sit at the back room's table. A plate shows the space's checkout (↑ ahead, ↓ behind, ± changed) and "clash" when two adventurers work in one checkout. Right-click a plate to start something there, rename it or clear it.
- **Adventurers** show their state with a bubble: ! needs you, … working, z resting, ✓ done, a red mark when hurt (an error). One resting for half an hour fades. Hover one for what it is doing; click it to open its sheet; right-click it to go to it, peek, interrupt or end it.
- **Filters** at the stage's top right (Needs you, Working, Clash, Hidden) keep only the tables they touch and fade everyone else. **/** finds anyone by name, space, machine, program or task. **?** lists the keys.
- **The sheet** shows where it runs (click its id to copy it, ↖ opens its parent), its state and place in the waiting queue, its model and context, its PR, its checkout (click "changed" for the files; with shepherd-preview installed a file opens in a preview), its mead, its last words and choices (1–9 press one), and its party of sub-agents. The reply box sends to this one, its parent, its whole party, a new sub-agent from a herdr-core template, or forwards its last words to someone else. **N** opens the one waiting longest, **J** and **K** step through the rest.
- **Mead** lists every account, the one running dry first on top, with each window and who drinks from it. Click a cask to light up only its drinkers; one under a fifth also shows in the header. An adventurer stopped by an empty cask reads "Out of mead" on the board, its sheet and the away list.
- **The quest board** pins Writs (approvals), Petitions (questions, someone hurt, or out of mead) and Reports (finished work to review). Writs and travelers' petitions are answered through Heimdall.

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
| A table's checkout | `shepherd.spaces.git` | left out |
| The open adventurer's checkout and files | `git status` and `git diff --numstat` in its folder, on its machine | the table's checkout |
| Opening a changed file | the shepherd-preview mod, if installed | the list only |
| Templates for a new sub-agent | `hc templates` on its machine | the choice is left out |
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

## Licensing

The [MIT License](LICENSE) covers the code, including `tools/art.py`.

The PNG and GIF artwork in `mod/ravens-rest/art/` is available under [CC BY-SA 4.0](mod/ravens-rest/art/LICENSE). See [Attribution](mod/ravens-rest/art/ATTRIBUTION.md) for credit and reuse terms.

The fonts retain their [SIL Open Font Licenses](mod/ravens-rest/fonts/).

## Releases

Set the product version in `VERSION` (without the `v` prefix), then merge the change to `main`.
Checks test and package pull requests and pushes to `main`. After the same commit
has passed the `main` push checks, push its matching `v<version>` tag to create a
GitHub Release automatically. Deleted tags and commits without successful `main`
checks cannot release. Prerelease versions create prereleases.

Release reruns compare published assets with the rebuilt package and fail if they
differ. Draft assets can be replaced before publication. Packages are attached to
GitHub Releases; this workflow does not publish to external package registries.
