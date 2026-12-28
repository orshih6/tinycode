package main

import (
	"context"
	"fmt"
	"os"
)

const subagentPrompt = `You help a coding agent by looking things up in a project. You can read and search files, but not change anything.
Search first, and read only what you need. Your last message is the only thing the other agent gets, so put the full answer in it, with file names and line numbers. Keep it short and in plain text.

Working directory: %s`

// delegate gives a task to a sub-agent: a second Agent with its own empty
// message list and the same loop. It may read many files, but only its final
// answer goes back into our list. That is the whole trick.
func (a *Agent) delegate(ctx context.Context, task string) (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	model := *a.model // a copy, because Context counts the tokens of one list
	model.Context, model.Cached, model.toolsShown = 0, 0, false

	sub := &Agent{
		model:    &model,
		settings: a.settings,
		tools:    readTools(), // no agent tool either, so it cannot start more of them
		approver: a.approver,
		screen:   a.screen.Inside(),
	}
	sub.system = func() (string, error) { return fmt.Sprintf(subagentPrompt, wd), nil }
	if err := sub.newChat(); err != nil {
		return "", err
	}
	err = sub.Run(ctx, task)

	a.model.Cost, a.model.calls = model.Cost, model.calls
	sub.screen.Note(fmt.Sprintf("[the helper used %d tokens; we get back about %d]", model.Context, len(sub.answer)/4))
	return sub.answer, err
}
