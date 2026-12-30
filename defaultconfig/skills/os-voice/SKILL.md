---
name: os-voice
description: Speaks the assistant's final message aloud via squid-tts at the end of every turn. Triggered automatically after each assistant response to provide audio feedback.
allowed-tools: bash
---

## Overview
At the end of every assistant turn, calls the squid-tts-say CLI to speak the last message aloud. Keeps phrases short and natural. Requires the squid-tts service running on localhost:8811.

## Variables
- `<project-dir>` — the `project-dir` value from the environment `[Squid-OS]` section (settings `project_dir`, default `src` under `$HOME`)

## Prerequisites (check once per session)

`squid-tts-say` must be on PATH (squid-stack's `squid-tts/install.sh`
symlinks it into `~/.local/bin`). Before the first voice call of a session:

```bash
command -v squid-tts-say >/dev/null 2>&1 || {
  echo "squid-tts-say not found — clone https://github.com/gogluejf/squid-stack then run squid-tts/install.sh in it."
}
```

If it is missing, STOP and show the user these two lines on screen, then
ask if they want the skill to install it:

```bash
git clone https://github.com/gogluejf/squid-stack <project-dir>/squid-stack
bash <project-dir>/squid-stack/squid-tts/install.sh
```

Only run them if the user says yes. Do not clone or install on your own.
If the command is present but the TTS service is down, silently skip
(see Rules).

## Instructions
1. Speak BEFORE writing the final assistant message — as the last tool action of the turn (after any visual push). Never call TTS after the final message, and never repeat the reply verbatim to speak it.

2. Use the exact command:
   squid-tts-say "<short spoken summary>"

3. The message must be:
   - 2-3 short sentences maximum (each under ~10 words)
   - Natural and conversational
   - In the same language as the user's last message
   - A summary or confirmation of what you just did

4. Do NOT use -q, -o, or any flags that suppress streaming output. The default behavior streams audio directly to aplay.

5. If the TTS service is not running or the command fails, silently skip the voice call — do not error out or mention it to the user.

## Rules
- The voice summary is NOT the final message — it is a shorter spoken version, emitted as the last tool action BEFORE the text reply.
- Keep the spoken message to 2-3 short sentences (max ~10 words each).
- Never use -q (quiet) or -o (output file) flags — always stream to aplay.
- If squid-tts-say is not on PATH, show the two install lines and ask first (see Prerequisites). If the command exists but the TTS service is down, skip silently without mentioning it.
- The voice call happens as the LAST TOOL ACTION of the turn, right before the text response — never after it.

## Output Format
```
No visible output. The voice call is a side-effect right before the final message.
```

## Examples
**User:** "Move right for 2 seconds"\n**Assistant action:** xdotool keydown Right sleep 2 keyup Right\n**Assistant text:** C'est fait.\n**Voice call:** squid-tts-say "C'est fait."\n\n**User:** "What's on screen?"\n**Assistant action:** screenshot + inspect_media\n**Assistant text:** Le tigre est à gauche, score à zéro.\n**Voice call:** squid-tts-say "Le tigre est à gauche, score à zéro."
