// config.go — per-machine configuration for muse-cli.
//
// muse-cli.json lives beside the binary (or at $MUSE_CLI_CONFIG, or
// ~/.muse-cli.json):
//
//	{
//	  "roots": ["D:\\dev", "C:\\Users\\you\\projects"],
//	  "gitName": "your-github-name",
//	  "gitEmail": "you@example.com",
//	  "sessionsDir": "D:\\cli-muse\\sessions"
//	}
//
// roots are the only trees muse-cli will touch. Without a config file,
// roots is empty and every file/exec command is refused; version and help
// still work so the tool can explain itself. gitName/gitEmail are optional:
// when set, commits land under that identity; when empty, the repo's own
// git config decides. sessionsDir defaults to a sessions folder beside
// the binary.
package main

import (
	"encoding/json"
	"os"
	"path/filepath"
)

type config struct {
	Roots       []string `json:"roots"`
	GitName     string   `json:"gitName"`
	GitEmail    string   `json:"gitEmail"`
	SessionsDir string   `json:"sessionsDir"`
}

var cfg config
var allowedRoots []string
var sessionsDir string
var configPath string

func exeDir() string {
	exe, err := os.Executable()
	if err != nil {
		return "."
	}
	return filepath.Dir(exe)
}

func loadConfig() {
	candidates := []string{}
	if p := os.Getenv("MUSE_CLI_CONFIG"); p != "" {
		candidates = append(candidates, p)
	}
	candidates = append(candidates, filepath.Join(exeDir(), "muse-cli.json"))
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates, filepath.Join(home, ".muse-cli.json"))
	}
	for _, p := range candidates {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if err := json.Unmarshal(b, &cfg); err == nil {
			configPath = p
			break
		}
	}
	allowedRoots = cfg.Roots
	sessionsDir = cfg.SessionsDir
	if sessionsDir == "" {
		sessionsDir = filepath.Join(exeDir(), "sessions")
	}
}
