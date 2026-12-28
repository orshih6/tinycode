package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// The context is everything the model sees: the message list. It costs money on
// every call and has a maximum size. This file keeps it small (compaction) and
// lets a few facts live longer than one chat (memory).

const compactPrompt = `Stop and write a summary of this conversation. It will replace all the messages above, so include everything needed to go on:
- what the user asked for, and any rules or preferences they gave
- what is done, with file names and important details
- what did not work
- what is left to do
Do not call any tools. Reply with the summary only.`

// compact asks the model for a summary and puts it in the place of all messages
// except the system prompt. Details are lost, so it runs only when needed.
func (a *Agent) compact(ctx context.Context) error {
	if len(a.messages) < 3 {
		return errors.New("there is nothing to compact yet")
	}
	before, count := a.model.Context, len(a.messages)

	question, err := toJSON(Message{Role: "user", Content: compactPrompt})
	if err != nil {
		return err
	}
	// Copy the list, so that a failed call leaves the real one as it was.
	request := append(append([]json.RawMessage{}, a.messages...), question)
	reply, err := a.model.Call(ctx, request, a.tools)
	if err != nil {
		return fmt.Errorf("compaction failed: %w", err)
	}
	if reply.Content == "" || reply.FinishReason != "stop" {
		return errors.New("compaction failed: the model did not write a summary")
	}

	a.messages = a.messages[:1:1] // the system prompt
	// The summary comes last. With the request last, the model starts it again.
	a.add(Message{Role: "user", Content: "My latest request was:\n\n" + a.request +
		"\n\nYou have already worked on it. The earlier messages were replaced by this summary:\n\n" + reply.Content +
		"\n\nTrust the summary: do not repeat or check again what it says is done. Do only what is left. If nothing is left, give your final answer now."})
	a.model.Context = 0 // not known until the next call
	a.print(fmt.Sprintf("  [compacted %d messages, %d tokens, into a summary of %d characters]", count, before, len(reply.Content)))
	return nil
}

// memoryFile holds one fact per line. It is a normal file: you can edit it.
var memoryFile = filepath.Join(".tinycode", "memory.md")

// remember adds a fact to the memory file.
func remember(fact string) error {
	fact = strings.Join(strings.Fields(fact), " ") // one line
	if fact == "" {
		return errors.New("the fact is empty")
	}
	if err := os.MkdirAll(filepath.Dir(memoryFile), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(memoryFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString("- " + fact + "\n")
	return errors.Join(err, f.Close())
}

// memory returns the saved facts. They go into the system prompt of a new chat.
func memory() (string, error) {
	data, err := os.ReadFile(memoryFile)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return string(data), err
}
