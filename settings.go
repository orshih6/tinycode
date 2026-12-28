package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// Settings is what a settings.json file can contain. There can be two files:
//
//	~/.tinycode/settings.json   yours, for every project
//	.tinycode/settings.json     the project's; it wins over yours
type Settings struct {
	Model        string  `json:"model"`        // any OpenRouter model that supports tools
	MaxSteps     int     `json:"maxSteps"`     // how many times the loop may go round
	MaxCost      float64 `json:"maxCost"`      // stop when this chat has cost so many dollars; 0 means no limit
	ClearAt      int     `json:"clearAt"`      // remove old tool results when the context has more tokens than this
	CompactAt    int     `json:"compactAt"`    // make a summary when the context has more tokens than this
	APIKeyHelper string  `json:"apiKeyHelper"` // a command that prints the key; your file only

	// A rule is a tool name, "edit", or one exact command, "bash(go test ./...)".
	Permissions struct {
		Allow []string `json:"allow"` // run without asking; your file only
		Deny  []string `json:"deny"`  // never run; wins over everything
	} `json:"permissions"`
}

// loadSettings starts from the defaults and puts each file on top.
func loadSettings(home, project string) (Settings, error) {
	s := Settings{Model: "deepseek/deepseek-v4.1-flash-1214", MaxSteps: 50, ClearAt: 50_000, CompactAt: 100_000}
	userFile := filepath.Join(home, ".tinycode", "settings.json")
	projectFile := filepath.Join(project, ".tinycode", "settings.json")

	user, err := readSettings(userFile)
	if err != nil {
		return s, err
	}
	s.apply(user)

	if projectFile != userFile {
		p, err := readSettings(projectFile)
		if err != nil {
			return s, err
		}
		// A project you download must not be able to run commands on your computer.
		if p.APIKeyHelper != "" || len(p.Permissions.Allow) > 0 {
			return s, fmt.Errorf("%s: apiKeyHelper and allow work only in %s", projectFile, userFile)
		}
		s.apply(p)
	}
	return s, nil
}

func (s *Settings) apply(top Settings) {
	if top.Model != "" {
		s.Model = top.Model
	}
	if top.MaxSteps > 0 {
		s.MaxSteps = top.MaxSteps
	}
	if top.MaxCost > 0 {
		s.MaxCost = top.MaxCost
	}
	if top.ClearAt > 0 {
		s.ClearAt = top.ClearAt
	}
	if top.CompactAt > 0 {
		s.CompactAt = top.CompactAt
	}
	if top.APIKeyHelper != "" {
		s.APIKeyHelper = top.APIKeyHelper
	}
	s.Permissions.Allow = append(s.Permissions.Allow, top.Permissions.Allow...)
	s.Permissions.Deny = append(s.Permissions.Deny, top.Permissions.Deny...)
}

// readSettings reads one file. A missing file is fine; a spelling mistake is not.
func readSettings(path string) (Settings, error) {
	var s Settings
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&s); err != nil {
		return s, fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

// apiKey takes the key from the environment, or else from apiKeyHelper.
func (s Settings) apiKey() (string, error) {
	if key := os.Getenv("OPENROUTER_API_KEY"); key != "" {
		return key, nil
	}
	if s.APIKeyHelper == "" {
		return "", errors.New("no key: set OPENROUTER_API_KEY, or apiKeyHelper in ~/.tinycode/settings.json (https://openrouter.ai/keys)")
	}
	out, err := exec.Command("bash", "-c", s.APIKeyHelper).Output()
	key := strings.TrimSpace(string(out))
	if err != nil || key == "" {
		return "", errors.New("apiKeyHelper did not print a key")
	}
	return key, nil
}

func (s Settings) allows(tool, detail string) bool { return matches(s.Permissions.Allow, tool, detail) }
func (s Settings) denies(tool, detail string) bool { return matches(s.Permissions.Deny, tool, detail) }

// matches compares whole commands only. A rule for the start of a command would
// be unsafe: "go test; rm -rf ~" also starts with "go test".
func matches(rules []string, tool, detail string) bool {
	return slices.Contains(rules, tool) ||
		tool == "bash" && slices.Contains(rules, "bash("+detail+")")
}
