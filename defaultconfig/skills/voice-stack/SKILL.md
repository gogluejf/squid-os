---
name: voice-stack
description: Shows the health of the local squid-stack voice services (Hex STT, OpenCode correction, sponge, tray, TTS, voice-gateway) as a neat table via the check-status CLI. Use when asked about voice stack status, whether dictation/TTS is running, or to diagnose why capture isn't working.
allowed-tools: bash read_file
---

## Overview
The check-status CLI prints one glanceable table of every squid-stack user service: state (running/stopped/failed), enabled-at-boot, uptime, and PID. ✅ = running AND enabled at boot; ⚠️ = running but NOT enabled (won't survive reboot); ⬜/❌ = stopped/failed. Exit code 0 = nothing down (⚠️ does not fail the exit code), 1 = something stopped or failed, so it also works in scripts.

WHEN THE USER ASKS FOR STATUS (voice stack / dictation / TTS / "is it up"), the reply MUST contain the full table verbatim from the script output — never summarize it away into prose bullets. Use the Output Format template below exactly.

## Variables
- `<skill-folder>` — directory containing this SKILL.md (contains scripts/check-status)

## Instructions
1. Run the status check:

```bash
# full stack (default)
<skill-folder>/scripts/check-status

# subset, with or without .service suffix
<skill-folder>/scripts/check-status hex squid-tts
```

2. Show the table to the user **verbatim** (copy the script's stdout into a fenced code block — do not paraphrase, reorder, or drop rows), then interpret briefly (max 2-3 lines):
   - Anything ⬜ stopped or ❌ failed → name it and suggest journalctl for logs: `journalctl --user -u <svc>.service -n 50`
   - Anything ⚠️ running-but-disabled at boot → note it won't survive a reboot; offer `systemctl --user enable <svc>` only if the user wants the change.

## Rules
- Read-only: check-status never starts, stops, or enables anything. If the user wants changes, run the systemctl command explicitly and re-check.
- Sponge captures audio by shelling out to the `hex` CLI against the *running* Hex process — it never touches the systemd unit. So 'hex disabled' does NOT mean capture is broken; 'hex stopped' DOES.
- Keep replies punchy: the table plus at most 2-3 lines of interpretation.

## Output Format
Status answers MUST follow this template: the verbatim script table in a code block, then at most 2-3 interpretation lines.

```
SERVICE                  STATE      ENABLED  UPTIME     PID
──────────────────────────────────────────────────────────────────
hex                      ⚠️ running disabled  1 week 1 day ago 5049
hex-enter                ✅ running enabled   1 day 8h ago     2331
opencode-serve           ✅ running enabled   1 day 8h ago     2332
squid-sponge             ✅ running enabled   1 day 8h ago     2386498
squid-tray               ✅ running enabled   1 day 8h ago     4769
squid-tts                ✅ running enabled   1 day 8h ago     2338
squid-voice-gateway      ✅ running enabled   1 day 8h ago     2339
```

All 7 running; hex is ⚠️ disabled at boot so it won't auto-start after reboot (say the word and I'll `systemctl --user enable hex`).

Icon legend: ✅ running+enabled · ⚠️ running but not enabled at boot · ⬜ stopped · ❌ failed · ❓ unknown state.

## Examples
**Input:** 'is my voice stack ok?'
**Output:** run `<skill-folder>/scripts/check-status`, paste its full table verbatim in a code block, then one line: all 7 services running; hex shows ⚠️ because it's disabled at boot so it won't auto-start after reboot.

**Input:** 'why isn't dictation working?'
**Output:** run check-status, show the table; if hex shows ⬜/❌ → that's why (sponge needs the running Hex process); follow up with `journalctl --user -u hex.service -n 50`.

## Resources

### Scripts
| File | Description |
|---|---|
| `check-status` | Prints a neat table of all squid-stack voice services (state, enabled-at-boot, uptime, PID); ✅ running+enabled, ⚠️ running-but-disabled; exit 0 if nothing is down, 1 otherwise. |
