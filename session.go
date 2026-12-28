package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// Session is a chat saved in a file, so that it can go on tomorrow. The model
// remembers nothing, so saving the message list is all that is needed.
type Session struct {
	Dir      string            `json:"dir"` // the project it belongs to
	Title    string            `json:"title"`
	Saved    time.Time         `json:"saved"`
	Context  int               `json:"context"`
	Model    string            `json:"model"`
	Request  string            `json:"request"`
	Todo     string            `json:"todo,omitempty"`
	Messages []json.RawMessage `json:"messages"`

	file string
}

// Sessions are in your home folder, not in the project: they hold everything the
// agent has read, and that must not end up in git.
func sessionsDir() (string, error) {
	home, err := os.UserHomeDir()
	return filepath.Join(home, ".tinycode", "sessions"), err
}

// save writes the chat to its file. It runs after every turn.
func (a *Agent) save() error {
	if len(a.messages) < 2 && a.session == "" {
		return nil
	}
	dir, err := sessionsDir()
	if err != nil {
		return err
	}
	wd, err := os.Getwd()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if a.session == "" {
		a.session = filepath.Join(dir, time.Now().Format("20060102-150405.000000")+".json")
	}
	data, err := toJSON(Session{
		Dir: wd, Title: a.title, Saved: time.Now(), Context: a.model.Context, Model: a.model.Name,
		Request: a.request, Todo: a.todo, Messages: a.messages,
	})
	if err != nil {
		return err
	}
	// Write a new file and rename it, so that a crash cannot leave half a file.
	if err := os.WriteFile(a.session+".tmp", data, 0o600); err != nil {
		return err
	}
	return os.Rename(a.session+".tmp", a.session)
}

// sessions returns the saved chats of this folder, newest first.
func sessions() ([]Session, error) {
	dir, err := sessionsDir()
	if err != nil {
		return nil, err
	}
	wd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return nil, err
	}
	var found []Session
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		s := Session{file: file}
		if json.Unmarshal(data, &s) == nil && s.Dir == wd {
			found = append(found, s)
		}
	}
	slices.SortFunc(found, func(a, b Session) int { return b.Saved.Compare(a.Saved) })
	return found, nil
}

// resume goes on with a saved chat; number 1 is the newest.
func (a *Agent) resume(number int) (Session, error) {
	found, err := sessions()
	if err != nil {
		return Session{}, err
	}
	if number < 1 || number > len(found) {
		return Session{}, errors.New("there is no such saved chat in this folder; /sessions lists them")
	}
	s := found[number-1]
	a.messages, a.request, a.todo, a.session, a.title = s.Messages, s.Request, s.Todo, s.file, s.Title
	a.runs, a.changes, a.points = nil, nil, nil
	if s.Model != a.model.Name { // see changeModel; maybe this model cannot see
		a.messages = withoutImages(withoutReasoning(a.messages))
	}
	a.images = nil
	a.model.Context, a.model.Cached = s.Context, 0
	return s, nil
}
