---
name: os-panel
description: "Visual feedback for agent work: push glanceable specs to the Squid Panel so the user can see what is happening and whether it is done — especially when away from the terminal (phone, voice-triggered turns). Also a presentation channel for charts, media, and short idea/result messages."
allowed-tools: bash
---

## Overview
The Visual Panel is the user's eyes while the agent works, and a channel to *show* things. The agent pushes small JSON specs via the `squid-panel-show` CLI; the panel renders them live over a WebSocket.

## Variables
- `squid-panel-show` — CLI on PATH (`~/.local/bin`), installed by squid-panel's `install.sh`
- `<project-dir>` — the `project-dir` value from the environment `[Squid-OS]` section (settings `project_dir`, default `src` under `$HOME`)

## The purpose
Two jobs:

1. **Feedback loop** — the user is NOT at the terminal. One glance must answer: *what is happening? is it done?*
2. **Presentation** — show something hard to read as text: a chart, an image, a one-line takeaway.

## MANDATORY triggers (when this skill is loaded, these are NOT optional)

- 🔄 **Turn start, first action** — ALWAYS push something on every turn, no exceptions. Even trivial chit-chat or a single-word answer gets a `notification` ("Loaded os-panel", "Answer sent", etc.) because the user is NOT at the terminal and cannot see that anything happened. For real work (multi-step task, build, research, code changes), push a `progress` spec BEFORE doing the work.
- 🔁 **Mid-turn, as needed** — push updates whenever the state changes meaningfully (a step completes, an error appears, progress advances). Push as many as you need; they stack in history.
- ✅ **Turn end, last action before the final message** — push the takeaway: a `notification` (one-line result / smoke idea) or `status` (short verdict). The user must SEE the result, not just read it in text.
  - **EXCEPTION — the push IS the takeaway:** when the turn's deliverable was a `--file` push (media, svg, html, code) or a visual spec the user asked for, that push is already the end-of-turn push. Do NOT follow it with a redundant `notification`/`status` confirming "loaded on panel" — the user sees it. Extra cards force the user to press ◀ back through history to reach the actual content. Redundant status after a media/diagram push is absurd; skip it.
- ⏳ **Waiting on the user** — push a `status` with the decision/input needed.

**No silent turns. Ever.** The terminal is invisible to the user. If you skip the push, the panel goes dark and the user has no signal that you are alive, working, or done. "Trivial" turns still get one small `notification`. Only respect explicit silence if the user asked for it in this session.

**Every turn pushes at least one spec — no exceptions.** The user is never at the terminal; a turn without a push is invisible to them. Push as many specs as the turn needs; each becomes a history entry (1/N, 2/N, …) the user can flip through.

## How to push

The `squid-panel-show` CLI must be on PATH (the squid-panel installer
symlinks it into `~/.local/bin`). Check once, before the first push of a
session:

```bash
command -v squid-panel-show >/dev/null 2>&1 || {
  echo "squid-panel-show not found — clone https://github.com/gogluejf/squid-panel then run install.sh in it."
}
```

If it is missing, STOP pushing and show the user these two lines on
screen, then ask if they want the skill to install it:

```bash
git clone https://github.com/gogluejf/squid-panel <project-dir>/squid-panel
bash <project-dir>/squid-panel/install.sh
```

Only run them if the user says yes. Do not clone or install on your own.

```bash
squid-panel-show '<json>'
```

Every spec MUST include a short `label` (3-5 words) — shown in the panel's nav counter.

```bash
# media / code / markdown — CLI builds the spec from the file
squid-panel-show --file ~/path/to/image.png
squid-panel-show --file ~/path/to/notes.md --format markdown

# clear the panel between tasks
squid-panel-show --flush
```

The CLI validates the spec type and rejects invalid ones with a hint. Port 9377 (override `SQUID_VISUAL_PORT`/`--port`). The panel is a systemd service (squid-visual); if it is down, report once and move on — do not restart services.

## Spec types (pick the smallest that fits)

Full props in `references/specs.md`. The common ones:

- **progress** — multi-step work in flight: `title` + `steps[{name, state: done|active|pending}]`
- **status** — a verdict: `rows[{icon, label, state?: ok|warn|error}]` (✅ ⚠️ ❌ icons)
- **notification** — a takeaway: `message` + `label` + `type?: info|success|error` (stays visible until replaced)
- **gauge** — one number vs max: `value` + `max?` + `label?`
- **chart** — trend/comparison: `data` = array of `{label?, value}` objects (industry convention — NOT bare numbers, NOT a parallel `labels` array) + `chartType: sparkline|bar`. See example below.
- **timeline** — ordered events: `events[{time, label, state?}]`
- **stats** — key figures: `stats[{label, value, trend?}]`
- **flow** — diagram: `nodes[{id,label,state,color?}]` + `edges[{from,to,color?}]` — TB only, plain arrows (no edge labels, no `direction`). See example below.
- **question** — interactive question: `question` + `choices[{icon?,label,value?}]` — user taps an answer, it arrives in the chat via `squid-os input send`
- **media** / **code** / **svg** / **html** — auto via `--file` (by extension: images→media, .svg→svg, .html→html, text→code)
- **gallery** — a collection of media: `{"type":"gallery","label":"…","items":[{"path":…}]}`, responsive thumbnail grid (2 cols mobile, 4–5 desktop, basename labels only); click a thumbnail for a fullscreen zoom (plain player, no region drawing) with the only download button in the view. See `references/specs.md`.
- **svg** / **html** — custom visuals (sanitized / sandboxed iframe)

## Visually clear (keep it glanceable)

- **One idea per spec.** progress = steps; notification = the result. Don't mix.
- **Short strings.** Labels 3-5 words; rows one line.
- **State + icons carry meaning.** done/active/pending, ok/warn/error; ✅ ⚠️ ❌ ⏳.
- **Newest wins.** Each push jumps the user to it; old screens stay in history (◀ ▶).
- **Flush between tasks** so the next one starts clean.

## Rules
- Always push via the `squid-panel-show` CLI — never write to the WebSocket or panel DOM.
- Every spec MUST include a `label` (3-5 words).
- Honor the MANDATORY triggers above whenever the skill is loaded and the turn has real work.
- Keep specs small; one focused visual per push.
- Custom SVG/HTML is sanitized — do not bypass sanitization.
- If the CLI is not on PATH, show the two install lines and ask first (see How to push) — do not clone/install yourself. If the server is down, report once and move on; do not restart services.

## Output Format
```
Do NOT narrate the push. The user sees the panel — no "Shown on panell" line,
no confirmation. If the CLI fails, report the error once and move on.
```

## Examples

Input: a long build task starts (turn start)
Output: bash: `squid-panel-show '{"type":"progress","label":"Build running","title":"Build","steps":[{"name":"compile","state":"active"},{"name":"test","state":"pending"},{"name":"deploy","state":"pending"}]}'`

Input: mid-turn, tests finish
Output: bash: `squid-panel-show '{"type":"progress","label":"Build running","title":"Build","steps":[{"name":"compile","state":"done"},{"name":"test","state":"done"},{"name":"deploy","state":"active"}]}'`

Input: the build finishes (turn end)
Output: bash: `squid-panel-show '{"type":"notification","label":"Build done","message":"Build passed — 3 files changed"}'`

Input: a step fails, user must decide
Output: bash: `squid-panel-show '{"type":"status","label":"Needs your call","rows":[{"icon":"❌","label":"Tests failed: auth spec","state":"error"},{"icon":"⏳","label":"Waiting: fix or skip?","state":"warn"}]}'`

Input: user asks to see an image
Output: bash: `squid-panel-show --file ~/Downloads/ski-cat.png`

Input: show a flow / process diagram
Output: bash: `squid-panel-show '{"type":"flow","label":"Deploy flow","nodes":[{"id":"build","label":"Build","state":"done"},{"id":"test","label":"Test","state":"active"},{"id":"deploy","label":"Deploy","state":"pending"}],"edges":[{"from":"build","to":"test"},{"from":"test","to":"deploy"}]}'`
Flow rules: nodes need unique string `id`s; `edges` reference node ids by `from`/`to`. TB only — never pass `direction` or edge `label`. Plain arrows only.

Input: show a comparison chart (bar or sparkline)
Output: bash: `squid-panel-show '{"type":"chart","label":"TTFT by model","chartType":"bar","data":[{"label":"qwen4 basalt","value":380},{"label":"qwen3.8 ninfer","value":982},{"label":"gpt-5.6-sol","value":4890}]}'`
Chart rules: `data` is ALWAYS an array of `{"label": ..., "value": ...}` objects (the industry convention — ApexCharts/Chart.js/Highcharts). `value` must be a finite number (floats OK). `label` is optional per point. Do NOT send bare numbers `[380, 982]` and do NOT send a separate `labels` array — the CLI rejects both. Scale is automatic min→max of your data (no zero baseline).

## Resources

### References
| File | Description |
|---|---|
| `specs.md` | Full prop reference for all panel spec types |