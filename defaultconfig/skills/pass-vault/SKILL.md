---
name: pass-vault
description: "Manages the local 'pass' encrypted password store via the passv wrapper: bootstraps pass/GPG if missing, stores and retrieves secrets on demand, enforces never-writing-credentials-to-disk (env vars/stdin only), and auto-logs every access to a write-only per-session log for later external cleanup."
allowed-tools: bash read_file edit_file
---

## Overview
Wraps the 'pass' password store with safe agent workflows. ALL store access goes through the `passv` wrapper, which behaves exactly like `pass` (same args, stdout, exit code) and **automatically appends one access record to the session log after every call**. Because logging is done by the wrapper under the hood, the agent never has to remember to log — it simply cannot be skipped. The log is append-only during sessions and meant for manual audit/cleanup outside of chat.

## Variables
- `<skill-folder>` — directory containing this SKILL.md (contains scripts/passv and scripts/pass_log.py)
- `<passv>` — always `<skill-folder>/scripts/passv` (the ONLY way to touch the store)
- `<log-dir>` — always ~/.config/squid-os/logs/pass-vault (session access logs; created automatically)
- `<session>` — the current Squid-OS session name for this chat. Pass it to the wrapper as the env var `PASSV_SESSION`. If unknown, the wrapper falls back to `manual-YYYYMMDD-HHMM`.

## The Golden Rule
**NEVER invoke the `pass` binary directly. ALWAYS invoke `<passv>`.**
`passv` is a drop-in for `pass`: identical subcommands, flags, output, and exit code. Its only added behavior is that it calls `pass_log.py` itself after running real pass. This is what makes logging deterministic and un-skippable.

```bash
# correct
PASSV_SESSION="<session>" <passv> show github/token
# WRONG — bypasses logging, do not do this
pass show github/token
```

Set `PASSV_SESSION` inline on each call (it is scoped to that command, so it never lingers). Every example below uses this form.

## Bootstrap (check once per session, before first use)

1. Run: `which pass gpg`
   - If `pass` is missing: ask the user to run `sudo apt install pass` (or their distro equivalent), then re-check.
2. Run: `gpg --list-secret-keys`
   - If no secret key exists: ask the user to run `gpg --full-generate-key` themselves (interactive; they choose the passphrase — recommend NO passphrase for agent-friendly use, and explain the trade-off). When done, ask them for the new key fingerprint (40 hex chars, shown under the `pub` line).
3. Run: `cat ~/.password-store/.gpg-id 2>/dev/null`
   - If empty/missing: run `pass init <fingerprint>` with the fingerprint the user provided. (`init` is the one bootstrap step that may use raw `pass`, since the store isn't in active use yet; it performs no secret read/write.)
4. Verify with a harmless call: `PASSV_SESSION="<session>" <passv> ls`. If it fails with a GPG error, the agent/keyring is not ready — stop and ask the user to run `pass ls` in their own terminal once.

## Storing a secret

1. Prefer piping content directly (never write the secret to a temp file):
   ```bash
   printf '%s\n' "<secret>" | PASSV_SESSION="<session>" <passv> insert -m -f <category>/<name>
   ```
   For restoring from an existing file the user pointed at: `PASSV_SESSION="<session>" <passv> insert -m -f <category>/<name> < <file>`
2. Verify by reading back ONLY if the secret is non-sensitive or the user asked; otherwise verify with a length/hash comparison that does not print the value.
3. Logging is automatic — the wrapper already recorded the `insert`. Do NOT add a separate log call.

## Retrieving a secret

1. NEVER write a retrieved secret to any file. Use it only as:
   - an environment variable for a single command: `TOKEN="$(PASSV_SESSION="<session>" <passv> show <entry>)" <command>`
   - stdin of a command: `PASSV_SESSION="<session>" <passv> show <entry> | <command>`
   - inline in a curl/API header for one-shot calls.
2. Exception — explicit restore: if the user explicitly asks to restore a credential to a path a tool expects (e.g. a config file), confirm the exact target path with the user first, perform it via `<passv> show <entry> > <path>` then chmod 600 the result. The wrapper logs it as a `show`; add context only if you also want a note (optional).
3. Logging is automatic — the wrapper already recorded the `show`. Do NOT add a separate log call.

## Logging (automatic via the wrapper)

You do NOT call `pass_log.py log` yourself for store operations. `<passv>` invokes it internally after every `show`/`insert`/`rm`/`ls`, deriving the action and entry name from the arguments. A failed pass command is still logged, tagged `failed:exit-N`.

The only time you touch `pass_log.py` directly is for the metadata/cleanup commands below (reading status, clearing) — never to append operation records.

## Reading logs (metadata only)

The agent MAY run these two metadata-only commands when the user asks about logging status:

```bash
# All sessions: names, access counts, last timestamp
python3 <skill-folder>/scripts/pass_log.py sessions

# One session: per-action counts + entry NAMES + first/last timestamp (never prints notes or raw lines)
python3 <skill-folder>/scripts/pass_log.py summary --session <name>
```

Anything beyond that — raw `.jsonl` lines, note fields — is for the user's own terminal only.

## Session log cleanup (external use only)

The session logs exist so the user can later audit and clean up which chat sessions touched which secrets. This is done BY THE USER in a terminal, never by the agent:

```bash
# List sessions that accessed pass (names, counts, last timestamp — no secret data)
python3 <skill-folder>/scripts/pass_log.py sessions

# Remove one session's log, or all logs
python3 <skill-folder>/scripts/pass_log.py clear --session <name>
python3 <skill-folder>/scripts/pass_log.py clear --all
```

If the user asks for details beyond what `sessions`/`summary` print (raw lines, notes), decline: explain that raw log inspection is intentionally kept out of chat context, and give them the exact command to run themselves (`cat <log-dir>/sessions/<name>.jsonl`). Running `clear` on the user's explicit request is allowed (it destroys metadata only, never secrets).

## Credential Hygiene (piping without exposure)

The goal: the secret value never appears as a standalone variable in shell history, chat output, or process lists visible to other users.

**Preferred patterns (best → acceptable):**

```bash
# 1. Inline env assignment — token scoped to ONE command, never lingers in $SHELL
TOKEN="$(PASSV_SESSION="<session>" <passv> show github/token)" curl -s -H "Authorization: token $TOKEN" https://api.github.com/user

# 2. Pipe directly into the consuming command (no variable at all)
PASSV_SESSION="<session>" <passv> show github/token | xargs -I{} curl -s -H "Authorization: token {}" https://api.github.com/user

# 3. Process substitution for multi-line configs
curl -s -H "Authorization: bearer $(PASSV_SESSION="<session>" <passv> show github/token)" https://api.example.com
```

**Anti-patterns (NEVER do these):**

```bash
# BAD — calling raw pass bypasses the audit log
pass show github/token

# BAD — token persists in the shell environment for the rest of the session
export TOKEN="$(PASSV_SESSION="<session>" <passv> show github/token)"
curl -s -H "Authorization: token $TOKEN" ...   # $TOKEN still set afterwards

# BAD — secret written to a temp file (even briefly)
PASSV_SESSION="<session>" <passv> show github/token > /tmp/tok.txt
curl -s -H "Authorization: token $(cat /tmp/tok.txt)" ...
rm /tmp/tok.txt

# BAD — secret echoed/printed for "debugging"
echo "token is: $(PASSV_SESSION="<session>" <passv> show github/token)"
```

**Rules:**
- Always scope the credential to a single command via inline `VAR="$(...)" cmd` or a pipe.
- If you need the token across multiple commands, re-fetch it each time (`TOKEN="$(PASSV_SESSION="<session>" <passv> show ...)" cmd1 && TOKEN="$(PASSV_SESSION="<session>" <passv> show ...)" cmd2`).
- Never `export` a secret, never assign it to a bare variable without an immediate command on the same line.
- If a command fails and you suspect the token, check length/prefix only: `PASSV_SESSION="<session>" <passv> show github/token | wc -c` or `cut -c1-4`. Do NOT print the full value.

## Rules
1. NEVER invoke the `pass` binary directly for store reads/writes — ALWAYS use `<passv>`. This is how every access gets logged. (Only exception: `pass init` during bootstrap.)
2. NEVER store, write, or cache credentials/secrets to any file on disk — no temp files, no config files, no logs. Secrets flow only via environment variables or stdin for the duration of a single command, except an explicit user-confirmed restore.
3. NEVER load, read, grep, or cat raw session log lines (.jsonl files under <log-dir>) or their note fields into the conversation. The agent may only use the CLI's metadata commands (`sessions`, `summary`). If asked for raw entries or notes, point the user to `cat <log-dir>/sessions/<name>.jsonl` in their own terminal.
4. Do NOT manually append operation log records — the wrapper does it. Only use `pass_log.py` for `sessions`/`summary`/`clear`.
5. Never create GPG keys or type passphrases for the user — key generation is always user-performed; the agent only runs `pass init` with the fingerprint the user provides.
6. Log file permissions: the logger creates <log-dir> with 700 and log files with 600. Do not loosen these.

## Output Format
```
## Pass Vault Operation
- Bootstrap: ok | issues found (list)
- Action: <store|retrieve|restore|log-cleanup>
- Entry: <category/name>
- Verified: <yes — by length/hash, value never printed>
- Logged: automatic via passv (session=<name>)
```

## Examples
**Store a token the user pasted (logging automatic):**
printf '%s\n' "ghp_xxx" | PASSV_SESSION="2026-09-13_14-00-mychat" <passv> insert -m -f github/token

**Use a secret without touching disk (logging automatic):**
TOKEN="$(PASSV_SESSION="2026-09-13_14-00-mychat" <passv> show github/token)" curl -s -H "Authorization: token $TOKEN" https://api.github.com/user

**User asks what a past session touched:**
Use the metadata-only commands (allowed):
python3 <skill-folder>/scripts/pass_log.py sessions
python3 <skill-folder>/scripts/pass_log.py summary --session <name>
If they want raw lines or notes, decline and give them: cat <log-dir>/sessions/<name>.jsonl
To prune: python3 <skill-folder>/scripts/pass_log.py clear --session <name>

## Resources

### Scripts


| File | Description |
|---|---|
| `passv` | Drop-in wrapper around `pass`; identical CLI, auto-logs every access to pass_log.py. The only sanctioned way to touch the store. |
| `pass_log.py` | Append-only session access logger. Called by passv automatically; the agent uses it only for `sessions`/`summary`/`clear`. |