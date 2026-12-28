package main

import (
	"context"
	"encoding/json"
	"fmt"
)

// Agent is the harness: a model, some tools, and the list of messages so far.
type Agent struct {
	model    *Model
	settings Settings
	tools    []Tool
	approve  func(ctx context.Context, tool, detail string) bool
	print    func(text string)

	// messages is the only memory. The model remembers nothing between calls,
	// so the whole list is sent every time.
	messages []json.RawMessage

	request string    // the user's latest request, kept word for word by compact
	runs    []ToolRun // finished tool calls, for /expand
}

// Run is the agent loop. Everything else in this program supports it.
func (a *Agent) Run(ctx context.Context, prompt string) error {
	a.request = prompt
	a.add(Message{Role: "user", Content: prompt})

	// THE LOOP. maxSteps stops a model that never finishes.
	for step := 0; step < a.settings.MaxSteps; step++ {
		// 0. If the list has become too long, replace it with a summary.
		if a.model.Context > a.settings.CompactAt {
			if err := a.compact(ctx); err != nil {
				return err
			}
		}

		// 1. Send all messages and the tool list to the model.
		reply, err := a.model.Call(ctx, a.messages, a.tools)
		if err != nil {
			return err
		}
		a.addRaw(reply.Raw)
		if reply.Content != "" {
			a.print(reply.Content)
		}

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
			run := ToolRun{Name: call.Function.Name, Detail: call.Function.Arguments}
			output, err := a.runTool(ctx, &run, call.Function.Arguments)
			if err != nil {
				output += "\nerror: " + err.Error()
			}
			a.add(Message{Role: "tool", ToolCallID: call.ID, Content: output})

			run.Output = output
			a.runs = append(a.runs, run)
			a.print(run.result(len(a.runs)))
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return fmt.Errorf("stopped after %d steps; type \"continue\" to go on", a.settings.MaxSteps)
}

// runTool finds the tool, asks the user if needed, and runs it.
func (a *Agent) runTool(ctx context.Context, run *ToolRun, arguments string) (string, error) {
	name := run.Name
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	for _, tool := range a.tools {
		if tool.Name != name {
			continue
		}
		args, err := tool.parse(arguments)
		if err != nil {
			return "", err
		}
		detail := printable(tool.Describe(args))
		run.Detail = detail
		if a.settings.denies(name, detail) {
			return "", fmt.Errorf("settings.json does not allow this")
		}
		if !tool.NeedsApproval(args) || a.settings.allows(name, detail) {
			a.print("● " + name + " " + collapse(detail, ""))
		} else if !a.approve(ctx, name, detail) {
			return "", fmt.Errorf("the user did not allow this")
		}
		output, err := tool.Run(ctx, args)
		return truncate(output), err
	}
	return "", fmt.Errorf("there is no tool named %q", name)
}

func (a *Agent) add(m Message) {
	raw, err := toJSON(m)
	if err != nil {
		panic(err) // Message holds only strings, so this cannot happen
	}
	a.addRaw(raw)
}

func (a *Agent) addRaw(raw json.RawMessage) {
	a.messages = append(a.messages, raw)
}
