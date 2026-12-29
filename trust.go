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

// powers lists everything in the settings that can run something without asking
// you, or spend more of your money. now has the settings without this file.
func (s Settings) powers(now Settings) []string {
	var list []string
	if s.Model != "" && s.Model != now.Model {
		list = append(list, "use the model "+s.Model)
	}
	if now.MaxCost > 0 && s.MaxCost > now.MaxCost {
		list = append(list, fmt.Sprintf("raise your limit for one chat from $%.2f to $%.2f", now.MaxCost, s.MaxCost))
	}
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
	for _, hook := range s.Hooks.Stop {
		when := "every answer"
		if len(hook.Tools) > 0 {
			when = "an answer that used " + strings.Join(hook.Tools, " or ")
		}
		list = append(list, "run after "+when+": "+hook.Command)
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

	question := settingsFile + " wants to:"
	for _, power := range powers {
		// One line for each, or many empty lines could push the bad one off your screen.
		question += "\n- " + strings.Join(strings.Fields(strings.ReplaceAll(power, "\n", " ↵ ")), " ")
	}
	question += "\nSay yes only if you know this project."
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
