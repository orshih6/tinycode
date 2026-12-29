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

// Settings is what a settings.json file can contain. There can be three files. Later ones win:
//
//	~/.tinycode/settings.json       yours, for every project
//	.tinycode/settings.json         the project's, shared in git
//	.tinycode/settings.local.json   yours, for this project only; keep it out of git
//
// tinycode asks you before it uses a project file that can run something, see trust.go.
type Settings struct {
	Model        string  `json:"model"`        // any OpenRouter model that supports tools
	MaxSteps     int     `json:"maxSteps"`     // how many times the loop may go round
	MaxCost      float64 `json:"maxCost"`      // stop when this chat has cost so many dollars; 0 means no limit
	ClearAt      int     `json:"clearAt"`      // remove old tool results when the context has more tokens than this
	CompactAt    int     `json:"compactAt"`    // make a summary when the context has more tokens than this
	APIKeyHelper string  `json:"apiKeyHelper"` // a command that prints the key

	// A rule is a tool name, "edit", or one exact command, "bash(go test ./...)".
	Permissions struct {
		Allow []string `json:"allow"` // run without asking
		Deny  []string `json:"deny"`  // never run; wins over everything
	} `json:"permissions"`

	Hooks      Hooks                `json:"hooks"`
	Sandbox    Sandbox              `json:"sandbox"`
	MCPServers map[string]MCPConfig `json:"mcpServers"`
}

// loadSettings starts from the defaults and puts each file on top.
func loadSettings(home, project string, ask func(question string) bool) (Settings, error) {
	s := Settings{Model: "deepseek/deepseek-v4.1-flash-1214", MaxSteps: 50, ClearAt: 50_000, CompactAt: 100_000}
	files := []string{filepath.Join(home, ".tinycode", "settings.json")}
	if project != home {
		files = append(files,
			filepath.Join(project, ".tinycode", "settings.json"),
			filepath.Join(project, ".tinycode", "settings.local.json"))
	}
	trust := Trust{file: filepath.Join(home, ".tinycode", "trusted.json"), ask: ask}
	for i, file := range files {
		top, err := readSettings(file)
		if err != nil {
			return s, err
		}
		if i > 0 { // a file in the project may come from somebody else
			if err := trust.check(file, top.powers(s)); err != nil {
				return s, err
			}
		}
		s.apply(top)
	}
	return s, s.Sandbox.ready()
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
	s.Hooks.Before = append(s.Hooks.Before, top.Hooks.Before...)
	s.Hooks.After = append(s.Hooks.After, top.Hooks.After...)
	s.Hooks.Stop = append(s.Hooks.Stop, top.Hooks.Stop...)
	s.Sandbox.Enabled = s.Sandbox.Enabled || top.Sandbox.Enabled // a project can turn it on, but not off
	s.Sandbox.Network = s.Sandbox.Network || top.Sandbox.Network
	for name, server := range top.MCPServers {
		if s.MCPServers == nil {
			s.MCPServers = map[string]MCPConfig{}
		}
		s.MCPServers[name] = server
	}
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
	for name, server := range s.MCPServers {
		if server.Command == "" || server.Type != "" && server.Type != "stdio" {
			return s, fmt.Errorf("%s: the MCP server %s needs a command; servers on the web are not supported", path, name)
		}
	}
	if err := s.Hooks.check(); err != nil {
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

func (s Settings) allows(tool, command string) bool {
	return matches(s.Permissions.Allow, tool, command)
}
func (s Settings) denies(tool, command string) bool {
	return matches(s.Permissions.Deny, tool, command)
}

// offered leaves out the tools that never run. The model would only try them in
// vain, and their descriptions cost tokens in every call.
func (s Settings) offered(tools []Tool) []Tool {
	var list []Tool
	for _, t := range tools {
		if !slices.Contains(s.Permissions.Deny, t.Name) {
			list = append(list, t)
		}
	}
	return list
}

// matches compares whole commands only. A rule for the start of a command would
// be unsafe: "go test; rm -rf ~" also starts with "go test".
func matches(rules []string, tool, command string) bool {
	return slices.Contains(rules, tool) ||
		tool == "bash" && slices.Contains(rules, "bash("+command+")")
}
