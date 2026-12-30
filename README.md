# muse-cli

**Safe hands for an AI agent on your laptop.**

[![Go](https://img.shields.io/badge/Go-1.21%2B-00ADD8?logo=go&logoColor=white)](https://go.dev)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)
[![Platform](https://img.shields.io/badge/Platform-Windows-0078D6?logo=windows&logoColor=white)](#install)
[![Agent skill](https://img.shields.io/badge/Agent%20skill-included-8A2BE2)](skills/muse-cli/SKILL.md)
[![JSON contract](https://img.shields.io/badge/Output-one%20JSON%20object-333333)](#why)

muse-cli is a small Go CLI that lets an AI agent work on your Windows
machine over SSH — read, search, write, diff, hash, check, and commit
code, and run programs like renders and builds — while refusing to touch
anything outside the folders you approve.

It runs once per invocation. No GUI, no background service, no network
listener. Every command prints exactly one JSON object on stdout:

```json
{"ok":true,"command":"version","output":{"muse-cli":"0.3.0", "...":"..."}}
{"ok":false,"command":"read","error":"path outside allowed roots: ..."}
```

That contract is the point: an agent can parse every result, and a refusal
is explicit instead of a half-executed action.

## Why

Giving an agent raw SSH means giving it your whole machine. muse-cli is
the narrow door instead:

- **Allowed roots.** Only the folders listed in `muse-cli.json` exist as
  far as muse-cli is concerned. Everything else is refused.
- **No shell.** Programs run as an argument array. There is no shell
  string to inject into.
- **Atomic writes.** Files land via temp file + rename, hash-verified, so
  a crashed transfer never leaves a half-written source file.
- **Read-only git, explicit commits.** The git passthrough refuses push
  and destructive commands. The commit command stages exactly what its
  flags name — never a blanket `git add -A` over your work in progress —
  and never pushes or amends.
- **Background sessions.** Long renders and servers run as named sessions
  that survive the SSH call, with logs you can tail and a stop that kills
  the whole process tree.

## Install

Requires Go 1.21+ to build.

```powershell
git clone https://github.com/modesuuu/muse-cli.git
cd muse-cli
go build -o muse-cli.exe .
```

Then create `muse-cli.json` beside the binary (see
`muse-cli.example.json`):

```json
{
  "roots": ["D:\\dev", "C:\\Users\\you\\projects"],
  "gitName": "your-github-name",
  "gitEmail": "you@example.com",
  "sessionsDir": ""
}
```

- `roots` — the only trees muse-cli will touch. Without a config file,
  roots is empty and every file/exec command is refused; `version` and
  `--help` still work so the tool can explain itself.
- `gitName` / `gitEmail` — optional. When set, commits land under that
  identity so they count on your GitHub profile. When empty, the repo's
  own git config decides.
- `sessionsDir` — where background session logs live. Defaults to a
  `sessions` folder beside the binary.

Config lookup order: `$MUSE_CLI_CONFIG`, `muse-cli.json` beside the
binary, then `~/.muse-cli.json`.

## Commands

```powershell
muse-cli version
muse-cli status --project <path>
muse-cli check --project <path>
muse-cli read --path <file> [--lines N]
muse-cli search --project <path> --query <text> [--ignore-case] [--limit N]
muse-cli write --path <file> [--content <base64> | --src <file> | stdin]
muse-cli deploy --project <path> --src <file> --dst <relative-path>
muse-cli hash --path <file>
muse-cli diff --project <path>
muse-cli git --project <path> <status|branch|log|diff|show|rev-parse|remote> [args...]
muse-cli commit --project <path> --message <text> [--all] [--path <rel>...] [--force-path <rel>...]
muse-cli exec --cwd <dir> [--timeout <sec>] -- <program> [args...]
muse-cli run --name <name> --cwd <dir> -- <program> [args...]
muse-cli ps
muse-cli log --name <name> [--lines N]
muse-cli stop --name <name>
muse-cli code --path <file-or-folder>
muse-cli <command> --help
```

Notes that matter:

- `exec` returns exitCode, timedOut, durationMs, and stdout/stderr capped
  at the last 256 KB each, with truncation flags. Default timeout 120 s,
  max 1800 s. `--cwd` must be inside an allowed root; a program given as
  a path must be too, while a bare name (`go`, `node`, `git`) resolves
  through PATH.
- `run` starts a detached session that survives SSH disconnects — on
  Windows that needs `CREATE_BREAKAWAY_FROM_JOB`, because the SSH
  server's job object otherwise kills session children on disconnect.
- `read` refuses files over 1 MB. `search` skips `node_modules`, `.git`,
  `dist`, `.next`, binary files, and files over 1 MB, and caps output so
  the JSON reply stays under 1 MB.
- `write` content comes from `--content` (base64), `--src` (a file
  already on the laptop, inside the roots), or stdin (raw bytes, not
  base64). Refuses content over 1 MB.
- Help prints to stdout and exits 0, so an agent can discover commands
  from the CLI itself. Unknown commands print usage to stderr, exit 2.

## Agent skill

[`skills/muse-cli/SKILL.md`](skills/muse-cli/SKILL.md) teaches an agent
the route rule (all code work through muse-cli, plain SSH only for
non-code checks), the JSON contract, and the working habits that keep the
owner's manual edits safe. Copy it into your agent's skills directory.

## Story

muse-cli exists because its author's AI assistant needed hands on a real
laptop — building a student collaboration platform, driving Blender and
video tools, compiling prototypes — without being handed the whole
machine. Every command here earned its place from a real task, including
the refusals.

## License

MIT. See [LICENSE](LICENSE).
