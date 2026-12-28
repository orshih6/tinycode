package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

// Agent is the harness: a model, some tools, and the list of messages so far.
type Agent struct {
	model    *Model
	settings Settings
	tools    []Tool
	approver *Approver
	screen   *Screen
	system   func() (string, error) // makes the first message: rules, instructions, memory

	// messages is the only memory. The model remembers nothing between calls,
	// so the whole list is sent every time.
	messages []json.RawMessage

	request string // the user's latest request, kept word for word by compact
	todo    string // the plan, written by the todo tool and kept by compact
	answer  string // the last text from the model

	runs    []ToolRun // finished tool calls, for /expand
	changes []Change  // file changes, for /undo
	session string    // the file this chat is saved in
	title   string    // its name in /sessions: the first request
}

// Run is the agent loop. Everything else in this program supports it.
func (a *Agent) Run(ctx context.Context, prompt string) error {
	a.request = prompt
	if a.title == "" {
		a.title = oneLine(prompt, 60)
	}
	a.add(Message{Role: "user", Content: prompt})

	// THE LOOP. MaxSteps stops a model that never finishes.
	for step := 0; step < a.settings.MaxSteps; step++ {
		if a.settings.MaxCost > 0 && a.model.Cost >= a.settings.MaxCost {
			return fmt.Errorf("stopped: this chat has cost $%.4f and maxCost is $%.2f", a.model.Cost, a.settings.MaxCost)
		}

		// 0. Make the list shorter if it has become too long.
		if err := a.shrink(ctx); err != nil {
			return err
		}

		// 1. Send all messages and the tool list to the model.
		//    Its text goes to the screen while it is still being written.
		a.screen.Wait()
		reply, err := a.model.Call(ctx, a.messages, a.tools, a.screen.Text)
		a.screen.EndText()
		if err != nil {
			return err
		}
		a.messages = append(a.messages, reply.Raw)
		a.answer = reply.Content

		// 2. No tool call means that the model has finished.
		if len(reply.ToolCalls) == 0 {
			if reply.FinishReason != "stop" {
				return fmt.Errorf("the model stopped early: %s", reply.FinishReason)
			}
			return nil
		}

		// 3. Run each tool and add its result, then go round again.
		//    An error is a result too: the model reads it and tries something else.
		for _, call := range reply.ToolCalls {
			output := a.runTool(ctx, call.Function.Name, call.Function.Arguments)
			a.add(Message{Role: "tool", ToolCallID: call.ID, Content: output})
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return fmt.Errorf("stopped after %d steps; type \"continue\" to go on", a.settings.MaxSteps)
}

// runTool runs one tool call, shows it, and returns what the model gets to see.
func (a *Agent) runTool(ctx context.Context, name, arguments string) string {
	run := ToolRun{Name: name, Detail: arguments}
	summary, err := a.tryTool(ctx, &run, arguments)
	run.Output = truncate(run.Output)
	if err != nil {
		run.Output += "\nerror: " + err.Error()
	}
	a.runs = append(a.runs, run)
	a.screen.Result(run, summary, len(a.runs), err != nil)
	return run.Output
}

// tryTool finds the tool, asks the user if needed, and runs it.
func (a *Agent) tryTool(ctx context.Context, run *ToolRun, arguments string) (summary string, err error) {
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	tool, ok := findTool(a.tools, run.Name)
	if !ok {
		return "", fmt.Errorf("there is no tool named %q", run.Name)
	}
	args, err := tool.parse(arguments)
	if err != nil {
		return "", err
	}
	run.Detail = tool.detail(args)

	if a.settings.denies(tool.Name, run.Detail) {
		a.screen.Tool(tool, args, false)
		return "", errors.New("settings.json does not allow this")
	}
	trusted := !tool.NeedsApproval(args) || a.settings.allows(tool.Name, run.Detail) || a.approver.trusts(tool.Name)
	a.screen.Tool(tool, args, !trusted)
	if !trusted && !a.approver.ask(ctx, a.screen, tool.Name) {
		return "", errors.New("the user did not allow this")
	}

	run.Output, err = tool.Run(ctx, args)
	if err == nil && tool.Summary != nil {
		summary = tool.Summary(args, run.Output)
	}
	return summary, err
}

func (a *Agent) add(m Message) {
	raw, err := toJSON(m)
	if err != nil {
		panic(err) // Message holds only strings, so this cannot happen
	}
	a.messages = append(a.messages, raw)
}
