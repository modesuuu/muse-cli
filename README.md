# muse-cli

**Safe hands for an AI agent on your laptop.**

[![Go](https://img.shields.io/badge/Go-1.21%2B-00ADD8?logo=go&logoColor=white)](https://go.dev)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)
[![Platform](https://img.shields.io/badge/Platform-Windows-0078D6?logo=windows&logoColor=white)](#install)
[![Agent skill](https://img.shields.io/badge/Agent%20skill-included-8A2BE2)](skills/muse-cli/SKILL.md)
[![JSON contract](https://img.shields.io/badge/Output-one%20JSON%20object-333333)](#why)

muse-cli is a small Go CLI that lets an AI agent work on your Windows
machine over SSH. It reads, searches, writes, diffs, hashes, checks, and
commits code. It runs programs too, renders and builds included. What it
will not do is touch anything outside the folders you approve.

One invocation, one job, then it exits. No GUI, no background service, no
network listener. Every command prints exactly one JSON object on stdout:

```json
{"ok":true,"command":"version","output":{"muse-cli":"0.3.0", "...":"..."}}
{"ok":false,"command":"read","error":"path outside allowed roots: ..."}
```

An agent can parse every result, and a refusal comes back as a refusal,
not as a half-executed action it has to guess about.

muse-cli was built for Muse, Meta's personal AI agent, and it is the tool
Muse uses on the author's laptop every day.

It is not a terminal coding agent like Claude Code. You do not sit in
front of it typing prompts. The direction is reversed: your Muse lives
somewhere else, and muse-cli is the set of hands it reaches your machine
with.

For now, the only Muse that can use a given copy is its owner's own.
Reaching the laptop takes the owner's private SSH access, and muse-cli
opens no port of its own. If you run Muse too, install your own copy,
point the roots at your folders, and your Muse gets the same hands. The
bundled skill teaches it the route.

## Why

Raw SSH hands an agent your whole machine. muse-cli is the narrow door.

Only the folders in `muse-cli.json` exist as far as it is concerned;
everything else gets refused. Programs run as an argument array, never a
shell string, so there is nothing to inject into. Writes land via temp
file and rename with the hash checked after, which means a crashed
transfer cannot leave a half-written source file behind.

Git is split in two on purpose. The passthrough is read-only and refuses
push and destructive commands. Committing is its own command that stages
exactly what its flags name. No blanket `git add -A` over your work in
progress, no push, no amend.

Long renders and servers run as named background sessions that survive
the SSH call. Tail the log when you want, stop kills the whole process
tree when you are done.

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

- `roots`: the only trees muse-cli will touch. No config file means empty
  roots, and empty roots means every file and exec command is refused.
  `version` and `--help` still work so the tool can explain itself.
- `gitName` / `gitEmail`: optional. Set them and commits land under that
  identity, counting on your GitHub profile. Leave them empty and the
  repo's own git config decides.
- `sessionsDir`: where background session logs live. Defaults to a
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

A few limits worth knowing. `exec` caps stdout and stderr at the last
256 KB each and says so with truncation flags; timeout defaults to 120 s
and tops out at 1800 s. `--cwd` must sit inside an allowed root, and so
must a program given as a path. A bare name like `go` or `node` resolves
through PATH instead.

`run` needs one Windows trick to survive SSH disconnects:
`CREATE_BREAKAWAY_FROM_JOB`. Without it the SSH server's job object kills
session children the moment the connection drops. That one cost an
evening to find.

`read` refuses files over 1 MB. `search` skips `node_modules`, `.git`,
`dist`, `.next`, binaries, and anything over 1 MB, and caps its output
so the JSON reply stays under 1 MB. `write` takes `--content` (base64),
`--src` (a file already on the machine, inside the roots), or stdin as
raw bytes. Not base64. That distinction has bitten before.

Help prints to stdout and exits 0, so an agent can discover commands from
the CLI itself. Unknown commands print usage to stderr and exit 2.

## Agent skill

[`skills/muse-cli/SKILL.md`](skills/muse-cli/SKILL.md) teaches an agent
the route rule (all code work through muse-cli, plain SSH only for
non-code checks), the JSON contract, and the working habits that keep the
owner's manual edits safe. Copy it into your agent's skills directory.

## Story

This started because my AI assistant needed hands on my laptop. It was
building a student collaboration platform with me, driving Blender and
video tools, compiling prototypes at midnight. Handing it raw SSH felt
wrong, so it got a narrow door with rules instead. Every command here
earned its place from a real task. So did every refusal.

## License

MIT. See [LICENSE](LICENSE).
