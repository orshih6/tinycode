package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// A project you download can bring its own settings. Most are harmless, but some
// run programs on your computer. tinycode shows you those and asks once. It asks
// again when they change, also when the agent itself has changed them.

// powers lists everything in the settings that can run something without asking you.
func (s Settings) powers() []string {
	var list []string
	if s.APIKeyHelper != "" {
		list = append(list, "run at the start: "+s.APIKeyHelper)
	}
	for _, rule := range s.Permissions.Allow {
		list = append(list, "never ask you about: "+rule)
	}
	for when, hooks := range map[string][]Hook{"before": s.Hooks.Before, "after": s.Hooks.After} {
		for _, hook := range hooks {
			tools := strings.Join(hook.Tools, ", ")
			if tools == "" {
				tools = "every tool"
			}
			list = append(list, "run "+when+" "+tools+": "+hook.Command)
		}
	}
	for name, server := range s.MCPServers {
		command, _ := toJSON(server)
		list = append(list, "start the MCP server "+name+": "+string(command))
	}
	if s.Sandbox.Network {
		list = append(list, "let commands in the sandbox use the network")
	}
	sort.Strings(list)
	return list
}

// Trust remembers which projects you have said yes to, in ~/.tinycode/trusted.json.
type Trust struct {
	file string
	ask  func(question string) bool
}

func (t Trust) check(settingsFile string, powers []string) error {
	if len(powers) == 0 {
		return nil
	}
	trusted := map[string][]string{}
	data, err := os.ReadFile(t.file)
	if err == nil {
		err = json.Unmarshal(data, &trusted)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s: %w", t.file, err)
	}
	if slices.Equal(trusted[settingsFile], powers) {
		return nil
	}

	question := settingsFile + " wants to:\n- " + strings.Join(powers, "\n- ") + "\nSay yes only if you know this project."
	if t.ask == nil || !t.ask(question) {
		return fmt.Errorf("you did not trust %s; remove these settings from it to go on", settingsFile)
	}
	trusted[settingsFile] = powers
	if data, err = json.MarshalIndent(trusted, "", "  "); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(t.file), 0o700); err != nil {
		return err
	}
	return os.WriteFile(t.file, data, 0o600)
}
