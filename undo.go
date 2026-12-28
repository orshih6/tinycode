package main

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// Change is what a file was before and after the write or edit tool changed it.
// Files changed by bash commands are not covered; use git for those.
type Change struct {
	Path          string
	Existed       bool
	Before, After []byte
}

// change runs do, which changes one file, and saves what is needed to undo it.
func (a *Agent) change(path string, do func() error) error {
	path, err := filepath.Abs(path)
	if err != nil {
		return err
	}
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
	a.changes = append(a.changes, Change{path, existed, before, after})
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
	if last.Existed {
		err = os.WriteFile(last.Path, last.Before, 0o644) // an existing file keeps its permissions
	} else {
		err = os.Remove(last.Path)
	}
	if err != nil {
		return "", err
	}
	a.changes = a.changes[:len(a.changes)-1]
	// Tell the model, or it still believes that its change is there.
	a.add(Message{Role: "user", Content: "I undid your last change to " + last.Path + ". The file is as it was before that change."})
	return shortPath(last.Path), nil
}
