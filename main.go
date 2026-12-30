// muse-cli v1 — a small Go CLI for Muse to drive the user's laptop over SSH.
// One JSON object on stdout per call: {"ok":bool,"command":string,"output":...,"error":string}
// No GUI, no background service, no network listener. Runs once per invocation.
// Safety: only operates inside the user's dev folders; git passthrough is
// read-only (the separate commit command stages only what its explicit
// flags name, never pushes, never amends); deploy copies via temp file +
// atomic rename.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const version = "0.3.0"

// allowedRoots are the only trees muse-cli will touch. They come from
// muse-cli.json (see config.go); empty means everything is refused.

type result struct {
	OK      bool        `json:"ok"`
	Command string      `json:"command"`
	Output  interface{} `json:"output,omitempty"`
	Error   string      `json:"error,omitempty"`
}

func emit(r result) {
	b, _ := json.Marshal(r)
	fmt.Println(string(b))
}

func fail(cmd, msg string) {
	emit(result{OK: false, Command: cmd, Error: msg})
	os.Exit(1)
}

func ok(cmd string, out interface{}) {
	emit(result{OK: true, Command: cmd, Output: out})
}

// cleanAbs returns the absolute, cleaned form of p.
func cleanAbs(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	return filepath.Clean(abs)
}

// insideAllowed reports whether p sits under one of the allowed roots.
func insideAllowed(p string) bool {
	abs := cleanAbs(p)
	for _, root := range allowedRoots {
		rel, err := filepath.Rel(cleanAbs(root), abs)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// runCmd runs name+args in dir with a timeout, returning combined output.
func runCmd(dir, name string, timeout time.Duration, args ...string) (string, int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	code := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			return buf.String(), -1, err
		}
	}
	return buf.String(), code, nil
}

// lastLines keeps only the tail of s (at most n lines).
func lastLines(s string, n int) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	if len(lines) <= n {
		return s
	}
	return strings.Join(lines[len(lines)-n:], "\n")
}

func cmdVersion() {
	ok("version", map[string]interface{}{
		"muse-cli": version,
		"go":       runtime.Version(),
		"os":       runtime.GOOS + "/" + runtime.GOARCH,
		"config":   configPath,
		"roots":    allowedRoots,
	})
}

func cmdStatus(project string) {
	if project == "" {
		fail("status", "--project is required")
	}
	if !insideAllowed(project) {
		fail("status", "project is outside the allowed dev folders")
	}
	branch, _, err := runCmd(project, "git", 30*time.Second, "branch", "--show-current")
	if err != nil {
		fail("status", "git branch failed: "+err.Error())
	}
	st, _, err := runCmd(project, "git", 30*time.Second, "status", "--porcelain")
	if err != nil {
		fail("status", "git status failed: "+err.Error())
	}
	log, _, err := runCmd(project, "git", 30*time.Second, "log", "--oneline", "-3")
	if err != nil {
		fail("status", "git log failed: "+err.Error())
	}
	ok("status", map[string]string{
		"project": project,
		"branch":  strings.TrimSpace(branch),
		"status":  strings.TrimSpace(st),
		"log":     strings.TrimSpace(log),
	})
}

func cmdCheck(project string) {
	if project == "" {
		fail("check", "--project is required")
	}
	if !insideAllowed(project) {
		fail("check", "project is outside the allowed dev folders")
	}
	buildOut, buildCode, buildErr := runCmd(project, "npm", 300*time.Second, "run", "build")
	out := map[string]interface{}{
		"project":   project,
		"buildExit": buildCode,
		"buildTail": lastLines(buildOut, 40),
	}
	if buildErr != nil {
		out["buildError"] = buildErr.Error()
	}
	// Astro check, only if the project uses Astro AND @astrojs/check is
	// installed locally. Otherwise `npx astro check` prompts interactively
	// to install it, which would hang a non-interactive SSH call — so skip.
	if _, err := os.Stat(filepath.Join(project, "package.json")); err == nil {
		if data, err := os.ReadFile(filepath.Join(project, "package.json")); err == nil && strings.Contains(string(data), `"astro"`) {
			if _, err := os.Stat(filepath.Join(project, "node_modules", "@astrojs", "check")); err == nil {
				astroOut, astroCode, astroErr := runCmd(project, "npx", 180*time.Second, "astro", "check")
				out["astroCheckExit"] = astroCode
				out["astroCheckTail"] = lastLines(astroOut, 40)
				if astroErr != nil {
					out["astroCheckError"] = astroErr.Error()
				}
			} else {
				out["astroCheck"] = "skipped: @astrojs/check is not installed in this project"
			}
		}
	}
	if buildCode != 0 {
		emit(result{OK: false, Command: "check", Output: out, Error: fmt.Sprintf("npm run build exited %d", buildCode)})
		os.Exit(1)
	}
	ok("check", out)
}

func cmdDeploy(project, src, dst string) {
	if project == "" || src == "" || dst == "" {
		fail("deploy", "--project, --src and --dst are all required")
	}
	if !insideAllowed(project) {
		fail("deploy", "project is outside the allowed dev folders")
	}
	if filepath.IsAbs(dst) || strings.Contains(dst, "..") {
		fail("deploy", "--dst must be a relative path inside the project, no ..")
	}
	if !insideAllowed(src) {
		fail("deploy", "--src is outside the allowed dev folders")
	}
	target := filepath.Join(project, dst)
	if !insideAllowed(target) {
		fail("deploy", "target escapes the project")
	}
	srcInfo, err := os.Stat(src)
	if err != nil {
		fail("deploy", "cannot stat --src: "+err.Error())
	}
	in, err := os.Open(src)
	if err != nil {
		fail("deploy", "cannot open --src: "+err.Error())
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		fail("deploy", "cannot create target dir: "+err.Error())
	}
	tmp := target + ".new"
	outFile, err := os.Create(tmp)
	if err != nil {
		fail("deploy", "cannot create temp file: "+err.Error())
	}
	if _, err := io.Copy(outFile, in); err != nil {
		outFile.Close()
		os.Remove(tmp)
		fail("deploy", "copy failed: "+err.Error())
	}
	outFile.Close()
	// Atomic rename over the target (same volume).
	if err := os.Rename(tmp, target); err != nil {
		os.Remove(tmp)
		fail("deploy", "atomic rename failed: "+err.Error())
	}
	dstInfo, err := os.Stat(target)
	if err != nil {
		fail("deploy", "cannot stat deployed file: "+err.Error())
	}
	if dstInfo.Size() != srcInfo.Size() {
		fail("deploy", fmt.Sprintf("size mismatch after deploy: src %d, dst %d", srcInfo.Size(), dstInfo.Size()))
	}
	ok("deploy", map[string]interface{}{
		"project": project,
		"src":     src,
		"dst":     dst,
		"bytes":   dstInfo.Size(),
	})
}

func cmdRead(path string, lines int) {
	if path == "" {
		fail("read", "--path is required")
	}
	if !insideAllowed(path) {
		fail("read", "path is outside the allowed dev folders")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		fail("read", "cannot read file: "+err.Error())
	}
	if len(data) > 1_000_000 {
		fail("read", "file is larger than 1 MB, refusing to dump it as JSON")
	}
	text := string(data)
	if lines > 0 {
		ls := strings.Split(text, "\n")
		if len(ls) > lines {
			text = strings.Join(ls[:lines], "\n")
		}
	}
	ok("read", map[string]interface{}{
		"path":    path,
		"bytes":   len(data),
		"content": text,
	})
}

var gitReadOnly = map[string]bool{
	"status": true, "branch": true, "log": true, "diff": true,
	"show": true, "rev-parse": true, "remote": true,
}

func cmdGit(project string, args []string) {
	if project == "" {
		fail("git", "--project is required")
	}
	if !insideAllowed(project) {
		fail("git", "project is outside the allowed dev folders")
	}
	if len(args) == 0 {
		fail("git", "a git subcommand is required (status, branch, log, diff, show, rev-parse, remote)")
	}
	sub := args[0]
	if !gitReadOnly[sub] {
		fail("git", fmt.Sprintf("refusing non-read-only git subcommand: %s (allowed: status, branch, log, diff, show, rev-parse, remote)", sub))
	}
	for _, a := range args {
		if a == "--hard" || a == "-f" || a == "--force" || strings.HasPrefix(a, "--upload-pack") {
			fail("git", "refusing destructive git flag: "+a)
		}
	}
	out, code, err := runCmd(project, "git", 60*time.Second, args...)
	if err != nil {
		emit(result{OK: false, Command: "git", Output: map[string]interface{}{"exit": code, "output": out}, Error: err.Error()})
		os.Exit(1)
	}
	ok("git", map[string]interface{}{"exit": code, "output": strings.TrimSpace(out)})
}

func cmdCode(path string) {
	if path == "" {
		fail("code", "--path is required")
	}
	if !insideAllowed(path) {
		fail("code", "path is outside the allowed dev folders")
	}
	if _, err := exec.LookPath("code"); err != nil {
		fail("code", "`code` is not on PATH — VS Code CLI is not available in this shell")
	}
	cmd := exec.Command("code", path)
	if err := cmd.Start(); err != nil {
		fail("code", "failed to launch VS Code: "+err.Error())
	}
	ok("code", map[string]string{"path": path, "launched": "true"})
}

func cmdHash(path string) {
	if path == "" {
		fail("hash", "--path is required")
	}
	if !insideAllowed(path) {
		fail("hash", "path is outside the allowed dev folders")
	}
	f, err := os.Open(path)
	if err != nil {
		fail("hash", "cannot open file: "+err.Error())
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		fail("hash", "cannot stat file: "+err.Error())
	}
	if info.IsDir() {
		fail("hash", "path is a directory, not a file")
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		fail("hash", "cannot read file: "+err.Error())
	}
	ok("hash", map[string]interface{}{
		"path":    path,
		"sha256":  hex.EncodeToString(h.Sum(nil)),
		"bytes":   info.Size(),
		"modtime": info.ModTime().Format(time.RFC3339),
	})
}

var searchSkipDirs = map[string]bool{
	"node_modules": true,
	".git":         true,
	"dist":         true,
	".next":        true,
}

type searchMatch struct {
	File string `json:"file"`
	Line int    `json:"line"`
	Text string `json:"text"`
}

func cmdSearch(project, query string, ignoreCase bool, limit int) {
	if project == "" || query == "" {
		fail("search", "--project and --query are both required")
	}
	if !insideAllowed(project) {
		fail("search", "project is outside the allowed dev folders")
	}
	if info, err := os.Stat(project); err != nil || !info.IsDir() {
		fail("search", "project is not an existing directory")
	}
	if limit <= 0 {
		limit = 100
	}
	if limit > 1000 {
		limit = 1000
	}
	needle := query
	if ignoreCase {
		needle = strings.ToLower(query)
	}
	matches := []searchMatch{}
	filesScanned := 0
	truncated := false
	// Keep the JSON reply under the 1 MB cap.
	const maxOutputBytes = 900_000
	outBytes := 0
	err := filepath.WalkDir(project, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil // unreadable entry: skip it, keep going
		}
		if d.IsDir() {
			if path != project && searchSkipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if len(matches) >= limit || outBytes >= maxOutputBytes {
			truncated = true
			return filepath.SkipAll
		}
		info, err := d.Info()
		if err != nil || info.Size() > 1_000_000 {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		// Skip binary files (NUL byte in the first 8 KB).
		head := data
		if len(head) > 8192 {
			head = head[:8192]
		}
		if bytes.IndexByte(head, 0) >= 0 {
			return nil
		}
		filesScanned++
		rel, err := filepath.Rel(project, path)
		if err != nil {
			rel = path
		}
		rel = filepath.ToSlash(rel)
		for i, line := range strings.Split(string(data), "\n") {
			hay := line
			if ignoreCase {
				hay = strings.ToLower(line)
			}
			if strings.Contains(hay, needle) {
				text := strings.TrimRight(line, "\r")
				if len(text) > 500 {
					text = text[:500]
				}
				matches = append(matches, searchMatch{File: rel, Line: i + 1, Text: text})
				outBytes += len(text) + len(rel) + 32
				if len(matches) >= limit || outBytes >= maxOutputBytes {
					truncated = true
					return filepath.SkipAll
				}
			}
		}
		return nil
	})
	if err != nil {
		fail("search", "walk failed: "+err.Error())
	}
	ok("search", map[string]interface{}{
		"project":      project,
		"query":        query,
		"ignoreCase":   ignoreCase,
		"limit":        limit,
		"filesScanned": filesScanned,
		"matches":      matches,
		"truncated":    truncated,
	})
}

// flagPresent reports whether --name (or --name=...) appears in args.
func flagPresent(args []string, name string) bool {
	for _, a := range args {
		if a == name || strings.HasPrefix(a, name+"=") {
			return true
		}
	}
	return false
}

func cmdWrite(path, contentB64, src string, contentGiven bool) {
	if path == "" {
		fail("write", "--path is required")
	}
	if !insideAllowed(path) {
		fail("write", "path is outside the allowed dev folders")
	}
	if contentGiven && src != "" {
		fail("write", "pass only one of --content or --src, not both")
	}
	var data []byte
	switch {
	case contentGiven:
		decoded, err := base64.StdEncoding.DecodeString(contentB64)
		if err != nil {
			decoded, err = base64.RawStdEncoding.DecodeString(contentB64)
			if err != nil {
				fail("write", "cannot base64-decode --content: "+err.Error())
			}
		}
		data = decoded
	case src != "":
		if !insideAllowed(src) {
			fail("write", "--src is outside the allowed dev folders")
		}
		b, err := os.ReadFile(src)
		if err != nil {
			fail("write", "cannot read --src: "+err.Error())
		}
		data = b
	default:
		// Content on stdin.
		b, err := io.ReadAll(io.LimitReader(os.Stdin, 1_000_001))
		if err != nil {
			fail("write", "cannot read stdin: "+err.Error())
		}
		if len(b) == 0 {
			fail("write", "no content: pass --content <base64>, --src <file>, or pipe content on stdin")
		}
		data = b
	}
	if len(data) > 1_000_000 {
		fail("write", "content is larger than 1 MB, refusing to write")
	}
	if info, err := os.Stat(path); err == nil && info.IsDir() {
		fail("write", "path is a directory, not a file")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		fail("write", "cannot create target dir: "+err.Error())
	}
	tmp := path + ".new"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		fail("write", "cannot write temp file: "+err.Error())
	}
	// Atomic rename over the target (same volume).
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		fail("write", "atomic rename failed: "+err.Error())
	}
	info, err := os.Stat(path)
	if err != nil {
		fail("write", "cannot stat written file: "+err.Error())
	}
	if info.Size() != int64(len(data)) {
		fail("write", fmt.Sprintf("size mismatch after write: expected %d, got %d", len(data), info.Size()))
	}
	sum := sha256.Sum256(data)
	ok("write", map[string]interface{}{
		"path":   path,
		"bytes":  info.Size(),
		"sha256": hex.EncodeToString(sum[:]),
	})
}

func cmdDiff(project string) {
	if project == "" {
		fail("diff", "--project is required")
	}
	if !insideAllowed(project) {
		fail("diff", "project is outside the allowed dev folders")
	}
	stat, statCode, statErr := runCmd(project, "git", 60*time.Second, "diff", "--stat")
	if statErr != nil {
		fail("diff", "git diff --stat failed: "+statErr.Error())
	}
	if statCode != 0 {
		fail("diff", fmt.Sprintf("git diff --stat exited %d: %s", statCode, strings.TrimSpace(stat)))
	}
	diff, diffCode, diffErr := runCmd(project, "git", 60*time.Second, "diff")
	if diffErr != nil {
		fail("diff", "git diff failed: "+diffErr.Error())
	}
	if diffCode != 0 {
		fail("diff", fmt.Sprintf("git diff exited %d: %s", diffCode, strings.TrimSpace(diff)))
	}
	const maxDiffBytes = 200_000
	truncated := false
	if len(diff) > maxDiffBytes {
		diff = diff[:maxDiffBytes]
		truncated = true
	}
	ok("diff", map[string]interface{}{
		"project":   project,
		"stat":      strings.TrimSpace(stat),
		"diff":      diff,
		"truncated": truncated,
	})
}

// Commit identity comes from muse-cli.json (gitName/gitEmail) so commits
// land under the machine owner's GitHub account. Empty means the repo's
// own git config decides.

// validRelPath reports whether p is a safe repo-relative path for staging:
// relative, no ".." escape, no leading dash (would parse as a git flag).
func validRelPath(p string) bool {
	if p == "" || filepath.IsAbs(p) || strings.HasPrefix(p, "-") {
		return false
	}
	clean := filepath.Clean(p)
	return clean != ".." && !strings.HasPrefix(clean, ".."+string(filepath.Separator))
}

// cmdCommit stages exactly what the flags name, then commits. Staging is
// never implicit: --all runs "git add -A" (tracked + untracked, ignored
// files stay out), each --path stages one repo-relative path, and each
// --force-path stages one repo-relative path with "git add -f" so a
// gitignored file can be included deliberately. No push, no amend.
func cmdCommit(args []string) {
	// Strict sequential parse: unknown flags are refused, and a flag value
	// that happens to read "--all" is never mistaken for the flag itself.
	project, message := "", ""
	all := false
	paths, forcePaths := []string{}, []string{}
	for i := 0; i < len(args); i++ {
		name, value, hasValue := args[i], "", false
		if eq := strings.Index(args[i], "="); strings.HasPrefix(args[i], "--") && eq > 2 {
			name, value, hasValue = args[i][:eq], args[i][eq+1:], true
		}
		next := func() string {
			if hasValue {
				return value
			}
			if i+1 >= len(args) {
				fail("commit", name+" requires a value")
			}
			i++
			return args[i]
		}
		switch name {
		case "--project":
			project = next()
		case "--message":
			message = next()
		case "--all":
			if hasValue {
				fail("commit", "--all takes no value")
			}
			all = true
		case "--path":
			paths = append(paths, next())
		case "--force-path":
			forcePaths = append(forcePaths, next())
		default:
			fail("commit", "unknown flag: "+args[i])
		}
	}
	if project == "" {
		fail("commit", "--project is required")
	}
	if !insideAllowed(project) {
		fail("commit", "project is outside the allowed dev folders")
	}
	if strings.TrimSpace(message) == "" {
		fail("commit", "--message is required")
	}
	if len(message) > 2000 {
		fail("commit", "--message is longer than 2000 chars")
	}
	if !all && len(paths) == 0 && len(forcePaths) == 0 {
		fail("commit", "nothing to stage: pass --all, --path <relative-path>, and/or --force-path <relative-path> (ignored files)")
	}
	for _, p := range append(append([]string{}, paths...), forcePaths...) {
		if !validRelPath(p) {
			fail("commit", "--path/--force-path must be repo-relative, no .., no leading dash: "+p)
		}
	}
	if info, err := os.Stat(project); err != nil || !info.IsDir() {
		fail("commit", "project is not an existing directory")
	}
	// Operate at the repo top level so relative paths mean the same thing
	// no matter which subfolder --project points at.
	top, topCode, topErr := runCmd(project, "git", 30*time.Second, "rev-parse", "--show-toplevel")
	if topErr != nil || topCode != 0 {
		fail("commit", "not a git repository: "+strings.TrimSpace(top))
	}
	repo := strings.TrimSpace(top)
	if !insideAllowed(repo) {
		fail("commit", "repository root is outside the allowed dev folders: "+repo)
	}
	branch, _, _ := runCmd(repo, "git", 30*time.Second, "branch", "--show-current")
	branch = strings.TrimSpace(branch)

	stage := func(args ...string) {
		out, code, err := runCmd(repo, "git", 120*time.Second, args...)
		if err != nil || code != 0 {
			fail("commit", fmt.Sprintf("git %s exited %d: %s", strings.Join(args, " "), code, strings.TrimSpace(out)))
		}
	}
	if all {
		stage("add", "-A")
	}
	for _, p := range paths {
		stage("add", "--", p)
	}
	for _, p := range forcePaths {
		stage("add", "-f", "--", p)
	}

	staged, _, _ := runCmd(repo, "git", 30*time.Second, "diff", "--cached", "--name-status")
	staged = strings.TrimSpace(staged)
	if staged == "" {
		status, _, _ := runCmd(repo, "git", 30*time.Second, "status", "--porcelain")
		emit(result{OK: false, Command: "commit", Output: map[string]interface{}{
			"project": repo, "branch": branch, "status": strings.TrimSpace(status),
		}, Error: "nothing staged, no commit created"})
		os.Exit(1)
	}

	commitArgs := []string{}
	if cfg.GitName != "" {
		commitArgs = append(commitArgs, "-c", "user.name="+cfg.GitName)
	}
	if cfg.GitEmail != "" {
		commitArgs = append(commitArgs, "-c", "user.email="+cfg.GitEmail)
	}
	commitArgs = append(commitArgs, "commit", "-m", message)
	commitOut, commitCode, commitErr := runCmd(repo, "git", 120*time.Second, commitArgs...)
	if commitErr != nil || commitCode != 0 {
		fail("commit", fmt.Sprintf("git commit exited %d: %s", commitCode, strings.TrimSpace(commitOut)))
	}
	hash, _, _ := runCmd(repo, "git", 30*time.Second, "rev-parse", "HEAD")
	short, _, _ := runCmd(repo, "git", 30*time.Second, "rev-parse", "--short", "HEAD")
	author, _, _ := runCmd(repo, "git", 30*time.Second, "log", "-1", "--format=%an <%ae>")
	files, _, _ := runCmd(repo, "git", 30*time.Second, "diff-tree", "--root", "--no-commit-id", "--name-status", "-r", "HEAD")
	status, _, _ := runCmd(repo, "git", 30*time.Second, "status", "--porcelain")
	ok("commit", map[string]interface{}{
		"project":   repo,
		"branch":    branch,
		"hash":      strings.TrimSpace(hash),
		"shortHash": strings.TrimSpace(short),
		"message":   message,
		"author":    strings.TrimSpace(author),
		"files":     strings.TrimSpace(files),
		"status":    strings.TrimSpace(status),
		"pushed":    false,
	})
}

// fullUsage is the top-level help text, shared by --help/-h/help (stdout,
// exit 0) and by the no-args / unknown-command error path (stderr, exit 2).
func fullUsage() string {
	return `muse-cli v` + version + ` — Muse's laptop CLI (JSON on stdout)
Usage:
  muse-cli version
  muse-cli status --project <path>
  muse-cli check --project <path>
  muse-cli deploy --project <path> --src <file> --dst <relative-path>
  muse-cli read --path <file> [--lines N]
  muse-cli git --project <path> <status|branch|log|diff|show|rev-parse|remote> [args...]
  muse-cli code --path <file-or-folder>
  muse-cli hash --path <file>
  muse-cli search --project <path> --query <text> [--ignore-case] [--limit N]
  muse-cli write --path <file> [--content <base64> | --src <file> | stdin]
  muse-cli diff --project <path>
  muse-cli commit --project <path> --message <text> [--all] [--path <relative-path>...] [--force-path <relative-path>...]
  muse-cli exec --cwd <dir> [--timeout <sec>] -- <program> [args...]
  muse-cli run --name <name> --cwd <dir> -- <program> [args...]
  muse-cli ps
  muse-cli log --name <name> [--lines N]
  muse-cli stop --name <name>
  muse-cli --help | -h | help [command]

Run "muse-cli <command> --help" for one command's flags and limits.
Real commands print one JSON object on stdout:
  {"ok":bool,"command":string,"output":...,"error":string}
Only operates inside the roots listed in muse-cli.json beside the
binary (see README). Paths outside are refused.`
}

// commandHelp is the per-command help for "muse-cli <command> --help".
// Keep these accurate to the implementation above; subagents read them
// instead of main.go.
var commandHelp = map[string]string{
	"version": `muse-cli version
Print the muse-cli version, Go runtime version, and OS/arch as JSON.`,
	"status": `muse-cli status --project <path>
Git snapshot of a project: current branch, "git status --porcelain",
and the last 3 commits ("git log --oneline -3"). --project is required
and must be inside the allowed dev folders.`,
	"check": `muse-cli check --project <path>
Run "npm run build" in the project (300s timeout); returns the build
exit code and the last 40 lines of output. If the project uses Astro
AND @astrojs/check is installed locally, also runs "npx astro check"
(180s timeout); otherwise astro check is reported as skipped (it would
hang on an interactive install prompt). Exits 1 if the build fails.`,
	"deploy": `muse-cli deploy --project <path> --src <file> --dst <relative-path>
Copy --src (a file already on the laptop, inside the allowed folders)
to <project>/<dst> via a ".new" temp file + atomic rename, then verify
the byte size matches. --dst must be relative, with no "..". Never
overwrites a live file directly.`,
	"read": `muse-cli read --path <file> [--lines N]
Return a file's content as JSON (path, bytes, content). Refuses files
larger than 1 MB. --lines N returns only the first N lines.`,
	"git": `muse-cli git --project <path> <status|branch|log|diff|show|rev-parse|remote> [args...]
Read-only git passthrough in the project (60s timeout). Only status,
branch, log, diff, show, rev-parse and remote are allowed — push and
every other subcommand are refused, as are --hard, -f, --force and
--upload-pack flags. Extra args are passed through to git.`,
	"code": `muse-cli code --path <file-or-folder>
Open a file or folder in VS Code ("code" must be on PATH). Launches
detached and returns immediately.`,
	"hash": `muse-cli hash --path <file>
Return a file's SHA-256, byte size and modification time (RFC 3339),
so a caller can skip re-reading a file whose hash has not changed.
Refuses directories.`,
	"search": `muse-cli search --project <path> --query <text> [--ignore-case] [--limit N]
Substring search over the project's text files. Skips node_modules,
.git, dist and .next directories, binary files (NUL byte in the first
8 KB) and files over 1 MB. --limit defaults to 100 matches, max 1000;
match line text is capped at 500 chars and total output is capped so
the JSON reply stays under 1 MB ("truncated": true when capped).
Returns file (relative, forward slashes), line number and line text.`,
	"write": `muse-cli write --path <file> [--content <base64> | --src <file> | stdin]
Write a file directly via a ".new" temp file + atomic rename, verify
the byte size, and return the SHA-256. Content sources, pick one:
  --content <base64>  base64-encoded content (mind the ~32 KB Windows
                      command-line limit; use stdin for large files)
  --src <file>        a file already on the laptop, inside the allowed
                      folders
  stdin               RAW bytes piped on stdin — NOT base64; piping
                      base64 text writes that text literally
Refuses content over 1 MB, empty stdin, directories, and paths outside
the allowed folders. Parent directories are created as needed.`,
	"diff": `muse-cli diff --project <path>
Return "git diff --stat" plus the full "git diff" of the project,
truncated at ~200 KB with a "truncated" flag.`,
	"commit": `muse-cli commit --project <path> --message <text> [--all] [--path <relative-path>...] [--force-path <relative-path>...]
Stage exactly what the flags name, then commit. Staging is never
implicit; at least one staging flag is required:
  --all                    "git add -A": tracked + untracked changes,
                           gitignored files stay out
  --path <relative-path>   stage one repo-relative path; repeatable
  --force-path <relative-path>
                           stage one repo-relative path with "git add -f",
                           for deliberately including a gitignored file;
                           repeatable
Paths must be repo-relative with no "..". The commit author/committer
comes from muse-cli.json (gitName/gitEmail) so commits count on the
owner's GitHub profile. Never pushes, never amends. If nothing ends up
staged, exits 1 with the porcelain status and creates no commit.
On success returns branch, full + short hash, author, the committed
files (name-status), and the remaining porcelain status.`,
	"exec": `muse-cli exec --cwd <dir> [--timeout <sec>] -- <program> [args...]
Run one program to completion inside an allowed root and return JSON:
exitCode, timedOut, durationMs, stdout, stderr (each capped at the last
256 KB, with stdoutTruncated/stderrTruncated flags). Default timeout
120s, max 1800s. --cwd must sit inside an allowed root. A program given
as a path must also sit inside an allowed root; a bare name (go, node,
git) resolves through PATH. Arguments are an array, never a shell string.`,
	"run": `muse-cli run --name <name> --cwd <dir> -- <program> [args...]
Start a named background session (render, server) that survives the SSH
call. Output goes to D:\\cli-muse\\sessions\\<name>.log. Returns name, pid,
program, cwd, log path. Refuses if a session with that name is still
alive. Same cwd/program rules as exec.`,
	"ps": `muse-cli ps
List background sessions started by run: name, pid, alive, program, args,
cwd, started, stopped, log path.`,
	"log": `muse-cli log --name <name> [--lines N]
Tail a background session's log (default last 100 lines) plus whether it
is still alive.`,
	"stop": `muse-cli stop --name <name>
Kill a background session's whole process tree (taskkill /T /F) and mark
it stopped. Returns wasAlive and whether the pid is gone.`,
}

// wantsHelp reports whether args ask for help: a bare --help or -h that is
// not the value of a preceding flag (so search --query --help still searches).
func wantsHelp(args []string) bool {
	valueFlags := map[string]bool{
		"--project": true, "--src": true, "--dst": true, "--path": true,
		"--lines": true, "--query": true, "--limit": true, "--content": true,
		"--message": true, "--force-path": true, "--cwd": true,
		"--name": true, "--timeout": true,
	}
	for i := 0; i < len(args); i++ {
		if valueFlags[args[i]] {
			i++ // skip this flag's value
			continue
		}
		if args[i] == "--help" || args[i] == "-h" {
			return true
		}
	}
	return false
}

// printHelp prints top-level help (cmd == "") or one command's help to
// stdout and exits 0. An unknown command name is an error: stderr, exit 2.
func printHelp(cmd string) {
	if cmd == "" {
		fmt.Println(fullUsage())
		return
	}
	if text, ok := commandHelp[cmd]; ok {
		fmt.Println(text)
		return
	}
	fmt.Fprintf(os.Stderr, "unknown command: %s\n", cmd)
	fmt.Fprintln(os.Stderr, fullUsage())
	os.Exit(2)
}

func usage() {
	fmt.Fprintln(os.Stderr, fullUsage())
	os.Exit(2)
}

// flagVal reads --name value from args, returning value and remaining args.
func flagVal(args []string, name string) (string, []string) {
	rest := []string{}
	val := ""
	for i := 0; i < len(args); i++ {
		if args[i] == name && i+1 < len(args) {
			val = args[i+1]
			i++
			continue
		}
		if strings.HasPrefix(args[i], name+"=") {
			val = strings.TrimPrefix(args[i], name+"=")
			continue
		}
		rest = append(rest, args[i])
	}
	return val, rest
}

func flagInt(args []string, name string, def int) int {
	v, _ := flagVal(args, name)
	if v == "" {
		return def
	}
	n := 0
	if _, err := fmt.Sscanf(v, "%d", &n); err != nil {
		return def
	}
	return n
}

func main() {
	loadConfig()
	if len(os.Args) < 2 {
		usage()
	}
	// Help: --help / -h / help [command], and <command> --help / -h.
	// Help goes to stdout with exit 0; it is not a JSON command.
	switch os.Args[1] {
	case "--help", "-h":
		printHelp("")
		return
	case "help":
		if len(os.Args) > 2 {
			printHelp(os.Args[2])
		} else {
			printHelp("")
		}
		return
	}
	helpArgs := os.Args[2:]
	if os.Args[1] == "exec" || os.Args[1] == "run" {
		// A --help after "--" belongs to the program being run, not to us.
		helpArgs, _ = splitDashDash(helpArgs)
	}
	if _, known := commandHelp[os.Args[1]]; known && wantsHelp(helpArgs) {
		printHelp(os.Args[1])
		return
	}
	switch os.Args[1] {
	case "version":
		cmdVersion()
	case "status":
		project, _ := flagVal(os.Args[2:], "--project")
		cmdStatus(project)
	case "check":
		project, _ := flagVal(os.Args[2:], "--project")
		cmdCheck(project)
	case "deploy":
		project, _ := flagVal(os.Args[2:], "--project")
		src, _ := flagVal(os.Args[2:], "--src")
		dst, _ := flagVal(os.Args[2:], "--dst")
		cmdDeploy(project, src, dst)
	case "read":
		path, _ := flagVal(os.Args[2:], "--path")
		lines := flagInt(os.Args[2:], "--lines", 0)
		cmdRead(path, lines)
	case "git":
		project, rest := flagVal(os.Args[2:], "--project")
		cmdGit(project, rest)
	case "code":
		path, _ := flagVal(os.Args[2:], "--path")
		cmdCode(path)
	case "hash":
		path, _ := flagVal(os.Args[2:], "--path")
		cmdHash(path)
	case "search":
		project, _ := flagVal(os.Args[2:], "--project")
		query, _ := flagVal(os.Args[2:], "--query")
		ignoreCase := flagPresent(os.Args[2:], "--ignore-case")
		limit := flagInt(os.Args[2:], "--limit", 100)
		cmdSearch(project, query, ignoreCase, limit)
	case "write":
		path, _ := flagVal(os.Args[2:], "--path")
		content, _ := flagVal(os.Args[2:], "--content")
		src, _ := flagVal(os.Args[2:], "--src")
		cmdWrite(path, content, src, flagPresent(os.Args[2:], "--content"))
	case "diff":
		project, _ := flagVal(os.Args[2:], "--project")
		cmdDiff(project)
	case "commit":
		cmdCommit(os.Args[2:])
	case "exec":
		cmdExec(os.Args[2:])
	case "run":
		cmdRun(os.Args[2:])
	case "ps":
		cmdPs()
	case "log":
		cmdLog(os.Args[2:])
	case "stop":
		cmdStop(os.Args[2:])
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n", os.Args[1])
		usage()
	}
}
