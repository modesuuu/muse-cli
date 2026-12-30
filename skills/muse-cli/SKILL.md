---
name: muse-cli
description: Drive a user's Windows laptop through muse-cli, a small Go CLI that gives an AI agent safe hands on the machine. Use when the agent must read, search, write, diff, hash, check, commit code, or run programs (renders, builds, servers) on the user's laptop over SSH, inside owner-approved folders only.
---

# muse-cli

muse-cli is the agent's hands on the user's laptop. It runs once per
invocation, prints exactly one JSON object on stdout, and refuses to touch
anything outside the roots the owner listed in `muse-cli.json`.

```json
{"ok":true,"command":"version","output":{...}}
{"ok":false,"command":"read","error":"path outside allowed roots: ..."}
```

Always parse the JSON. `ok:false` means the action did not happen; read
`error`, fix the cause, do not retry blindly.

## Route rule

All code work on the laptop goes through muse-cli: read, search, write,
diff, hash, check, commit, and running programs via exec/run. Plain SSH is
only for non-code work (processes, system checks). State the route you used
in your report.

Invoke over SSH, for example:

```sh
ssh <user>@<host> 'D:\cli-muse\muse-cli.exe version'
```

## Commands

- `version` — version, Go runtime, OS, config path, allowed roots.
- `status --project <path>` — project overview.
- `check --project <path>` — build/type checks for the project.
- `read --path <file> [--lines N]` — read a file (1 MB cap).
- `search --project <path> --query <text> [--ignore-case] [--limit N]`
- `write --path <file> [--content <base64> | --src <file> | stdin]` —
  atomic temp+rename write, returns SHA-256. Stdin is raw bytes.
- `deploy --project <path> --src <file> --dst <relative-path>` — copy a
  file into a project atomically, size-verified.
- `hash --path <file>` — SHA-256, size, mtime. Hash before re-reading.
- `diff --project <path>` — git diff stat + diff (truncated, flagged).
- `git --project <path> <status|branch|log|diff|show|rev-parse|remote>` —
  read-only git. Push and destructive commands are refused by design.
- `commit --project <path> --message <text> [--all] [--path <rel>...]
  [--force-path <rel>...]` — stages exactly what the flags name, commits
  under the identity from config. Never pushes, never amends.
- `exec --cwd <dir> [--timeout <sec>] -- <program> [args...]` — run one
  program to completion. Returns exitCode, timedOut, durationMs, stdout,
  stderr (256 KB tail each, truncation flagged). Default timeout 120 s,
  max 1800 s.
- `run --name <name> --cwd <dir> -- <program> [args...]` — start a named
  background session (render, server) that survives the SSH call.
- `ps` — list background sessions and whether each is alive.
- `log --name <name> [--lines N]` — tail a session log.
- `stop --name <name>` — kill a session's whole process tree.
- `code --path <file-or-folder>` — open in VS Code.
- `<command> --help` — per-command flags and limits. Read help instead of
  guessing.

## Safety model

- `--cwd`, `--path`, and `--project` must sit inside an allowed root.
- A program given as a path must sit inside an allowed root; a bare name
  (`go`, `node`, `git`) resolves through PATH.
- Arguments are an array, never a shell string. There is no shell.
- Writes are atomic (temp file + rename) and hash-verified.
- Commits stage only what explicit flags name. Never `git add -A` over
  the owner's manual work in progress.

## Working habits

- Check `git status` before editing; never silently overwrite the owner's
  manual edits.
- After a verified change set, commit immediately, staging only files you
  touched. Pushing is the owner's call.
- For long renders or servers, use `run`, then poll `ps`/`log`; fetch the
  output file and actually look at it before reporting success.
- Report which route each part used: muse-cli for code and exec, plain
  SSH only for non-code checks.
