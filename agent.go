package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
)

// Agent is the harness: a model, some tools, and the list of messages so far.
type Agent struct {
	model    *Model
	settings Settings
	tools    []Tool
	approver *Approver
	screen   *Screen
	system   func() (string, error) // makes the first message: rules, instructions, memory
	skills   []Skill                // instructions that are loaded only when needed
	helpers  []Helper               // your own sub-agents
	mcp      []Tool                 // all MCP tools, also those that are not loaded yet
	jobs     *Jobs                  // commands in the background
	planning bool                   // only reading is allowed, see plan.go
	parent   *Agent                 // the agent that started this one; nil for the main agent

	// messages is the only memory. The model remembers nothing between calls,
	// so the whole list is sent every time.
	messages []json.RawMessage

	request string   // the user's latest request, kept word for word by compact
	todo    string   // the plan, written by the todo tool and kept by compact
	answer  string   // the last text from the model
	images  []string // for the next message, see image.go

	mu      sync.Mutex   // for runs, changes and used: sub-agents work at the same time
	runs    []ToolRun    // finished tool calls, for /expand
	changes []Change     // file changes, for /undo
	points  []Checkpoint // one for each request, for /rewind
	used    []string     // tools that ran for this request, for the stop hooks
	session string       // the file this chat is saved in
	title   string       // its name in /sessions: the first request
}

// Run is the agent loop. Everything else in this program supports it.
func (a *Agent) Run(ctx context.Context, prompt string) error {
	a.request = prompt
	a.used = nil
	if a.title == "" {
		a.title = oneLine(prompt, 60)
	}
	a.add(Message{Role: "user", Content: prompt})
	checks := 0 // how often a stop hook has sent the model back to work

	// THE LOOP. MaxSteps stops a model that never finishes.
	for step := 0; step < a.settings.MaxSteps; step++ {
		if a.settings.MaxCost > 0 && a.model.Meter.Cost() >= a.settings.MaxCost {
			return fmt.Errorf("stopped: this chat has cost $%.4f and maxCost is $%.2f", a.model.Meter.Cost(), a.settings.MaxCost)
		}

		// 0. Say which background commands have ended, and make the list shorter
		//    if it has become too long.
		a.addJobNews()
		if err := a.shrink(ctx); err != nil {
			return err
		}

		// 1. Send all messages and the tool list to the model.
		//    Its text goes to the screen while it is still being written.
		a.screen.Wait()
		reply, err := a.model.Call(ctx, a.messages, a.settings.offered(a.tools), a.screen.Text)
		a.screen.EndText()
		if err != nil {
			return err
		}
		a.messages = append(a.messages, reply.Raw)
		a.answer = reply.Content

		// 2. No tool call means that the model has finished, or thinks so:
		//    your stop hooks can check its work and send it back.
		if len(reply.ToolCalls) == 0 {
			if reply.FinishReason != "stop" {
				return fmt.Errorf("the model stopped early: %s", reply.FinishReason)
			}
			problems := a.stopHooks(ctx)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if problems == "" {
				return nil
			}
			if checks == maxChecks {
				return fmt.Errorf("the model says it has finished, but after %d tries %s", maxChecks, problems)
			}
			checks++
			a.screen.Note(collapse(problems, ""))
			a.add(Message{Role: "user", Content: "You are not finished: " + problems})
			continue
		}

		// 3. Run each tool and add its result, then go round again.
		//    An error is a result too: the model reads it and tries something else.
		for i, output := range a.runTools(ctx, reply.ToolCalls) {
			a.add(Message{Role: "tool", ToolCallID: reply.ToolCalls[i].ID, Content: output})
		}
		if len(a.images) > 0 {
			a.addWithImages("Here is what you wanted to look at.")
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return fmt.Errorf("stopped after %d steps; type \"continue\" to go on", a.settings.MaxSteps)
}

// runTools runs the calls in order. Only sub-agents that stand next to each
// other in the list run at the same time.
func (a *Agent) runTools(ctx context.Context, calls []ToolCall) []string {
	outputs := make([]string, len(calls))
	for start := 0; start < len(calls); {
		end := start + 1
		for calls[start].Function.Name == "agent" && end < len(calls) && calls[end].Function.Name == "agent" && end-start < maxHelpers {
			end++
		}
		if end-start == 1 {
			outputs[start] = a.runTool(ctx, a.screen, calls[start])
		} else {
			var group sync.WaitGroup
			for i := start; i < end; i++ {
				group.Go(func() { outputs[i] = a.runTool(ctx, a.screen.Numbered(i-start+1), calls[i]) })
			}
			group.Wait()
		}
		start = end
	}
	return outputs
}

// runTool runs one tool call, shows it, and returns what the model gets to see.
func (a *Agent) runTool(ctx context.Context, screen *Screen, call ToolCall) string {
	run := ToolRun{Name: call.Function.Name, Detail: call.Function.Arguments}
	summary, err := a.tryTool(ctx, screen, &run, call.Function.Arguments)
	run.Output = truncate(run.Output)
	if err != nil {
		run.Output += "\nerror: " + err.Error()
	}
	a.mu.Lock()
	a.runs = append(a.runs, run)
	number := len(a.runs)
	a.mu.Unlock()
	screen.Result(run, summary, number, err)
	return run.Output
}

// tryTool finds the tool, asks the user if needed, and runs it.
func (a *Agent) tryTool(ctx context.Context, screen *Screen, run *ToolRun, arguments string) (summary string, err error) {
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	tool, ok := findTool(a.tools, run.Name)
	if !ok {
		if _, later := findTool(a.mcp, run.Name); later {
			return "", fmt.Errorf("first load %s with load_tools", run.Name)
		}
		return "", fmt.Errorf("there is no tool named %q", run.Name)
	}
	args, err := tool.parse(arguments)
	if err != nil {
		return "", err
	}
	run.Detail = tool.detail(args)

	if a.settings.denies(tool.Name, args["command"]) {
		screen.Tool(tool, args, nil)
		return "", errors.New("settings.json does not allow this")
	}
	if err := a.checkPlan(tool.Name); err != nil {
		screen.Tool(tool, args, nil)
		return "", err
	}
	if err := a.settings.Sandbox.check(tool.Name, args); err != nil {
		screen.Tool(tool, args, nil)
		return "", err
	}
	if err := a.beforeHooks(ctx, tool.Name, args, arguments); err != nil {
		screen.Tool(tool, args, nil)
		return "", err
	}
	trusted := !tool.NeedsApproval(args) || a.settings.allows(tool.Name, run.Detail) || a.approver.trusts(tool.Name)
	var ask func() bool
	if !trusted {
		ask = func() bool { return a.approver.ask(ctx, screen, tool.Name) }
	}
	if !screen.Tool(tool, args, ask) {
		return "", errors.New("the user did not allow this")
	}

	a.note(tool.Name)
	run.Output, err = tool.Run(withScreen(ctx, screen), args)
	if err != nil {
		return "", err
	}
	if tool.Summary != nil {
		summary = tool.Summary(args, run.Output)
		if size := len(run.Output); size > maxOutput { // see truncate
			summary += fmt.Sprintf(" (%d KB; the model gets only the start and the end, %d KB)", size/1000, maxOutput/1000)
		}
	}
	if problems := a.afterHooks(ctx, tool.Name, args, arguments, run.Output); problems != "" {
		run.Output += "\n" + problems
		if summary != "" {
			summary += "\n" + collapse(problems, "")
		}
	}
	return summary, nil
}

func (a *Agent) add(m Message) {
	raw, err := toJSON(m)
	if err != nil {
		panic(err) // Message holds only strings, so this cannot happen
	}
	a.messages = append(a.messages, raw)
}
