# muse-cli v0.1.0

A small Go CLI for Muse to drive this laptop over SSH. One JSON object on
stdout per call: `{"ok":bool,"command":string,"output":...,"error":string}`.
No GUI, no background service, no network listener — it only runs when invoked.

## Build

```powershell
cd D:\cli-muse
go build -o muse-cli.exe .
```

## Commands

```powershell
muse-cli version
muse-cli status --project "C:\Users\Raka Alfarezi\Documents\dev_learn\landingpage-underflow"
muse-cli check --project "C:\Users\Raka Alfarezi\Documents\dev_learn\landingpage-underflow"
muse-cli deploy --project <path> --src <file> --dst <relative-path-inside-project>
muse-cli read --path <file> [--lines N]
muse-cli git --project <path> <status|branch|log|diff|show|rev-parse|remote> [args...]
muse-cli code --path <file-or-folder>
muse-cli hash --path <file>
muse-cli search --project <path> --query <text> [--ignore-case] [--limit N]
muse-cli write --path <file> [--content <base64> | --src <file> | stdin]
muse-cli diff --project <path>
```

## Safety

- Only operates inside `C:\Users\Raka Alfarezi\Documents\dev_learn`,
  `D:\cli-muse`, and `D:\dev_learn_D`. Anything outside is refused.
- `git` passthrough is read-only: `push`, `reset --hard`, `clean -f`
  and other destructive commands are refused.
- `deploy` copies via a `.new` temp file + atomic rename, and verifies the
  byte size matches. It never overwrites a live file directly.
- `check` runs `npm run build` (exit code + last 40 lines). It runs
  `astro check` only if `@astrojs/check` is installed, otherwise it
  reports "skipped" instead of hanging on an install prompt.
- `read` refuses files larger than 1 MB.
- `hash` returns the SHA-256, byte size and modification time of a file,
  so Muse can skip re-reading a file whose hash has not changed.
- `search` walks the project (skipping `node_modules`, `.git`, `dist`,
  `.next`), skips binary files and files over 1 MB, and returns matching
  file + line number + line text. Default limit 100 matches, max 1000;
  output is capped so the JSON reply stays under 1 MB.
- `write` writes via a `.new` temp file + atomic rename and verifies the
  byte size (and returns the SHA-256). Content comes from `--content`
  (base64), `--src` (a file already on the laptop, inside the allowed
  folders), or stdin. Refuses content over 1 MB and paths outside the
  allowed folders.
- `diff` returns `git diff --stat` plus the full `git diff`, truncated at
  ~200 KB with a `truncated` flag.
