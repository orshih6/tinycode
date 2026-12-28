package main

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestReadPartOfAFile(t *testing.T) {
	t.Chdir(t.TempDir())
	os.WriteFile("f", []byte("a\nb\nc\nd\n"), 0o600)
	os.WriteFile("empty", nil, 0o600)
	os.WriteFile("long", []byte(strings.Repeat("x\n", 600)), 0o600)
	for _, c := range []struct{ path, start, lines, want string }{
		{"f", "", "", "a\nb\nc\nd\n"},
		{"f", "2", "2", "b\nc\n[lines 2-3 of 4]"},
		{"f", "4", "99999999999", "d\n[lines 4-4 of 4]"},
		{"empty", "", "", ""},
	} {
		if got, err := (&Agent{}).readFile(c.path, c.start, c.lines); err != nil || got != c.want {
			t.Errorf("%+v: got %q, %v", c, got, err)
		}
	}
	if got, _ := (&Agent{}).readFile("long", "", ""); !strings.HasSuffix(got, "[lines 1-500 of 600]") {
		t.Error("a long file was not cut")
	}
	for _, start := range []string{"0", "5", "x"} {
		if _, err := (&Agent{}).readFile("f", start, ""); err == nil {
			t.Errorf("start %s was accepted", start)
		}
	}
}

func TestParseAcceptsNumbersAndOptionalArguments(t *testing.T) {
	read, _ := findTool(readTools(&Agent{}), "read")
	args, err := read.parse(`{"path":"f","start":12,"lines":null}`)
	if err != nil || args["start"] != "12" || args["lines"] != "" {
		t.Errorf("%v, %v", args, err)
	}
	if _, err := read.parse(`{"start":1}`); err == nil {
		t.Error("a missing path was accepted")
	}
}

func TestSearch(t *testing.T) {
	outside := t.TempDir()
	os.WriteFile(outside+"/secret", []byte("needle"), 0o600)
	t.Chdir(t.TempDir())
	os.MkdirAll("sub/.git", 0o755)
	os.WriteFile("sub/a.go", []byte("one\nthe needle\n"), 0o600)
	os.WriteFile("sub/.git/b", []byte("needle"), 0o600)
	os.WriteFile("binary", []byte("needle\x00"), 0o600)
	os.Symlink(outside+"/secret", "link")
	if got, err := (&Agent{}).search(context.Background(), "needle", ""); err != nil || got != "sub/a.go:2: the needle\n" {
		t.Errorf("got %q, %v", got, err)
	}
	if got, _ := (&Agent{}).search(context.Background(), "nothing like this", ""); got != noMatches {
		t.Errorf("got %q", got)
	}
	if _, err := (&Agent{}).search(context.Background(), "(", ""); err == nil {
		t.Error("a bad pattern was accepted")
	}
	if _, err := (&Agent{}).search(context.Background(), "x", "missing"); err == nil {
		t.Error("a missing folder was accepted")
	}
	os.WriteFile("many", []byte(strings.Repeat("hit\n", 150)), 0o600)
	if got, _ := (&Agent{}).search(context.Background(), "hit", "many"); strings.Count(got, "many:") != maxMatches || !strings.Contains(got, "stopped at") {
		t.Error("the number of matches is not limited")
	}
}

func TestUndo(t *testing.T) {
	a, _ := newTestAgent(t, true)
	os.WriteFile("old", []byte("before"), 0o755)
	tool, _ := findTool(a.tools, "write")
	for _, path := range []string{"old", "new"} {
		if _, err := tool.Run(t.Context(), Args{"path": path, "content": "after"}); err != nil {
			t.Fatal(err)
		}
	}
	if path, err := a.undo(); err != nil || !strings.HasSuffix(path, "new") {
		t.Fatal(path, err)
	}
	if _, err := os.Stat("new"); err == nil {
		t.Error("the new file is still there")
	}
	os.WriteFile("old", []byte("the user's own work"), 0o755)
	if _, err := a.undo(); err == nil {
		t.Error("undo would have lost newer work")
	}
	os.WriteFile("old", []byte("after"), 0o755)
	if _, err := a.undo(); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile("old")
	info, _ := os.Stat("old")
	if string(data) != "before" || info.Mode().Perm() != 0o755 {
		t.Errorf("content %q, mode %v", data, info.Mode())
	}
	if len(a.messages) != 2 {
		t.Error("the model was not told")
	}
}

func TestSubAgentHasItsOwnContext(t *testing.T) {
	a, sent := newTestAgent(t, true,
		callAnswer("agent", map[string]string{"task": "find the thing"}),
		callAnswer("read", map[string]string{"path": "big"}), // the sub-agent
		callAnswer("bash", map[string]string{"command": "touch ran"}),
		textAnswer("it is in big:1", 7),
		doneAnswer)
	os.WriteFile("big", []byte("LOTS OF TEXT"), 0o600)
	if err := a.Run(t.Context(), "main question"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains((*sent)[1], "main question") {
		t.Error("the sub-agent got the main conversation")
	}
	if last := (*sent)[4]; !strings.Contains(last, "it is in big:1") || strings.Contains(last, "LOTS OF TEXT") {
		t.Errorf("only the answer must come back:\n%s", last)
	}
	if _, err := os.Stat("ran"); err == nil {
		t.Error("the sub-agent ran a command")
	}
	if a.model.Meter.Cost() != 1 || a.model.Context != 10 {
		t.Errorf("cost %v, context %d", a.model.Meter.Cost(), a.model.Context)
	}
}

func TestSessionsCanGoOn(t *testing.T) {
	a, _ := newTestAgent(t, true, textAnswer("first", 42))
	if err := a.newChat(); err != nil {
		t.Fatal(err)
	}
	if err := a.ask("remember <this> & that"); err != nil {
		t.Fatal(err)
	}
	b := &Agent{model: &Model{}}
	s, err := b.resume(1)
	if err != nil {
		t.Fatal(err)
	}
	if s.Title != "remember <this> & that" || len(b.messages) != 3 || b.model.Context != 42 || b.session != a.session {
		t.Errorf("%+v", s)
	}
	info, _ := os.Stat(a.session)
	if info.Mode().Perm() != 0o600 {
		t.Error("others can read the saved chat")
	}
	t.Chdir(t.TempDir())
	if found, _ := sessions(); len(found) != 0 {
		t.Error("a chat of another folder is listed")
	}
}
