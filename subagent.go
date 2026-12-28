package main

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const maxHelpers = 4 // so many sub-agents can run at the same time

const subagentPrompt = `You help a coding agent by looking things up in a project. You can read and search files, but not change anything.
Search first, and read only what you need. Your last message is the only thing the other agent gets, so put the full answer in it, with file names and line numbers. Keep it short and in plain text.`

// Helper is a kind of sub-agent. You can write your own in a text file:
//
//	~/.tinycode/agents/NAME.md   yours, for every project
//	.tinycode/agents/NAME.md     the project's; it wins over yours
type Helper struct {
	Name, Description string
	Prompt            string
	Tools             []string // read and search if empty
	Model             string   // the same model as the main agent if empty
}

func loadHelpers(folders []string) ([]Helper, error) {
	var helpers []Helper
	for _, folder := range folders {
		files, err := filepath.Glob(filepath.Join(folder, "agents", "*.md"))
		if err != nil {
			return nil, err
		}
		for _, file := range files {
			head, text, err := readTextFile(file, strings.TrimSuffix(filepath.Base(file), ".md"))
			if err != nil {
				return nil, err
			}
			helper := Helper{Name: head["name"], Description: head["description"], Prompt: text, Model: head["model"]}
			helper.Tools = strings.FieldsFunc(head["tools"], func(r rune) bool { return r == ',' || r == ' ' })
			helpers = slices.DeleteFunc(helpers, func(h Helper) bool { return h.Name == helper.Name })
			helpers = append(helpers, helper)
		}
	}
	return helpers, nil
}

func agentTool(a *Agent) Tool {
	tool := Tool{
		Name:          "agent",
		Description:   "Give a reading task to a helper with its own empty context, for example 'find where X is handled and explain how'. It can read and search files but not change anything. You get only its final answer, so use it when a question needs many files and you do not need to see them yourself. It knows nothing about this conversation: put everything it needs in the task. For several independent questions, call this tool several times in one reply: the helpers then work at the same time.",
		Params:        []Param{{Name: "task", Description: "The full task, and what the answer should contain"}},
		NeedsApproval: never,
		Run: func(ctx context.Context, args Args) (string, error) {
			return a.delegate(ctx, args["helper"], args["task"])
		},
		Title: func(args Args) string {
			if args["helper"] != "" {
				return args["helper"] + ": " + args["task"]
			}
			return args["task"]
		},
	}
	if len(a.helpers) > 0 {
		tool.Params = append(tool.Params, Param{Name: "helper", Description: "Which special helper to use; the normal one if left out", Optional: true})
		tool.Description += "\nThere are also special helpers. Some can do more than read:"
		for _, h := range a.helpers {
			tool.Description += "\n- " + h.Name + ": " + h.Description
		}
	}
	return tool
}

// delegate gives a task to a sub-agent: a second Agent with its own empty
// message list and the same loop. It may read many files, but only its final
// answer goes back into our list. That is the whole trick.
func (a *Agent) delegate(ctx context.Context, name, task string) (string, error) {
	helper := Helper{Prompt: subagentPrompt}
	if name != "" {
		i := slices.IndexFunc(a.helpers, func(h Helper) bool { return h.Name == name })
		if i < 0 {
			return "", fmt.Errorf("there is no helper named %q", name)
		}
		helper = a.helpers[i]
	}
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	model := *a.model // a copy, because Context counts the tokens of one list
	model.Context, model.Cached, model.toolsShown = 0, 0, false
	model.Name = cmp.Or(helper.Model, model.Name)

	sub := &Agent{
		model:    &model,
		settings: a.settings,
		approver: a.approver,
		screen:   screenOf(ctx, a.screen).Inside(),
		skills:   a.skills,
	}
	if sub.tools, err = helper.pick(sub, a.tools); err != nil {
		return "", err
	}
	sub.system = func() (string, error) { return helper.Prompt + "\n\nWorking directory: " + wd, nil }
	if err := sub.newChat(); err != nil {
		return "", err
	}
	err = sub.Run(ctx, task)

	a.mu.Lock()
	a.changes = append(a.changes, sub.changes...) // so that you can undo them
	a.mu.Unlock()
	sub.screen.Note(fmt.Sprintf("[the helper used %d tokens; we get back about %d]", model.Context, len(sub.answer)/4))
	return sub.answer, err
}

// pick returns the tools of the helper. Tools that change things still ask you.
func (h Helper) pick(sub *Agent, main []Tool) ([]Tool, error) {
	if len(h.Tools) == 0 {
		return readTools(), nil
	}
	all := allTools(sub)
	for _, t := range main {
		if t.Schema != nil { // MCP tools do not belong to one agent
			all = append(all, t)
		}
	}
	var picked []Tool
	for _, name := range h.Tools {
		tool, ok := findTool(all, name)
		if !ok || name == "agent" { // a helper cannot start more helpers
			return nil, fmt.Errorf("the helper %q cannot have the tool %q", h.Name, name)
		}
		picked = append(picked, tool)
	}
	return picked, nil
}

type screenKey struct{}

// withScreen tells a tool where to print. Sub-agents that run at the same time
// each have their own numbered screen.
func withScreen(ctx context.Context, s *Screen) context.Context {
	return context.WithValue(ctx, screenKey{}, s)
}

func screenOf(ctx context.Context, normal *Screen) *Screen {
	if s, ok := ctx.Value(screenKey{}).(*Screen); ok {
		return s
	}
	return normal
}
