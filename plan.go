package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strings"
)

// Plan mode has two parts. The prompt asks the model for a plan. And the harness
// refuses every tool that could change something, so the model cannot start early.
const planPrompt = `Make a plan for the task below. Until I say yes, you can only read, so do not try to change anything. Look at the code you need first.
Your last message must be the plan: short numbered steps with file names, then how you will check the result. If something important is unclear, ask about it there.

Task: `

// planTools are the tools that work in plan mode. bash is not one of them: nobody
// can say for sure that a command only reads.
var planTools = []string{"read", "search", "todo", "agent", "skill", "fetch", "websearch", "look", "load_tools"}

func (a *Agent) checkPlan(tool string) error {
	if a.planning && !slices.Contains(planTools, tool) {
		return errors.New("you are in plan mode: only reading is allowed until the user says yes to your plan")
	}
	return nil
}

// plan asks for a plan and does it only after you have said yes.
func (c *Chat) plan(task string) error {
	if task == "" {
		return errors.New("say what to plan, for example: /plan add a login page")
	}
	a := c.agent
	a.planning = true
	defer func() { a.planning = false }()
	err := a.askWith("/plan "+task, planPrompt+task)
	for err == nil {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		fmt.Fprintln(a.screen.w)
		answer, ok := c.input.Line(ctx, Prompt{Text: "Do this plan? yes / no / or type what to change: ", Color: yellow, Fresh: true})
		stop()
		answer = strings.TrimSpace(answer)
		switch strings.ToLower(answer) {
		case "y", "yes":
			a.planning = false
			return a.askWith("do the plan", "Your plan is good. Do it now. You can change files again.")
		case "", "n", "no":
			a.add(Message{Role: "user", Content: "I do not want this plan. Do not do it."})
			a.screen.Note("the plan was not done")
			return a.save()
		}
		if !ok {
			return nil
		}
		err = a.ask(answer) // still in plan mode
	}
	return err
}
