// exec.go — phase 1 of muse-cli v2: Muse's hands learn to run programs.
//
// exec: run one program to completion inside an allowed root, JSON result.
// run:  start a named background session (renders, servers), log to file.
// ps:   list sessions and whether each is still alive.
// log:  tail a session log.
// stop: kill a session's whole process tree.
//
// Safety: cwd must sit inside an allowed root. A program given as a path
// must also sit inside an allowed root; a bare name is resolved through
// PATH (go, node, git, ...). Arguments are an array, never a shell string,
// so shell metacharacters in arguments are inert.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	execDefaultTimeoutSec = 120
	execMaxTimeoutSec     = 1800
	execOutputCap         = 256 * 1024 // bytes kept per stream (tail)
	sessionsDir           = `D:\cli-muse\sessions`
)

// tailBuffer keeps only the last cap bytes written to it.
type tailBuffer struct {
	buf       bytes.Buffer
	cap       int
	truncated bool
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if t.buf.Len()+n > t.cap {
		t.truncated = true
	}
	t.buf.Write(p)
	if t.buf.Len() > t.cap {
		b := t.buf.Bytes()
		t.buf.Reset()
		t.buf.Write(b[len(b)-t.cap:])
	}
	return n, nil
}

func (t *tailBuffer) String() string { return t.buf.String() }

// splitDashDash splits args at the first "--": flags before, program after.
func splitDashDash(args []string) (flags, rest []string) {
	for i, a := range args {
		if a == "--" {
			return args[:i], args[i+1:]
		}
	}
	return args, nil
}

// resolveProgram validates a program reference. A path must live inside an
// allowed root; a bare name goes through PATH lookup.
func resolveProgram(prog string) (string, error) {
	if strings.ContainsAny(prog, `\/`) {
		abs := cleanAbs(prog)
		if !insideAllowed(abs) {
			return "", fmt.Errorf("program path outside allowed roots: %s", prog)
		}
		if _, err := os.Stat(abs); err != nil {
			return "", fmt.Errorf("program not found: %s", prog)
		}
		return abs, nil
	}
	path, err := exec.LookPath(prog)
	if err != nil {
		return "", fmt.Errorf("program not on PATH: %s", prog)
	}
	return path, nil
}

// parseRunTarget extracts and validates --cwd plus the program after "--".
func parseRunTarget(cmd string, args []string) (cwd, prog string, progArgs, flags []string) {
	flags, rest := splitDashDash(args)
	cwd, _ = flagVal(flags, "--cwd")
	if cwd == "" {
		fail(cmd, "--cwd is required")
	}
	cwd = cleanAbs(cwd)
	if !insideAllowed(cwd) {
		fail(cmd, "cwd outside allowed roots: "+cwd)
	}
	if len(rest) == 0 {
		fail(cmd, "no program given after --")
	}
	resolved, err := resolveProgram(rest[0])
	if err != nil {
		fail(cmd, err.Error())
	}
	return cwd, resolved, rest[1:], flags
}

func cmdExec(args []string) {
	cwd, prog, progArgs, flags := parseRunTarget("exec", args)
	timeoutSec := flagInt(flags, "--timeout", execDefaultTimeoutSec)
	if timeoutSec < 1 {
		timeoutSec = execDefaultTimeoutSec
	}
	if timeoutSec > execMaxTimeoutSec {
		timeoutSec = execMaxTimeoutSec
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutSec)*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, prog, progArgs...)
	cmd.Dir = cwd
	stdout := &tailBuffer{cap: execOutputCap}
	stderr := &tailBuffer{cap: execOutputCap}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	start := time.Now()
	err := cmd.Run()
	dur := time.Since(start)
	exitCode := 0
	timedOut := ctx.Err() == context.DeadlineExceeded
	if err != nil {
		if ee, isExit := err.(*exec.ExitError); isExit {
			exitCode = ee.ExitCode()
		} else if !timedOut {
			fail("exec", "could not run program: "+err.Error())
		} else {
			exitCode = -1
		}
	}
	ok("exec", map[string]interface{}{
		"program":         prog,
		"args":            progArgs,
		"cwd":             cwd,
		"exitCode":        exitCode,
		"timedOut":        timedOut,
		"durationMs":      dur.Milliseconds(),
		"stdout":          stdout.String(),
		"stderr":          stderr.String(),
		"stdoutTruncated": stdout.truncated,
		"stderrTruncated": stderr.truncated,
	})
}

type sessionMeta struct {
	Name    string   `json:"name"`
	PID     int      `json:"pid"`
	Program string   `json:"program"`
	Args    []string `json:"args"`
	Cwd     string   `json:"cwd"`
	Started string   `json:"started"`
	Stopped string   `json:"stopped,omitempty"`
	Log     string   `json:"log"`
}

func validSessionName(name string) bool {
	if name == "" || len(name) > 64 {
		return false
	}
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

func sessionPaths(name string) (metaPath, logPath string) {
	return filepath.Join(sessionsDir, name+".json"), filepath.Join(sessionsDir, name+".log")
}

func loadSession(name string) (*sessionMeta, error) {
	metaPath, _ := sessionPaths(name)
	b, err := os.ReadFile(metaPath)
	if err != nil {
		return nil, err
	}
	var m sessionMeta
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

func saveSession(m *sessionMeta) error {
	if err := os.MkdirAll(sessionsDir, 0o755); err != nil {
		return err
	}
	metaPath, _ := sessionPaths(m.Name)
	b, _ := json.MarshalIndent(m, "", "  ")
	return os.WriteFile(metaPath, b, 0o644)
}

// pidAlive asks Windows whether a PID still exists.
func pidAlive(pid int) bool {
	out, code, err := runCmd("", "tasklist", 15*time.Second, "/FI", "PID eq "+strconv.Itoa(pid), "/NH")
	if err != nil || code != 0 {
		return false
	}
	return strings.Contains(out, strconv.Itoa(pid))
}

func cmdRun(args []string) {
	flags, _ := splitDashDash(args)
	name, _ := flagVal(flags, "--name")
	if !validSessionName(name) {
		fail("run", "--name must be 1-64 chars of [A-Za-z0-9_-]")
	}
	if old, err := loadSession(name); err == nil && old.Stopped == "" && pidAlive(old.PID) {
		fail("run", fmt.Sprintf("session %q already running (pid %d); stop it first", name, old.PID))
	}
	cwd, prog, progArgs, _ := parseRunTarget("run", args)
	if err := os.MkdirAll(sessionsDir, 0o755); err != nil {
		fail("run", "cannot create sessions dir: "+err.Error())
	}
	_, logPath := sessionPaths(name)
	logFile, err := os.Create(logPath)
	if err != nil {
		fail("run", "cannot create log file: "+err.Error())
	}
	defer logFile.Close()
	cmd := exec.Command(prog, progArgs...)
	cmd.Dir = cwd
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	// Detach so the session survives this muse-cli invocation and the SSH call.
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: 0x00000008 | 0x00000200 | 0x01000000, // DETACHED_PROCESS | CREATE_NEW_PROCESS_GROUP | CREATE_BREAKAWAY_FROM_JOB
		// Breakaway matters: the SSH server's job object kills session children on disconnect.
	}
	if err := cmd.Start(); err != nil {
		fail("run", "could not start program: "+err.Error())
	}
	meta := &sessionMeta{
		Name:    name,
		PID:     cmd.Process.Pid,
		Program: prog,
		Args:    progArgs,
		Cwd:     cwd,
		Started: time.Now().Format(time.RFC3339),
		Log:     logPath,
	}
	if err := saveSession(meta); err != nil {
		fail("run", "started pid "+strconv.Itoa(meta.PID)+" but could not save session meta: "+err.Error())
	}
	ok("run", map[string]interface{}{
		"name": meta.Name, "pid": meta.PID, "program": prog, "args": progArgs,
		"cwd": cwd, "log": logPath, "started": meta.Started,
	})
}

func cmdPs() {
	entries, err := os.ReadDir(sessionsDir)
	if err != nil {
		ok("ps", map[string]interface{}{"sessions": []interface{}{}})
		return
	}
	names := []string{}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".json") {
			names = append(names, strings.TrimSuffix(e.Name(), ".json"))
		}
	}
	sort.Strings(names)
	sessions := []map[string]interface{}{}
	for _, name := range names {
		m, err := loadSession(name)
		if err != nil {
			continue
		}
		alive := m.Stopped == "" && pidAlive(m.PID)
		sessions = append(sessions, map[string]interface{}{
			"name": m.Name, "pid": m.PID, "alive": alive,
			"program": m.Program, "args": m.Args, "cwd": m.Cwd,
			"started": m.Started, "stopped": m.Stopped, "log": m.Log,
		})
	}
	ok("ps", map[string]interface{}{"sessions": sessions})
}

func cmdLog(args []string) {
	name, _ := flagVal(args, "--name")
	if !validSessionName(name) {
		fail("log", "--name must be 1-64 chars of [A-Za-z0-9_-]")
	}
	lines := flagInt(args, "--lines", 100)
	if lines < 1 {
		lines = 100
	}
	m, err := loadSession(name)
	if err != nil {
		fail("log", "unknown session: "+name)
	}
	b, err := os.ReadFile(m.Log)
	if err != nil {
		fail("log", "cannot read log: "+err.Error())
	}
	text := string(b)
	if len(text) > execOutputCap {
		text = text[len(text)-execOutputCap:]
	}
	ok("log", map[string]interface{}{
		"name": name, "alive": m.Stopped == "" && pidAlive(m.PID),
		"log": lastLines(text, lines),
	})
}

func cmdStop(args []string) {
	name, _ := flagVal(args, "--name")
	if !validSessionName(name) {
		fail("stop", "--name must be 1-64 chars of [A-Za-z0-9_-]")
	}
	m, err := loadSession(name)
	if err != nil {
		fail("stop", "unknown session: "+name)
	}
	wasAlive := m.Stopped == "" && pidAlive(m.PID)
	if wasAlive {
		// /T kills the whole tree, /F forces it.
		_, _, _ = runCmd("", "taskkill", 30*time.Second, "/PID", strconv.Itoa(m.PID), "/T", "/F")
	}
	m.Stopped = time.Now().Format(time.RFC3339)
	_ = saveSession(m)
	ok("stop", map[string]interface{}{
		"name": name, "pid": m.PID, "wasAlive": wasAlive,
		"alive": pidAlive(m.PID), "stopped": m.Stopped,
	})
}
