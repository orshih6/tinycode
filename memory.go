package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Memory is for facts that live longer than one chat. It is a normal text file
// with one fact per line, so you can read, edit or delete it.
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
