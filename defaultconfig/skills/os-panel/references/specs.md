# Spec reference — Squid Panel

All specs are JSON objects: `{"type": "<name>", ...props}`. The panel strips `type` and renders the matching component with the remaining props. Unknown types show a fallback card — but the `squid-panel-show` CLI rejects unknown types before sending (with a hint), so invalid specs never reach the panel.

Every spec should include a short `label` (3-5 words) — it appears in the panel's nav counter.

## progress
```json
{"type":"progress","title":"Build","steps":[{"name":"compile","state":"done"},{"name":"test","state":"active"},{"name":"deploy","state":"pending"}]}
```
- `title` (string), `steps` (array of `{name, state}`)
- `state`: `done` | `active` | `pending`

## status
```json
{"type":"status","rows":[{"icon":"✅","label":"Build","state":"ok"},{"icon":"⚠️","label":"Tests","state":"warn"},{"icon":"❌","label":"Deploy","state":"error"}]}
```
- `rows` (array of `{icon, label, state?}`)
- `icon`: emoji, short text, or SVG markup (sanitized)
- `state`: `ok` | `warn` | `error`

## chart
```json
{"type":"chart","label":"TTFT by model","chartType":"bar","data":[{"label":"qwen4 basalt","value":380},{"label":"qwen3.8 ninfer","value":982},{"label":"gpt-5.6-sol","value":4890}]}
```
- `data` — array of `{"label"?: string, "value": number}` objects. This is the
  industry convention (ApexCharts / Chart.js / Highcharts). `value` must be a
  finite number (floats OK; `NaN`/`Infinity`/strings rejected). `label` is
  optional per point — points without one render without a caption.
- `chartType`: `sparkline` | `bar` (default sparkline)
- Note: prop is `chartType`, not `type` (type is the discriminator).
- Do NOT send bare numbers (`[3,7,2]`) or a parallel `labels` array — labels
  live inside each point. The CLI rejects both shapes before sending.
- **Scale:** automatic — values are normalized to the min/max of your `data`
  (no zero baseline). `[950, 1000]` looks like a big difference. Prepend
  `{"label":"","value":0}` if you want a zero-based chart.

## media
```json
{"type":"media","path":"/assets/squid-os.png"}
```
- `path` (string) — image (png/jpg/jpeg/gif/webp), audio (mp3/wav/ogg), or video (mp4/webm)
- Unknown extension → fallback note

## gallery
```json
{"type":"gallery","label":"Recent outputs","items":[{"path":"/assets/a.png"},{"path":"/assets/b.mp4"},{"path":"/assets/c.mp3","label":"rain.mp3"}]}
```
- `items` (array) — each `{"path": …}` (or a bare string shorthand). Images, video (poster) and audio (play tile) are thumbnails in a responsive grid (2 columns mobile, 4 desktop, 5 wide).
- Cells show the **basename only**; no download button in the grid. Clicking a thumbnail opens a fullscreen zoom (plain player, no region drawing) showing the **full path**, with a Download button (same `.media-download` style as `media`), a grey ✕, and click-on-blurred-backdrop to close.
- `label` on an item overrides the displayed basename in the grid only; the zoom view always shows the full `path`.
- Unknown extensions render a `?` tile; invalid entries are skipped with a note.

## code
```json
{"type":"code","content":"const x = 42;","language":"typescript"}
```
- `content` (string), `language` (optional), `format`: `code` (default) | `markdown`
- Markdown is sanitized before rendering

## flow
```json
{"type":"flow","label":"Deploy flow","nodes":[{"id":"a","label":"Start","state":"done","color":"#21d3c2"},{"id":"b","label":"Work","state":"active"}],"edges":[{"from":"a","to":"b"},{"from":"b","to":"a","color":"#ff5c6c"}]}
```
- `nodes` (array of `{id, label?, state?, color?}` — `id` required, unique),
  `edges` (array of `{from, to, color?}` — `from`/`to` must be node ids)
- `state`: `pending` | `active` | `done` | `error`
- TB only: flows always render top-to-bottom. No `direction`, no edge labels — plain arrows only.
- `color` (optional, nodes and edges): hex (`#rgb`, `#rrggbb`, ...) or CSS color name — overrides the theme accent. Invalid values fall back to the default.
- Labels wrap onto up to 3 lines (word-based, max ~22 chars/line); the node box grows to fit.
- **Cycles are supported**: an edge pointing back to an earlier node (e.g. retry loops) is drawn as a bowed curve sweeping around the boxes. Just add the backward edge — no special syntax.
- A small ball animates along each edge to show flow direction (hidden under `prefers-reduced-motion`).
- Edges with unknown ids are skipped; self-edges are skipped

## question
```json
{"type":"question","label":"Pick one","question":"Which persona should we detail?","choices":[{"icon":"🏪","label":"Seller"},{"icon":"🎯","label":"Buyer"},{"icon":"👔","label":"Banker"}]}
```
- `question` (string) — the question text shown to the user
- `choices` (array of `{icon?, label, value?}` or plain strings) — `icon` is an emoji; `value` defaults to `label` and is what gets sent as the answer
- `label` (string) — nav counter label (required on every spec)
- Interactive: when the user taps a choice (or Cancel), the panel POSTs `{id, answer}` to the server's `/answer` endpoint, which delivers it to the live Squid-OS TUI via `squid-os input send --source panel`
- The server broadcasts a `question_answered` marker so every panell flips the question to its resolved state (buttons disabled, answer shown)

## svg
```json
{"type":"svg","svg":"<svg viewBox='0 0 100 100'><circle cx='50' cy='50' r='40' fill='teal'><animate attributeName='r' values='30;45;30' dur='2s' repeatCount='indefinite'/></circle></svg>"}
```
- `svg` (string) — sanitized: scripts, on* handlers, javascript:/data: URLs stripped
- Animations (<animate>, CSS) run natively

## html
```json
{"type":"html","html":"<h1>Title</h1><p>Content</p>"}
```
- `html` (string) — rendered verbatim inside a sandboxed, origin-isolated iframe
- The iframe has its own base URL, so in-page `#anchor` links and the page's own JS work
- Full documents (with <head>/<body>) are supported; snippets are wrapped automatically

## notification
```json
{"type":"notification","message":"Build finished","type":"info"}
```
- `message` (string), `type`: `info` | `success` | `error`
- Stays visible until replaced by a newer spec (no auto-dismiss; `ttl` is ignored)
- URLs (`http://`, `https://`) in the message render as clickable links — works in notification messages, status row labels, and timeline labels

## stats
```json
{"type":"stats","stats":[{"label":"Tokens","value":12450,"trend":"up"},{"label":"Errors","value":0,"trend":"flat"}]}
```
- `stats` (array of `{label, value, trend?}`)
- `value`: string or number; `trend`: `up` | `down` | `flat`

## timeline
```json
{"type":"timeline","events":[{"time":"09:00","label":"Build started","state":"done"},{"time":"09:12","label":"Tests","state":"active"}]}
```
- `events` (array of `{time, label, state?}`)
- `state`: `done` | `active` | `pending` (default) | `error`

## gauge
```json
{"type":"gauge","value":73,"max":100,"label":"CPU"}
```
- `value` (number), `max` (default 100), `label` (optional)
- Percent clamped 0-100; fill animates
