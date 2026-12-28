package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Hook is your own command that runs before or after a tool. The model can forget
// an instruction in AGENTS.md; a hook is code, so it always runs.
//
// The command gets the call as JSON on stdin, and the full path of the file, if there is one, in $TOOL_PATH.
type Hook struct {
	Tools   []string `json:"tools"` // for which tools; all of them if empty
	Command string   `json:"command"`
}

type Hooks struct {
	Before []Hook `json:"before"` // if the command fails, the tool does not run
	After  []Hook `json:"after"`  // if the command fails, the model gets to see its output
}

// beforeHooks returns an error if a hook does not want the tool to run.
func (a *Agent) beforeHooks(ctx context.Context, tool string, args Args, arguments string) error {
	for _, hook := range a.settings.Hooks.Before {
		if output, err := hook.run(ctx, tool, args, arguments, ""); err != nil {
			return fmt.Errorf("a hook stopped this: %s", output)
		}
	}
	return nil
}

// afterHooks returns the output of the hooks that failed. The tool has already run.
func (a *Agent) afterHooks(ctx context.Context, tool string, args Args, arguments, result string) string {
	var problems []string
	for _, hook := range a.settings.Hooks.After {
		if output, err := hook.run(ctx, tool, args, arguments, result); err != nil {
			problems = append(problems, "a hook found a problem: "+output)
		}
	}
	if tool == "write" || tool == "edit" {
		a.changedByHook(args["path"])
	}
	return strings.Join(problems, "\n")
}

func (h Hook) run(ctx context.Context, tool string, args Args, arguments, result string) (string, error) {
	if len(h.Tools) > 0 && !slices.Contains(h.Tools, tool) {
		return "", nil
	}
	input, err := toJSON(map[string]any{"tool": tool, "arguments": json.RawMessage(arguments), "result": result})
	if err != nil {
		return err.Error(), err
	}
	path := args["path"]
	if path != "" {
		if real, err := realPath(path); err == nil { // not the name of a link to the file
			path = real
		}
	}
	output, err := runProgram(ctx, []string{"bash", "-c", h.Command}, []string{"TOOL_PATH=" + path}, string(input))
	if output = strings.TrimSpace(truncate(output)); output == "" && err != nil {
		output = h.Command + ": " + err.Error()
	}
	return output, err
}

func (h Hooks) check() error {
	for _, hook := range slices.Concat(h.Before, h.After) {
		if hook.Command == "" {
			return errors.New("a hook has no command")
		}
	}
	return nil
}
