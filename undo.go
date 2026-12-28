package main

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
)

// Change is what a file was before and after the write or edit tool changed it.
// Files changed by bash commands are not covered; use git for those.
type Change struct {
	Path          string
	Existed       bool
	Before, After []byte
}

var oneChange sync.Mutex

// change runs do, which changes one file, and saves what is needed to undo it.
func (a *Agent) change(path string, do func() error) error {
	path, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	oneChange.Lock() // two sub-agents must not change the same file at the same time
	defer oneChange.Unlock()
	before, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	existed := err == nil
	if err := do(); err != nil {
		return err
	}
	after, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	main := a.main() // you undo in the main chat, also what a sub-agent did
	main.mu.Lock()
	defer main.mu.Unlock()
	main.changes = append(main.changes, Change{path, existed, before, after})
	return nil
}

// undo takes back the last change and returns the path of the file.
func (a *Agent) undo() (string, error) {
	if len(a.changes) == 0 {
		return "", errors.New("there is nothing to undo")
	}
	last := a.changes[len(a.changes)-1]
	now, err := os.ReadFile(last.Path)
	if err != nil {
		return "", err
	}
	if !bytes.Equal(now, last.After) {
		return "", errors.New(shortPath(last.Path) + " has changed since then, so undo would lose newer work")
	}
	if err := last.takeBack(); err != nil {
		return "", err
	}
	a.changes = a.changes[:len(a.changes)-1]
	for i := range a.points { // rewind counts the changes, and now there is one less
		a.points[i].changes = min(a.points[i].changes, len(a.changes))
	}
	// Tell the model, or it still believes that its change is there.
	a.add(Message{Role: "user", Content: "I undid your last change to " + last.Path + ". The file is as it was before that change."})
	return shortPath(last.Path), nil
}

func (c Change) takeBack() error {
	if !c.Existed {
		return os.Remove(c.Path)
	}
	return os.WriteFile(c.Path, c.Before, 0o644) // an existing file keeps its permissions
}

// main is the agent that you talk to: for a sub-agent, the one that started it.
func (a *Agent) main() *Agent {
	if a.parent != nil {
		return a.parent
	}
	return a
}

// changedByHook looks at the changed file again. A hook, for example a
// formatter, may have changed it, and undo must not take that for your work.
func (a *Agent) changedByHook(path string) {
	path, err := filepath.Abs(path)
	if err != nil {
		return
	}
	now, err := os.ReadFile(path)
	if err != nil {
		return
	}
	main := a.main()
	main.mu.Lock()
	defer main.mu.Unlock()
	for i := len(main.changes) - 1; i >= 0; i-- { // another sub-agent may have changed another file since
		if main.changes[i].Path == path {
			main.changes[i].After = now
			return
		}
	}
}
