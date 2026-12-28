package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
)

// Checkpoint is how everything was just before one of your requests.
type Checkpoint struct {
	Prompt        string
	messages      []json.RawMessage
	request, todo string
	context       int
	changes       int // how many file changes there were
}

func (a *Agent) checkpoint(prompt string) {
	a.points = append(a.points, Checkpoint{
		Prompt: prompt, request: a.request, todo: a.todo, context: a.model.Context, changes: len(a.changes),
		messages: slices.Clip(a.messages), // Clip: later messages go into a new list, not into this one
	})
}

// rewind goes back to just before a request; number 1 is the newest. The files go
// back too. Undo tells the model what happened, but here there is nothing to tell:
// for the model, the later messages never existed.
func (a *Agent) rewind(number int) (Checkpoint, error) {
	if number < 1 || number > len(a.points) {
		return Checkpoint{}, errors.New("there is no such request; /rewind lists them")
	}
	index := len(a.points) - number
	point := a.points[index]
	from := min(point.changes, len(a.changes)) // undo may have taken some back

	// First check every file, then change them: all or nothing.
	last := map[string]Change{}
	for _, c := range a.changes[from:] {
		last[c.Path] = c
	}
	for _, c := range last {
		if now, err := os.ReadFile(c.Path); err != nil || !bytes.Equal(now, c.After) {
			return point, fmt.Errorf("%s has changed since then, so rewind would lose newer work", shortPath(c.Path))
		}
	}
	for i := len(a.changes) - 1; i >= from; i-- {
		if err := a.changes[i].takeBack(); err != nil {
			return point, err
		}
		a.changes = a.changes[:i]
	}

	a.messages, a.request, a.todo = point.messages, point.request, point.todo
	a.model.Context, a.model.Cached = point.context, 0
	a.points = a.points[:index]
	return point, nil
}
