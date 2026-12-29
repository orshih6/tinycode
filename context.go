package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

// The context is everything the model sees: the message list. It costs money on
// every call and has a maximum size. This file makes it shorter, in two ways:
//
//  1. clearOldResults removes old tool output. No API call, little is lost.
//  2. compact replaces old messages with a summary. One API call, details are lost.
//
// Both change the start of the list, so the provider's cache is lost once. That
// is why they wait for a limit and then do a lot, not a little on every step.

const (
	keepResults = 5 // clearOldResults never touches the newest results
	removedNote = "[old result removed to save space; run the tool again if you need it]"
)

const compactPrompt = `Stop and write a summary of this conversation. It will replace all the messages above, so include everything needed to go on:
- what the user asked for, and any rules or preferences they gave
- what is done, with file names and important details
- what did not work
- what is left to do
Do not call any tools. Reply with the summary only.`

// shrink runs before every call. It tries the cheap way first.
func (a *Agent) shrink(ctx context.Context) error {
	if a.model.Context > a.settings.ClearAt {
		a.clearOldResults()
	}
	if a.model.Context > a.settings.CompactAt {
		return a.compact(ctx, a.settings.CompactAt) // so many bytes are about a quarter of the limit
	}
	return nil
}

// clearOldResults replaces the text of old tool results with a short note.
// The calls stay in the list, so the model still knows what it did.
func (a *Agent) clearOldResults() {
	var results []int
	for i, raw := range a.messages {
		if parseMessage(raw).Role == "tool" {
			results = append(results, i)
		}
	}
	if len(results) <= keepResults {
		return
	}

	messages := append([]json.RawMessage{}, a.messages...)
	first, count, saved := len(messages), 0, 0
	for _, i := range results[:len(results)-keepResults] {
		m := parseMessage(messages[i])
		if len(m.Content) <= 2*len(removedNote) {
			continue
		}
		saved += len(m.Content) - len(removedNote)
		m.Content = removedNote
		raw, err := toJSON(m)
		if err != nil {
			return
		}
		messages[i] = raw
		first = min(first, i)
		count++
	}
	// Four bytes are about one token. Losing the cache for a small gain is not worth it.
	if saved < a.settings.ClearAt {
		return
	}
	a.messages = append(messages[:first:first], withoutReasoning(messages[first:])...)
	a.model.Context -= saved / 4
	a.screen.Note(fmt.Sprintf("removed %d old tool results, about %d tokens", count, saved/4))
}

// compact asks the model for a summary of the old messages and puts it in their
// place. The newest messages, up to keep bytes, stay word for word.
func (a *Agent) compact(ctx context.Context, keep int) error {
	if len(a.messages) < 3 {
		return errors.New("there is nothing to compact yet")
	}
	cut := a.recentStart(keep)
	if cut < 3 {
		cut = len(a.messages) // nothing old, or only an earlier summary: take all of it
	}
	recent := withoutReasoning(a.messages[cut:])
	// The cache is lost anyway, so this is a good moment to read the
	// instructions and the memory again. They may have changed.
	system, err := a.system()
	if err != nil {
		return err
	}

	question, err := toJSON(Message{Role: "user", Content: compactPrompt})
	if err != nil {
		return err
	}
	// Copy the list, so that a failed call leaves the real one as it was.
	request := append(append([]json.RawMessage{}, a.messages[:cut]...), question)
	a.screen.Wait()
	reply, err := a.model.Call(ctx, request, a.settings.offered(a.tools), nil)
	if err != nil {
		return fmt.Errorf("compaction failed: %w", err)
	}
	if reply.Content == "" || reply.FinishReason != "stop" {
		return errors.New("compaction failed: the model did not write a summary")
	}

	// The summary comes last. With the request last, the model starts it again.
	text := "My latest request was:\n\n" + a.request +
		"\n\nYou have already worked on it. The earlier messages were replaced by this summary:\n\n" + reply.Content
	if a.todo != "" {
		text += "\n\nYour todo list:\n\n" + a.todo
	}
	text += "\n\nTrust the summary: do not repeat or check again what it says is done. Do only what is left. If nothing is left, give your final answer now."

	a.messages = nil
	a.add(Message{Role: "system", Content: system})
	a.add(Message{Role: "user", Content: text})
	a.messages = append(a.messages, recent...)
	a.model.Context = 0 // not known until the next call
	a.screen.Note(fmt.Sprintf("compacted %s into a summary; kept the newest %d", plural(cut-1, "message"), len(recent)))
	return nil
}

// recentStart finds where the newest messages start, going back up to keep bytes.
// They must not start with a tool result: it needs the call that came before it.
func (a *Agent) recentStart(keep int) int {
	start, size := len(a.messages), 0
	for i := len(a.messages) - 1; i > 0; i-- {
		if size += len(a.messages[i]); size > keep {
			break
		}
		if parseMessage(a.messages[i]).Role != "tool" {
			start = i
		}
	}
	return start
}

// withoutReasoning removes the model's saved reasoning. Some models sign it
// together with all the messages before it, and refuse it when those change.
func withoutReasoning(messages []json.RawMessage) []json.RawMessage {
	var out []json.RawMessage
	for _, raw := range messages {
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) == nil && (fields["reasoning"] != nil || fields["reasoning_details"] != nil) {
			delete(fields, "reasoning")
			delete(fields, "reasoning_details")
			if short, err := toJSON(fields); err == nil {
				raw = short
			}
		}
		out = append(out, raw)
	}
	return out
}

func parseMessage(raw json.RawMessage) Message {
	var m Message
	_ = json.Unmarshal(raw, &m) // every message in the list was JSON when it was added
	return m
}
