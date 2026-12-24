#!/usr/bin/env python3
"""
pass_log.py — deterministic access logger for the pass-vault skill.

Append-only per-session log of pass operations. Designed so that a chat
agent can only WRITE entries; reading entry contents is intentionally NOT
supported by this CLI (only safe metadata via `sessions`).

Log layout:
    <log-dir>/sessions/<session-name>.jsonl   (one JSON object per line)

Entry format:
    {"ts": "2026-09-13T14:22:05Z", "action": "show", "entry": "github/token", "note": "push deck"}

Commands:
    log       --session NAME --action {show,insert,rm,ls} --entry NAME [--note TEXT]
    sessions                                  # list session names + count + last ts (metadata only)
    summary   --session NAME                  # per-action/entry breakdown (NO notes, NO raw lines)
    clear     --session NAME | --all          # delete log file(s)

Exit codes: 0 ok, 2 bad usage, 3 missing log dir handling error.
"""

import argparse
import json
import os
import sys
from datetime import datetime, timezone

VALID_ACTIONS = ("show", "insert", "rm", "ls")


def default_log_dir() -> str:
    return os.path.expanduser("~/.config/squid-os/logs/pass-vault")


def sessions_dir(log_dir: str) -> str:
    return os.path.join(log_dir, "sessions")


def sanitize_session(name: str) -> str:
    """Keep session names filesystem-safe."""
    bad = '/\\:*?"<>|\0'
    cleaned = "".join("_" if c in bad else c for c in name).strip()
    if not cleaned or cleaned in (".", ".."):
        raise SystemExit("error: invalid session name")
    return cleaned


def ensure_dirs(log_dir: str) -> None:
    os.makedirs(log_dir, mode=0o700, exist_ok=True)
    os.makedirs(sessions_dir(log_dir), mode=0o700, exist_ok=True)


def cmd_log(args: argparse.Namespace) -> int:
    if args.action not in VALID_ACTIONS:
        print(f"error: action must be one of {', '.join(VALID_ACTIONS)}", file=sys.stderr)
        return 2
    log_dir = default_log_dir()
    ensure_dirs(log_dir)
    path = os.path.join(sessions_dir(log_dir), sanitize_session(args.session) + ".jsonl")
    record = {
        "ts": datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        "action": args.action,
        "entry": args.entry,
    }
    if args.note:
        record["note"] = args.note
    with open(path, "a", encoding="utf-8") as f:
        f.write(json.dumps(record, separators=(",", ":")) + "\n")
    os.chmod(path, 0o600)
    print(f"logged: {args.action} {args.entry} [session={args.session}]")
    return 0


def cmd_sessions(_args: argparse.Namespace) -> int:
    """Print metadata only: session name, entry-access count, last timestamp.
    Never prints entry values or notes beyond counting them."""
    log_dir = default_log_dir()
    sdir = sessions_dir(log_dir)
    if not os.path.isdir(sdir):
        print("no sessions logged yet")
        return 0
    rows = []
    for fn in sorted(os.listdir(sdir)):
        if not fn.endswith(".jsonl"):
            continue
        path = os.path.join(sdir, fn)
        count = 0
        last_ts = "-"
        with open(path, encoding="utf-8") as f:
            for line in f:
                line = line.strip()
                if not line:
                    continue
                count += 1
                try:
                    last_ts = json.loads(line).get("ts", last_ts)
                except json.JSONDecodeError:
                    pass
        rows.append((fn[:-6], count, last_ts))
    if not rows:
        print("no sessions logged yet")
        return 0
    print(f"{'SESSION':<40} {'ACCESSES':>8}  LAST ACCESS (UTC)")
    for name, count, ts in rows:
        print(f"{name:<40} {count:>8}  {ts}")
    return 0


def cmd_summary(args: argparse.Namespace) -> int:
    """Per-session breakdown: action counts + entry names + first/last ts.
    Metadata only — NEVER prints note fields or raw log lines."""
    log_dir = default_log_dir()
    path = os.path.join(sessions_dir(log_dir), sanitize_session(args.session) + ".jsonl")
    if not os.path.exists(path):
        print(f"error: no log for session '{args.session}'", file=sys.stderr)
        return 2
    by_action = {}
    action_counts = {}
    total = 0
    first_ts = last_ts = "-"
    with open(path, encoding="utf-8") as f:
        for line in f:
            line = line.strip()
            if not line:
                continue
            try:
                rec = json.loads(line)
            except json.JSONDecodeError:
                continue
            total += 1
            ts = rec.get("ts", "")
            if ts:
                if first_ts == "-":
                    first_ts = ts
                last_ts = ts
            action = rec.get("action", "?")
            entry = rec.get("entry", "?")
            action_counts[action] = action_counts.get(action, 0) + 1
            entries = by_action.setdefault(action, [])
            if entry not in entries:
                entries.append(entry)
    if total == 0:
        print(f"session '{args.session}': no logged accesses")
        return 0
    print(f"SESSION: {args.session}   ACCESSES: {total}   FIRST: {first_ts}   LAST: {last_ts}")
    print()
    print(f"{'ACTION':<8} {'COUNT':>5}  ENTRIES")
    for action in VALID_ACTIONS + ("?",):
        if action not in by_action:
            continue
        print(f"{action:<8} {action_counts[action]:>5}  {', '.join(by_action[action])}")
    return 0


def cmd_clear(args: argparse.Namespace) -> int:
    log_dir = default_log_dir()
    sdir = sessions_dir(log_dir)
    if not os.path.isdir(sdir):
        print("nothing to clear")
        return 0
    removed = []
    if args.all:
        for fn in os.listdir(sdir):
            if fn.endswith(".jsonl"):
                os.remove(os.path.join(sdir, fn))
                removed.append(fn[:-6])
    elif args.session:
        path = os.path.join(sdir, sanitize_session(args.session) + ".jsonl")
        if os.path.exists(path):
            os.remove(path)
            removed.append(args.session)
        else:
            print(f"warning: no log for session '{args.session}'", file=sys.stderr)
    else:
        print("error: clear requires --session NAME or --all", file=sys.stderr)
        return 2
    print("cleared: " + (", ".join(removed) if removed else "nothing"))
    return 0


def main() -> int:
    parser = argparse.ArgumentParser(description="pass-vault session access logger (append-only from agent side)")
    sub = parser.add_subparsers(dest="command", required=True)

    p_log = sub.add_parser("log", help="append one access record")
    p_log.add_argument("--session", required=True, help="session name")
    p_log.add_argument("--action", required=True, help=f"one of: {','.join(VALID_ACTIONS)}")
    p_log.add_argument("--entry", required=True, help="pass entry name (e.g. github/token)")
    p_log.add_argument("--note", default=None, help="short context note")
    p_log.set_defaults(func=cmd_log)

    p_sess = sub.add_parser("sessions", help="list sessions with metadata only (never reads values into chat)")
    p_sess.set_defaults(func=cmd_sessions)

    p_sum = sub.add_parser("summary", help="per-session action/entry breakdown (metadata only, no notes)")
    p_sum.add_argument("--session", required=True, help="session name")
    p_sum.set_defaults(func=cmd_summary)

    p_clear = sub.add_parser("clear", help="delete session log file(s)")
    g = p_clear.add_mutually_exclusive_group(required=True)
    g.add_argument("--session", help="session name to clear")
    g.add_argument("--all", action="store_true", help="clear all session logs")
    p_clear.set_defaults(func=cmd_clear)

    args = parser.parse_args()
    return args.func(args)


if __name__ == "__main__":
    sys.exit(main())
