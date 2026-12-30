# squid-os

<p align="center">
  <img src="website/assets/squid-logo-plum-small.png" alt="Squid OS" width="320">
</p>

**One runtime. From your desktop to production.**

Squid OS is an observable AI runtime that operates your actual OS — not a chatbox, not a wrapper. Every inference, every tool call, every token: visible and controllable. Local-first. Same binary, same behavior, whether you're on a workstation or a server.

Built in Go. Deliberately so.

## Quick start

```bash
git clone https://github.com/gogluejf/squid-os
cd squid-os
go build -o squid-os .
./squid-os
```

On first launch it seeds `~/.config/squid-os/` with default skills, agents, and settings.

Then:

1. `/models` — pick a model (local or API)
2. Start talking

Press **Ctrl+H** anytime for help.

## Config

Everything lives in `~/.config/squid-os/`:

| Path | What |
|------|------|
| `settings.json` | App settings |
| `endpoints.json` | Model endpoints |
| `skills/` | Installed skills |
| `agents/` | Installed agents |
| `sessions/` | Saved sessions |
| `sys-prompts/` | System prompts |

## Skills

Everything is a skill. A skill is a set of instructions + scripts that teaches the agent how to do something specific.

**Philosophy:** skills are deterministic and predictable. No magic, no hidden state — just clear steps, explicit tools, and repeatable output. If it works once, it works every time.

Built-in skills ship with every install:

- **skill-builder** — create your own skills (start here) → [view source](defaultconfig/skills/skill-builder/SKILL.md)
- **browser-use** — browse websites, automate Chrome, extract data
- **chat-analytics** — interactive dashboard for session analysis
- **plan-generator** / **plan-runner** / **task-worker** — structured dev planning & execution
- **os-vision** — inspect media files
- **session-resume** — reconstruct a dead session chain + next steps

Build your own with the **skill-builder** skill. Just ask: *"build me a skill that does X"*.

## Agents

Agents are specialized sub-personalities with their own system prompt, tools, limits, and memory. They can be called from chat or by other agents.

Ships with:

- **trader** — market research, setup evaluation, risk-aware trade proposals → [view example](defaultconfig/agents/trader/agent.yaml)

An agent is defined by a single `agent.yaml`:

```yaml
name: trader
description: Researches markets, evaluates setups, and proposes risk-aware trades.
model: vllm/unsloth/Qwen3.8-27B-NVFP4
system: |
  You are a careful trading research agent.
  ...
tools:
  - read_file
  - bash
skills:
  - browser-use
limits:
  steps: 60
  time: 30m
```

Create your own in `~/.config/squid-os/agents/<name>/agent.yaml`.

## Run mode (no TUI)

Run without the interactive TUI for scripting and pipelines:

```bash
./squid-os run --prompt "your prompt here"
```

## Session config resolution

Session properties resolve by priority (leftmost wins): **CLI flag > Agent definition > Global settings > Computed default**. Saved sessions lock certain fields (working dir, system prompt, memory) — those are immutable once a session exists.

Full precedence table: [`.squid-os/plans/session-config-resolution.md`](.squid-os/plans/session-config-resolution.md)

## Multimodal attachments

Squid OS gives your operating system eyes. Attach images, screenshots, PDFs, or any media and the model sees them directly — no separate vision pipeline, no "describe this image" ceremony. You can point it at a terminal window and ask *"what do you see?"* and get back a real analysis of what's on screen. Your OS environment becomes part of the conversation.

## Why this exists

Most AI tools are optimized for convenience. Squid OS is optimized for **feedback speed** and **operational breadth**:

- keyboard-native, minimal overhead
- local-AI-first (works great with vLLM, Ollama, etc.)
- streaming telemetry visible (tok/s, TTFT, token counts)
- fail-fast cancel and retry
- operates your actual filesystem, browser, and tools — not just chat

Built in Go. Deliberately so.

## License

[MITNC-1.1](LICENSE) — MIT + No Capture, see
[the-shop/mitnc](https://github.com/the-shop/mitnc/blob/v1.1/LICENSE).

## Trademarks

See [TRADEMARKS.md](TRADEMARKS.md) — the "Squid" / "Squid OS" name and
logo are trademarks of Jean-Francois Rene. MITNC-1.1 does not grant
permission to use the name or logo for forks, commercial products, or
redistributed products without prior written permission.

